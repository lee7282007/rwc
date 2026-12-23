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
import 'package:shared_preferences/shared_preferences.dart';

import 'fake_export_backend.dart';

/// The storage node's upload endpoint, answering with [status] (or not at
/// all when [unreachable]).
class _Node implements HttpClientAdapter {
  int status = 200;
  bool unreachable = false;
  final List<String> paths = [];

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    paths.add(options.path);
    if (requestStream != null) {
      await for (final _ in requestStream) {}
    }
    if (unreachable) throw const SocketException('Connection refused');
    return ResponseBody.fromString(
      jsonEncode(status < 300 ? {'id': 1} : {'error': 'nope'}),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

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
  var serverIds = <String>[];

  File fileOf(String name, int length) {
    final f = File('${dir.path}/$name');
    f.writeAsBytesSync(List.filled(length, 1));
    return f;
  }

  BackupService makeService(List<AssetEntity> assets) {
    final s = BackupService(
      'http://127.0.0.1:18081',
      deviceId: 'dev-1',
      backedUpAssetIdsLoader: () async => serverIds,
      exportBackend: backend,
    );
    s.uploadDio.httpClientAdapter = node;
    s.setAssets(assets);
    return s;
  }

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    dir = Directory.systemTemp.createTempSync('backup_issue_flow_test');
    backend = FakeExportBackend()
      ..info = const OriginResourceInfo(candidateSizes: [10]);
    node = _Node();
    serverIds = [];
    OriginExporter.resetForTest();
  });
  tearDown(() => dir.deleteSync(recursive: true));

  test('no free space: recorded at once, nothing exported or uploaded',
      () async {
    backend.info = const OriginResourceInfo(
        candidateSizes: [2012560604], freeBytes: 1024 * 1024 * 1024);
    final s = makeService([_video('v1', 100)]);

    await s.startBackup();

    final issue = (await BackupIssueStore().load())['v1']!;
    expect(issue.code, 'no_space');
    expect(issue.bytes, 2012560604);
    expect(issue.free, 1024 * 1024 * 1024);
    expect(backend.loads, isEmpty);
    expect(node.paths, isEmpty);
    expect(s.issueFor('v1')?.code, 'no_space');
    expect(s.issueCount, 1);
  });

  test('an upload the node rejects is recorded as http_<status>', () async {
    backend.script.add((_) async => fileOf('a.mov', 10));
    node.status = 401;
    final s = makeService([_video('v1', 100)]);

    await s.startBackup();

    final issue = (await BackupIssueStore().load())['v1']!;
    expect(issue.code, 'http_401');
    expect(issue.bytes, 10);
    expect(s.isBackedUp('v1'), isFalse);
  });

  test('an unreachable node is recorded as network', () async {
    backend.script.add((_) async => fileOf('a.mov', 10));
    node.unreachable = true;
    final s = makeService([_video('v1', 100)]);

    await s.startBackup();

    expect((await BackupIssueStore().load())['v1']!.code, 'network');
  });

  test('a truncated export is never uploaded', () async {
    backend.script.add((_) async => fileOf('short.mov', 4));
    final s = makeService([_video('v1', 100)]);

    await s.startBackup();

    expect((await BackupIssueStore().load())['v1']!.code, 'truncated_export');
    expect(node.paths, isEmpty);
  });

  test('success clears the recorded reason', () async {
    await BackupIssueStore().record('v1', code: BackupIssueCode.network);
    backend.script.add((_) async => fileOf('a.mov', 10));
    final s = makeService([_video('v1', 100)]);

    await s.startBackup();

    expect(s.isBackedUp('v1'), isTrue);
    expect(await BackupIssueStore().load(), isEmpty);
    expect(s.issueFor('v1'), isNull);
    expect(s.issueCount, 0);
  });

  test('the node confirming the asset clears its reason too', () async {
    await BackupIssueStore().record('v1', code: BackupIssueCode.exportFailed);
    serverIds = ['v1'];
    final s = makeService([_video('v1', 100)]);

    await s.loadBackedUpIds();

    expect(await BackupIssueStore().load(), isEmpty);
  });

  test('stopping the run cancels the export and records nothing', () async {
    backend.script.add((_) => Completer<File?>().future);
    final s = makeService([_video('v1', 100)]);

    final run = s.startBackup();
    while (backend.loads.isEmpty) {
      await Future<void>.delayed(const Duration(milliseconds: 5));
    }
    s.stopBackup();
    await run.timeout(const Duration(seconds: 5));

    expect(backend.cancelled, backend.loads);
    expect(await BackupIssueStore().load(), isEmpty);
  });

  test('retry clears the reason and backs the asset up first', () async {
    await BackupIssueStore().record('old', code: BackupIssueCode.network);
    backend.script.add((_) async => fileOf('a.mov', 10));
    final s = makeService([_video('new', 200), _video('old', 100)]);
    await s.loadBackedUpIds();
    expect(s.issueFor('old'), isNotNull);

    final queued = await s.retryAsset('old');
    expect(queued, isFalse, reason: 'no run yet: the caller starts one');
    expect(s.issueFor('old'), isNull);
    await s.startBackup();

    expect(backend.loadedIds, ['old', 'new']);
    expect(await BackupIssueStore().load(), isEmpty);
  });

  test('retry during a run makes the asset the next one', () async {
    final first = Completer<File?>();
    backend.byId['a'] = (_) => first.future;
    backend.script.add((_) async => fileOf('x.mov', 10));
    final s =
        makeService([_video('a', 300), _video('b', 200), _video('c', 100)]);

    final run = s.startBackup();
    while (backend.loads.isEmpty) {
      await Future<void>.delayed(const Duration(milliseconds: 5));
    }
    expect(await s.retryAsset('c'), isTrue);
    first.complete(fileOf('a.mov', 10));
    await run;

    expect(backend.loadedIds, ['a', 'c', 'b']);
  });
}
