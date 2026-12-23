import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:rwc_app/widgets/backup_issue_views.dart';

BackupIssue _issue(
  String code, {
  int bytes = 0,
  int? sent,
  int? free,
  String detail = '',
  int attempts = 1,
}) =>
    BackupIssue(
      code: code,
      detail: detail,
      bytes: bytes,
      sent: sent,
      free: free,
      firstAt: DateTime.utc(2026, 7, 22, 6),
      lastAt: DateTime.utc(2026, 10, 2, 6),
      attempts: attempts,
    );

// The video from the investigation: 2,012,560,604 bytes, 96 MiB on the node.
const _video = 2012560604;
const _gib = 1024 * 1024 * 1024;

Widget _host(Widget child) => MaterialApp(home: Scaffold(body: child));

void main() {
  group('reason text', () {
    test('no space names the size and the temp space it needs', () {
      expect(
        backupIssueReason(_issue('no_space', bytes: _video), isVideo: true),
        '未备份：手机剩余空间不足，备份这段 1.9 GB 视频需要约 1.9 GB 临时空间',
      );
      expect(
        backupIssueReason(_issue('no_space', bytes: _video, free: _gib),
            isVideo: true),
        '未备份：手机剩余空间不足，备份这段 1.9 GB 视频需要约 1.9 GB 临时空间（剩余 1.0 GB）',
      );
    });

    test('iCloud-only original says how much must download', () {
      expect(
        backupIssueReason(_issue('icloud_download', bytes: _video),
            isVideo: true),
        '未备份：原件在 iCloud，需先下载 1.9 GB',
      );
    });

    test('an interrupted upload says how far it got', () {
      expect(
        backupIssueReason(_issue('network', bytes: _video, sent: 100663296),
            isVideo: true),
        '未备份：上传中断，已传 96.0 MB / 1.9 GB',
      );
      expect(
        backupIssueReason(_issue('http_404', bytes: _video, sent: 100663296),
            isVideo: true),
        '未备份：存储节点返回错误（HTTP 404），已传 96.0 MB / 1.9 GB',
      );
    });

    test('every code has a Chinese reason', () {
      for (final code in [
        'no_space',
        'icloud_download',
        'icloud_unavailable',
        'export_failed',
        'truncated_export',
        'network',
        'http_401',
        'http_500',
      ]) {
        final text = backupIssueReason(_issue(code), isVideo: false);
        expect(text, startsWith('未备份：'), reason: code);
        expect(text, isNot(contains(code)), reason: code);
      }
      expect(
        backupIssueReason(_issue('export_failed', detail: 'export timed out'),
            isVideo: true),
        contains('超时'),
      );
      expect(backupIssueReason(_issue('http_401'), isVideo: true),
          contains('重新登录'));
    });
  });

  test('badge only on items not backed up and not uploading', () {
    final issue = _issue('network');
    expect(
        showBackupIssueBadge(issue: issue, backedUp: false, uploading: false),
        isTrue);
    expect(showBackupIssueBadge(issue: issue, backedUp: true, uploading: false),
        isFalse);
    expect(showBackupIssueBadge(issue: issue, backedUp: false, uploading: true),
        isFalse);
    expect(showBackupIssueBadge(issue: null, backedUp: false, uploading: false),
        isFalse);
  });

  testWidgets('the badge shows "!" and opens on tap', (tester) async {
    var taps = 0;
    await tester.pumpWidget(_host(Center(
      child: BackupIssueBadge(onTap: () => taps++),
    )));
    expect(find.text('!'), findsOneWidget);
    await tester.tap(find.byType(BackupIssueBadge));
    expect(taps, 1);
  });

  testWidgets('the sheet shows the reason, and 重试 retries and closes',
      (tester) async {
    var retried = 0;
    await tester.pumpWidget(_host(Builder(
      builder: (context) => TextButton(
        onPressed: () => showBackupIssueSheet(
          context,
          issue: _issue('icloud_download', bytes: _video, attempts: 3),
          isVideo: true,
          onRetry: () => retried++,
        ),
        child: const Text('open'),
      ),
    )));
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();

    expect(find.text('未备份：原件在 iCloud，需先下载 1.9 GB'), findsOneWidget);
    expect(find.textContaining('已尝试 3 次'), findsOneWidget);

    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(retried, 1);
    expect(find.text('未备份：原件在 iCloud，需先下载 1.9 GB'), findsNothing);
  });

  testWidgets('the progress line reads 「K 项未能备份 · 查看」', (tester) async {
    var taps = 0;
    await tester.pumpWidget(_host(Center(
      child: BackupIssuesSummaryLink(count: 2, onTap: () => taps++),
    )));
    expect(find.text('2 项未能备份 · 查看'), findsOneWidget);
    await tester.tap(find.text('2 项未能备份 · 查看'));
    expect(taps, 1);
  });

  testWidgets('the list sheet retries one or all', (tester) async {
    final retried = <String>[];
    var all = 0;
    await tester.pumpWidget(_host(Builder(
      builder: (context) => TextButton(
        onPressed: () => showBackupIssuesListSheet(
          context,
          entries: [
            BackupIssueEntry(
              assetId: 'v1',
              label: 'IMG_0001.MOV',
              isVideo: true,
              issue: _issue('no_space', bytes: _video),
            ),
            BackupIssueEntry(
              assetId: 'p2',
              label: 'IMG_0002.HEIC',
              isVideo: false,
              issue: _issue('network'),
            ),
          ],
          onRetry: retried.add,
          onRetryAll: () => all++,
        ),
        child: const Text('open'),
      ),
    )));
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();

    expect(find.text('2 项未能备份'), findsOneWidget);
    expect(find.text('IMG_0001.MOV'), findsOneWidget);
    expect(
      find.text('未备份：手机剩余空间不足，备份这段 1.9 GB 视频需要约 1.9 GB 临时空间'),
      findsOneWidget,
    );
    await tester.tap(find.text('重试').last);
    expect(retried, ['p2']);

    await tester.tap(find.text('全部重试'));
    await tester.pumpAndSettle();
    expect(all, 1);
  });
}
