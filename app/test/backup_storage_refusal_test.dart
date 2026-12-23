import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/origin_exporter.dart';
import 'package:rwc_app/services/resumable_upload_client.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fake_export_backend.dart';

// 移动硬盘状态提醒 in the backup run: a node that refuses uploads because its
// data drive cannot take them stops the run, and nothing is held against the
// items, which stay queued for when the drive is fine.

/// One answer of the fake node: a status and a JSON body, or a dropped
/// connection.
class _Answer {
  const _Answer(this.status, [this.body = const {'id': 1}]) : drop = false;
  const _Answer.drop()
      : status = 0,
        body = null,
        drop = true;
  final int status;
  final Object? body;
  final bool drop;
}

const _ok = _Answer(200);
const _refusedReadOnly = _Answer(503, {
  'error': 'storage unavailable: backup drive is read-only',
  'code': 'storage_unavailable',
  'state': 'read_only',
});
const _refusedLowSpace = _Answer(503, {
  'error': 'storage unavailable: not enough space on the backup drive for '
      'this item',
  'code': 'storage_unavailable',
  'state': 'low_space',
});

Map<String, dynamic> _statusWith(String state) => {
      'photo_count': 0,
      'storage_available': !storageBlocks(state),
      'storage': {'state': state, 'free_bytes': 0},
    };

/// The storage node, answering each path from a per-path script: one
/// answer per request, the last one repeating.
class _Node implements HttpClientAdapter {
  final Map<String, List<_Answer>> script = {};
  final List<String> paths = [];

  int count(String path) => paths.where((p) => p == path).length;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    final seen = count(options.path);
    paths.add(options.path);
    if (requestStream != null) {
      await for (final _ in requestStream) {}
    }
    final answers = script[options.path] ?? const [_ok];
    final answer = answers[seen < answers.length ? seen : answers.length - 1];
    if (answer.drop) throw const SocketException('Connection reset by peer');
    return ResponseBody.fromString(
      jsonEncode(answer.body),
      answer.status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

AssetEntity _photo(String id, int taken) => AssetEntity(
    id: id,
    typeInt: AssetType.image.index,
    width: 1,
    height: 1,
    createDateSecond: taken);

AssetEntity _video(String id, int taken) => AssetEntity(
    id: id,
    typeInt: AssetType.video.index,
    width: 1,
    height: 1,
    createDateSecond: taken);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory dir;
  late FakeExportBackend backend;
  late _Node node;

  File fileOf(String name, int length) {
    final f = File('${dir.path}/$name');
    f.writeAsBytesSync(List.filled(length, 1));
    return f;
  }

  BackupService makeService(List<AssetEntity> assets) {
    final s = BackupService(
      'http://127.0.0.1:18081',
      deviceId: 'dev-1',
      backedUpAssetIdsLoader: () async => const [],
      exportBackend: backend,
    );
    s.uploadDio.httpClientAdapter = node;
    s.setAssets(assets);
    return s;
  }

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    dir = Directory.systemTemp.createTempSync('backup_storage_refusal_test');
    backend = FakeExportBackend()
      ..info = const OriginResourceInfo(candidateSizes: [10]);
    backend.script.add((_) async => fileOf('p${backend.loads.length}.jpg', 10));
    node = _Node();
    OriginExporter.resetForTest();
    NodeStorageWatch.resetForTest();
  });
  tearDown(() {
    NodeStorageWatch.resetForTest();
    dir.deleteSync(recursive: true);
  });

  test('a read-only drive stops the run and holds nothing against the items',
      () async {
    node.script['/api/photos/upload'] = [_refusedReadOnly, _ok];
    final s = makeService([_photo('p1', 200), _photo('p2', 100)]);

    await s.startBackup();

    expect(NodeStorageWatch.state.value, 'read_only');
    expect(node.paths, ['/api/photos/upload'],
        reason: 'the second photo is never sent');
    for (final id in ['p1', 'p2']) {
      expect(s.issueFor(id), isNull, reason: id);
      expect(s.isBackedUp(id), isFalse, reason: id);
    }
    expect(await BackupIssueStore().load(), isEmpty);
    expect(s.isBackingUp, isFalse);
  });

  test('a drive known to block starts no upload at all', () async {
    NodeStorageWatch.refused('missing');
    final s = makeService([_photo('p1', 200), _photo('p2', 100)]);

    await s.startBackup();

    expect(node.paths, isEmpty);
    expect(backend.loads, isEmpty, reason: 'nothing is even exported');
    expect(await BackupIssueStore().load(), isEmpty);
    expect(s.isBackingUp, isFalse);
  });

  test('a lost answer is checked against the node status', () async {
    // The node answered 503 before the body was sent, and the connection
    // dropped with it: the status says why.
    node.script['/api/photos/upload'] = [const _Answer.drop(), _ok];
    node.script['/api/system/status'] = [
      _Answer(200, _statusWith('read_only'))
    ];
    final s = makeService([_photo('p1', 200), _photo('p2', 100)]);

    await s.startBackup();

    expect(NodeStorageWatch.state.value, 'read_only');
    expect(node.paths, ['/api/photos/upload', '/api/system/status']);
    expect(s.issueFor('p1'), isNull);
    expect(await BackupIssueStore().load(), isEmpty);
    expect(s.isBackingUp, isFalse);
  });

  test('an item that does not fit is noted, and the run goes on', () async {
    node.script['/api/photos/upload'] = [_refusedLowSpace, _ok];
    final s = makeService([_photo('p1', 200), _photo('p2', 100)]);

    await s.startBackup();

    expect(NodeStorageWatch.state.value, 'low_space');
    final issue = (await BackupIssueStore().load())['p1']!;
    expect(issue.code, BackupIssueCode.nodeNoSpace);
    expect(issue.bytes, 10);
    expect(s.issueFor('p1')?.code, 'node_no_space');
    expect(node.count('/api/photos/upload'), 2);
    expect(node.count('/api/system/status'), 0,
        reason: 'the refusal said why itself');
    expect(s.isBackedUp('p2'), isTrue);
  });

  test('a 503 without a code, while the drive is fine, stays http_503',
      () async {
    node.script['/api/photos/upload'] = [
      const _Answer(503, {'error': 'relay: node unreachable'}),
      _ok,
    ];
    node.script['/api/system/status'] = [_Answer(200, _statusWith('ok'))];
    final s = makeService([_photo('p1', 200), _photo('p2', 100)]);

    await s.startBackup();

    expect((await BackupIssueStore().load())['p1']!.code, 'http_503');
    expect(node.count('/api/system/status'), 1);
    expect(s.isBackedUp('p2'), isTrue);
    expect(NodeStorageWatch.state.value, isNull);
  });

  test('a refused video is not retried in the run', () async {
    // The smallest video that takes the resumable path.
    const size = largeFileThresholdBytes;
    backend
      ..info = const OriginResourceInfo(candidateSizes: [size])
      ..script.clear()
      ..script.add((_) async {
        // Sparse: 64 MiB that costs no disk.
        final f = File('${dir.path}/v.mov');
        final raf = f.openSync(mode: FileMode.write)..truncateSync(size);
        raf.closeSync();
        return f;
      });
    node.script['/api/photos/resumable/init'] = [_refusedReadOnly];
    final s = makeService([_video('v1', 200), _photo('p2', 100)]);

    final watch = Stopwatch()..start();
    await s.startBackup().timeout(const Duration(seconds: 30));
    watch.stop();

    expect(node.paths, ['/api/photos/resumable/init']);
    expect(NodeStorageWatch.state.value, 'read_only');
    expect(s.issueFor('v1'), isNull);
    expect(watch.elapsed, lessThan(const Duration(seconds: 4)),
        reason: 'the retry loop would wait 5 s, then 10 s');
  });
}
