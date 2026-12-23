import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/ios_background_upload_service.dart';
import 'package:rwc_app/services/origin_exporter.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fake_export_backend.dart';

// 移动硬盘状态提醒 for the iOS background session: it cannot read a 503's
// body, so its refusals reach Dart only as http_503 in the drain. A drain
// with a 503 asks the node once whether its drive blocks backup.

/// The node's GET /api/system/status, answering with [state]'s drive, after
/// [hold] completes when one is set.
class _Status implements HttpClientAdapter {
  String state = 'ok';
  Completer<void>? hold;
  final List<String> paths = [];

  int get asked => paths.where((p) => p == '/api/system/status').length;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    paths.add(options.path);
    if (requestStream != null) {
      await for (final _ in requestStream) {}
    }
    await hold?.future;
    final body = options.path == '/api/system/status'
        ? {
            'photo_count': 0,
            'storage': {'state': state, 'free_bytes': 0},
          }
        : {'error': 'not here'};
    return ResponseBody.fromString(
      jsonEncode(body),
      options.path == '/api/system/status' ? 200 : 404,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

/// The native side of the background session. Each drain call takes the
/// next queued answer of its own method, so two drains running at once each
/// get one; the failure details hold every failure queued.
class _Native {
  final List<List<String>> _completed = [];
  final List<List<String>> _failed = [];
  final Map<String, String> _details = {};
  final List<String> calls = [];

  /// Queue what the next drain finds.
  void drain(
      {List<String> done = const [], Map<String, String> failures = const {}}) {
    _completed.add(done);
    _failed.add(failures.keys.toList());
    _details.addAll(failures);
  }

  Future<Object?> handle(MethodCall call) async {
    calls.add(call.method);
    switch (call.method) {
      case 'drainCompletedAssetIds':
        return _completed.isEmpty ? <String>[] : _completed.removeAt(0);
      case 'drainFailedAssetIds':
        return _failed.isEmpty ? <String>[] : _failed.removeAt(0);
      case 'drainFailureDetails':
        return _details;
    }
    return null;
  }

  bool get enqueued => calls
      .any((m) => m == 'enqueuePhotoUpload' || m == 'enqueueChunkedUpload');
}

const _refused503 = 'status=503 error=HTTP 503 sent=0 size=10';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _Native native;
  late _Status node;
  late Directory dir;

  BackupService makeService({
    String url = 'http://127.0.0.1:18081',
    OriginExportBackend? backend,
  }) {
    final s = BackupService(
      url,
      deviceId: 'dev-1',
      backedUpAssetIdsLoader: () async => const [],
      exportBackend: backend,
    );
    s.uploadDio.httpClientAdapter = node;
    return s;
  }

  setUp(() {
    SharedPreferences.setMockInitialValues({
      'queued_backup_ids': ['a', 'b', 'done-1'],
    });
    native = _Native();
    node = _Status();
    dir = Directory.systemTemp.createTempSync('backup_native_refusal_test');
    OriginExporter.resetForTest();
    NodeStorageWatch.resetForTest();
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
            IosBackgroundUploadService.channel, native.handle);
  });
  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(IosBackgroundUploadService.channel, null);
    BackupService.debugIsIOSOverride = null;
    NodeStorageWatch.resetForTest();
    dir.deleteSync(recursive: true);
  });

  test('drainUploads reports each failure with its ledger code', () async {
    native.drain(
      done: ['done-1'],
      failures: {'a': _refused503, 'b': 'status=0 error=HTTP 404'},
    );

    final drain = await IosBackgroundUploadService().drainUploads();

    expect(drain.completed, ['done-1']);
    expect(drain.failedCodes, {'a': 'http_503', 'b': 'http_404'});
  });

  test(
      'a 503 while the drive is read-only: stop, and hold nothing against '
      'the items', () async {
    await BackupIssueStore().record('other', code: BackupIssueCode.network);
    native.drain(
      done: ['done-1'],
      failures: {'a': _refused503, 'b': _refused503},
    );
    node.state = 'read_only';
    final s = makeService();

    final done = await s.drainNativeUploads(IosBackgroundUploadService());

    expect(done, ['done-1']);
    expect(NodeStorageWatch.state.value, 'read_only');
    final issues = await BackupIssueStore().load();
    expect(issues.containsKey('a'), isFalse);
    expect(issues.containsKey('b'), isFalse);
    expect(issues.keys, ['other'], reason: 'other reasons stay');
    expect(node.asked, 1);
    // The drain dropped them from the native queue: the next run sends them.
    expect(await IosBackgroundUploadService().queuedAssetIds(), isEmpty);
  });

  test('a 503 while the drive is fine stays http_503', () async {
    native.drain(failures: {'a': _refused503, 'b': _refused503});
    node.state = 'ok';
    final s = makeService();

    await s.drainNativeUploads(IosBackgroundUploadService());

    final issues = await BackupIssueStore().load();
    expect(issues['a']!.code, 'http_503');
    expect(issues['b']!.code, 'http_503');
    expect(NodeStorageWatch.state.value, isNull);
    expect(node.asked, 1);
  });

  test('failures that are not 503 do not ask the node', () async {
    native
        .drain(failures: {'a': 'status=500 error=HTTP 500', 'b': 'status=500'});
    node.state = 'read_only';
    final s = makeService();

    await s.drainNativeUploads(IosBackgroundUploadService());

    expect(node.asked, 0);
    expect((await BackupIssueStore().load())['a']!.code, 'http_500');
    expect(NodeStorageWatch.state.value, isNull);
  });

  test('two drains at once ask the node once', () async {
    native
      ..drain(failures: {'a': _refused503})
      ..drain(failures: {'b': _refused503});
    node
      ..state = 'read_only'
      ..hold = Completer<void>();
    final s = makeService();
    final svc = IosBackgroundUploadService();

    final first = s.drainNativeUploads(svc);
    final second = s.drainNativeUploads(svc);
    while (node.asked == 0) {
      await Future<void>.delayed(const Duration(milliseconds: 5));
    }
    // Give the other drain time to reach its own question.
    await Future<void>.delayed(const Duration(milliseconds: 100));
    node.hold!.complete();
    await Future.wait([first, second]);

    expect(node.asked, 1);
    expect(NodeStorageWatch.state.value, 'read_only');
    final issues = await BackupIssueStore().load();
    expect(issues.containsKey('a'), isFalse);
    expect(issues.containsKey('b'), isFalse);
  });

  test('no handoff to the background session while the drive blocks', () async {
    BackupService.debugIsIOSOverride = true;
    SharedPreferences.setMockInitialValues({});
    final backend = FakeExportBackend()
      ..info = const OriginResourceInfo(candidateSizes: [10]);
    backend.script.add((_) async {
      final f = File('${dir.path}/p.jpg')..writeAsBytesSync(List.filled(10, 1));
      return f;
    });
    NodeStorageWatch.refused('read_only');
    final s = makeService(url: 'https://relay.example:4431', backend: backend);
    s.setAssets([
      AssetEntity(
          id: 'p1',
          typeInt: AssetType.image.index,
          width: 1,
          height: 1,
          createDateSecond: 100),
    ]);

    final handed =
        await s.handOffToIosBackgroundQueue(relayUrl: 'https://relay.example');

    expect(handed, 0);
    expect(native.enqueued, isFalse);
    expect(backend.loads, isEmpty);
  });
}
