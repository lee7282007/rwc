import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/desktop/storage_health_watch.dart';
import 'package:rwc_app/theme/pb_theme.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _passport = '/Volumes/My Passport/rwc';
const _readOnly = '移动硬盘“My Passport”变成只读了，备份已暂停。请在“磁盘工具”里对它运行“急救”，再推出并重新插上。';
const _lowSpace = '移动硬盘“My Passport”空间不足，只剩 18.5 GB，用完后备份会暂停。请清理空间或换一块更大的硬盘。';
const _secondaryReadOnly = '二级备份的位置变成只读了，副本暂停更新，修好后会自动补齐。';
const _importStopped = '导入已停止:已导入 12,跳过重复 3。移动硬盘只读,修好后再导入一次,已导入的会自动跳过。';

/// A node on [_passport] whose status reports [storage].
class _Node extends ApiService {
  _Node(this.storage, {this.secondary = false, this.import})
      : super('http://127.0.0.1');
  final Map<String, dynamic>? storage;
  final bool secondary;
  final Map<String, dynamic>? import;

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': _passport,
        'port': 18081,
        'mobile_backup_enabled': true,
        'secondary_backup_dir':
            secondary ? '/Volumes/My Passport/renwocun' : '',
        'secondary_backup_enabled': secondary,
        'secondary_backup_mode': 'idle',
        'secondary_backup_syncing': false,
      };

  @override
  Future<Map<String, dynamic>> getStatus() async => {
        'disk_total': 100,
        'disk_used': 40,
        'disk_free': 60,
        'photo_count': 0,
        'video_count': 0,
        'thumb_queue': 0,
        'storage_available': !storageBlocks(storage?['state'] as String?),
        if (storage != null) 'storage': storage,
      };

  @override
  Future<Map<String, dynamic>> importStatus() async =>
      import ?? {'running': false, 'total': 0};

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async => {};

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [];
}

Future<void> _pumpSettings(WidgetTester tester, ApiService api) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(body: SettingsPage(api: api)),
  ));
  await tester.pumpAndSettle();
}

/// Every 1.6 desktop text this node could show.
List<String> _everyText() => [
      for (final state in [
        'read_only',
        'unwritable',
        'missing',
        'full',
        'low_space'
      ]) ...[
        desktopStorageWarning(
            StorageHealthInfo(state: state, freeBytes: 19864223744),
            dataDir: _passport)!,
        desktopStorageWarning(StorageHealthInfo(state: state),
            dataDir: _passport)!,
        desktopSecondaryStorageNote(
            StorageHealthInfo(state: 'ok', secondaryState: state))!,
      ],
    ];

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    debugDesktopOsOverride = DesktopOs.macos;
  });
  tearDown(() => debugDesktopOsOverride = null);

  testWidgets('names the read-only drive and how to fix it, under 存储',
      (tester) async {
    await _pumpSettings(tester, _Node({'state': 'read_only', 'free_bytes': 0}));
    expect(find.text(_readOnly), findsOneWidget);
    expect(tester.getTopLeft(find.text(_readOnly)).dy,
        lessThan(tester.getTopLeft(find.text('手机备份')).dy));
    expect(
        tester
            .widget<RelayCertBanner>(find.ancestor(
                of: find.text(_readOnly),
                matching: find.byType(RelayCertBanner)))
            .maxLines,
        3);
  });

  testWidgets('says how much space is left when it runs low', (tester) async {
    await _pumpSettings(
        tester, _Node({'state': 'low_space', 'free_bytes': 19864223744}));
    expect(find.text(_lowSpace), findsOneWidget);
  });

  testWidgets('notes a second copy that cannot be updated, under 二级备份',
      (tester) async {
    await _pumpSettings(
      tester,
      _Node({
        'state': 'ok',
        'free_bytes': 1 << 40,
        'secondary_state': 'read_only'
      }, secondary: true),
    );
    expect(find.text(_secondaryReadOnly), findsOneWidget);
    expect(tester.getTopLeft(find.text(_secondaryReadOnly)).dy,
        greaterThan(tester.getTopLeft(find.text('备份路径')).dy));
    for (final text in _everyText().where((t) => t != _secondaryReadOnly)) {
      expect(find.text(text), findsNothing, reason: text);
    }
  });

  testWidgets('says only that the data drive stops backup when both are hit',
      (tester) async {
    await _pumpSettings(
      tester,
      _Node({'state': 'read_only', 'secondary_state': 'read_only'},
          secondary: true),
    );
    expect(find.text(_readOnly), findsOneWidget);
    expect(find.text(_secondaryReadOnly), findsNothing);
  });

  testWidgets('says nothing about a second copy that is switched off',
      (tester) async {
    await _pumpSettings(
        tester, _Node({'state': 'ok', 'secondary_state': 'read_only'}));
    expect(find.text(_secondaryReadOnly), findsNothing);
  });

  testWidgets('says nothing when the drive is fine or the node predates it',
      (tester) async {
    for (final storage in [
      {'state': 'ok', 'free_bytes': 1 << 40},
      {'state': 'unknown'},
      null,
    ]) {
      await _pumpSettings(tester, _Node(storage, secondary: true));
      for (final text in _everyText()) {
        expect(find.text(text), findsNothing, reason: '$storage: $text');
      }
      expect(find.byType(RelayCertBanner), findsNothing, reason: '$storage');
    }
  });

  testWidgets('a folder import the drive stopped says so, not 完成',
      (tester) async {
    await _pumpSettings(
      tester,
      _Node({
        'state': 'read_only'
      }, import: {
        'running': false,
        'total': 15,
        'imported': 12,
        'skipped': 3,
        'failed': 0,
        'storage_state': 'read_only',
        'error': 'storage unavailable: backup drive is read-only',
      }),
    );
    expect(find.text(_importStopped), findsOneWidget);
    expect(find.textContaining('完成:'), findsNothing);
  });

  testWidgets('a finished folder import still says 完成', (tester) async {
    await _pumpSettings(
      tester,
      _Node({
        'state': 'ok'
      }, import: {
        'running': false,
        'total': 15,
        'imported': 12,
        'skipped': 3,
        'failed': 0,
        'storage_state': '',
      }),
    );
    expect(find.text('完成:导入 12,跳过重复 3'), findsOneWidget);
    expect(find.textContaining('导入已停止'), findsNothing);
  });

  testWidgets('the longest warnings fit three lines at the smallest window',
      (tester) async {
    // The 900 px minimum window, less the sidebar and the page's 36 px
    // sides: the warnings run the full width under their card.
    await tester.binding.setSurfaceSize(const Size(900, 700));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    const width = 900 - kSidebarWidth - 2 * 36;

    final texts = <String>{
      desktopStorageWarning(const StorageHealthInfo(state: 'unwritable'),
          dataDir: '/Volumes/My Passport for Mac 5TB/rwc',
          os: DesktopOs.macos)!,
      desktopStorageWarning(const StorageHealthInfo(state: 'read_only'),
          dataDir: r'E:\rwc', os: DesktopOs.windows)!,
      // And every other one, wherever the folder is.
      for (final os in DesktopOs.values)
        for (final dir in [
          '/Volumes/My Passport for Mac 5TB/rwc',
          r'E:\rwc',
          null,
          '/Users/alice/RWC',
        ])
          for (final state in [
            'read_only',
            'unwritable',
            'missing',
            'full',
            'low_space'
          ])
            desktopStorageWarning(
                StorageHealthInfo(state: state, freeBytes: 19864223744),
                dataDir: dir,
                os: os)!,
      for (final state in [
        'read_only',
        'unwritable',
        'missing',
        'full',
        'low_space'
      ])
        desktopSecondaryStorageNote(
            StorageHealthInfo(state: 'ok', secondaryState: state))!,
    };

    for (final text in texts) {
      await tester.pumpWidget(MaterialApp(
        theme: pbDesktopTheme(),
        home: Scaffold(
          body: Align(
            alignment: Alignment.topLeft,
            child: SizedBox(
              width: width,
              child: RelayCertBanner(text: text, maxLines: 3),
            ),
          ),
        ),
      ));
      final paragraph = tester.renderObject<RenderParagraph>(find.text(text));
      expect(paragraph.didExceedMaxLines, isFalse, reason: 'cut off: $text');
    }
  });
}
