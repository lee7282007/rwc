import 'dart:io' show FileSystemException;
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('BackupIssueStore', () {
    test('records under backup_issues_v1 with the documented fields', () async {
      final store = BackupIssueStore();
      final at = DateTime.utc(2026, 10, 3, 8);
      await store.record('vid-1',
          code: BackupIssueCode.noSpace,
          detail: 'free=1 need=2',
          bytes: 2012560604,
          free: 1073741824,
          now: at);

      final prefs = await SharedPreferences.getInstance();
      final raw = jsonDecode(prefs.getString('backup_issues_v1')!) as Map;
      expect(raw.keys, ['vid-1']);
      final entry = raw['vid-1'] as Map;
      expect(entry['code'], 'no_space');
      expect(entry['detail'], 'free=1 need=2');
      expect(entry['bytes'], 2012560604);
      expect(entry['firstAt'], '2026-10-03T08:00:00.000Z');
      expect(entry['lastAt'], '2026-10-03T08:00:00.000Z');
      expect(entry['attempts'], 1);
      expect(entry['free'], 1073741824);
    });

    test('a repeat failure keeps firstAt and the size, bumps attempts',
        () async {
      final store = BackupIssueStore();
      await store.record('vid-1',
          code: BackupIssueCode.exportFailed,
          bytes: 500,
          now: DateTime.utc(2026, 10, 1));
      final again = await store.record('vid-1',
          code: BackupIssueCode.network,
          detail: 'connection reset',
          sent: 100,
          now: DateTime.utc(2026, 10, 2));

      expect(again.code, 'network');
      expect(again.detail, 'connection reset');
      expect(again.bytes, 500, reason: 'size known from the first failure');
      expect(again.sent, 100);
      expect(again.firstAt, DateTime.utc(2026, 10, 1));
      expect(again.lastAt, DateTime.utc(2026, 10, 2));
      expect(again.attempts, 2);
      expect((await store.load())['vid-1']!.attempts, 2);
    });

    test('clear forgets backed-up assets and leaves the rest', () async {
      final store = BackupIssueStore();
      await store.record('a', code: BackupIssueCode.network);
      await store.record('b', code: BackupIssueCode.network);
      await store.clear(['a']);
      expect((await store.load()).keys, ['b']);

      await store.clearWhere((id) => id == 'b');
      expect(await store.load(), isEmpty);
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.containsKey('backup_issues_v1'), isFalse);
    });

    test('concurrent records are not lost', () async {
      final store = BackupIssueStore();
      await Future.wait([
        for (var i = 0; i < 20; i++)
          store.record('id-$i', code: BackupIssueCode.network),
      ]);
      expect((await store.load()).length, 20);
    });

    test('a corrupt value reads as empty and is replaced on write', () async {
      SharedPreferences.setMockInitialValues({'backup_issues_v1': '{oops'});
      final store = BackupIssueStore();
      expect(await store.load(), isEmpty);
      await store.record('a', code: BackupIssueCode.exportFailed);
      expect((await store.load()).keys, ['a']);
    });

    test('keeps only the newest entries past the cap', () async {
      final store = BackupIssueStore();
      for (var i = 0; i < BackupIssueStore.maxEntries + 5; i++) {
        await store.record('id-$i',
            code: BackupIssueCode.network,
            now: DateTime.utc(2026).add(Duration(minutes: i)));
      }
      final issues = await store.load();
      expect(issues.length, BackupIssueStore.maxEntries);
      expect(issues.containsKey('id-0'), isFalse);
      expect(
          issues.containsKey('id-${BackupIssueStore.maxEntries + 4}'), isTrue);
    });
  });

  group('codes', () {
    test('a Dio error with a response is http_<status>, without is network',
        () {
      final req = RequestOptions(path: '/api/photos/resumable/init');
      expect(
        backupIssueCodeForDio(DioException(
          requestOptions: req,
          response: Response(requestOptions: req, statusCode: 401),
        )),
        'http_401',
      );
      expect(
        backupIssueCodeForDio(
            DioException.connectionError(requestOptions: req, reason: 'reset')),
        'network',
      );
      expect(BackupIssueCode.httpStatus('http_503'), 503);
      expect(BackupIssueCode.httpStatus('network'), isNull);
    });

    test('export errors map to no_space, icloud_unavailable or export_failed',
        () {
      expect(
        backupIssueCodeForExportError(PlatformException(
            code: 'NSCocoaErrorDomain (640)', message: 'out of space')),
        'no_space',
      );
      expect(
        backupIssueCodeForExportError(PlatformException(
            code: 'enqueue_failed',
            message: 'Insufficient disk space to stage upload')),
        'no_space',
      );
      expect(
        backupIssueCodeForExportError(PlatformException(
            code: 'PHPhotosErrorDomain (3164)', message: 'network required')),
        'icloud_unavailable',
      );
      expect(
        backupIssueCodeForExportError(PlatformException(
            code: 'CloudPhotoLibraryErrorDomain (81)', message: 'x')),
        'icloud_unavailable',
      );
      expect(
        backupIssueCodeForExportError(PlatformException(
            code: 'PHPhotosErrorDomain (-1)', message: 'Failed to export')),
        'export_failed',
      );
      expect(
        backupIssueCodeForExportError(
            const FileSystemException('Cannot open file')),
        'export_failed',
      );
    });

    test('native chunk failure: HTTP status, sent and size', () {
      final f = parseNativeUploadFailure(
          'status=0 error=HTTP 404 sent=100663296 size=2012560604');
      expect(f.code, 'http_404');
      expect(f.sent, 100663296);
      expect(f.size, 2012560604);
    });

    test('native multipart failure uses the response status', () {
      expect(parseNativeUploadFailure('status=500 error=HTTP 500').code,
          'http_500');
    });

    test('native transport failure is network, a vanished source is export',
        () {
      expect(
        parseNativeUploadFailure(
                'status=0 error=The network connection was lost.')
            .code,
        'network',
      );
      expect(
        parseNativeUploadFailure(
                'status=0 error=The file “x.mov” doesn’t exist. sent=0 size=9')
            .code,
        'export_failed',
      );
      expect(parseNativeUploadFailure('').code, 'network');
    });
  });
}
