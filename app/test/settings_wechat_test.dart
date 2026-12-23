import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// The status `link` section as the node sends it: images and videos split
/// into original and thumbnail-only copies, files and voice by linked count.
Map<String, dynamic> _splitLink({int imageThumbOnly = 4400}) => {
      'image': {
        'linked': 5900,
        'total': 6656,
        'original': 5900 - imageThumbOnly,
        'thumb_only': imageThumbOnly,
        'missing': 756,
      },
      'video': {
        'linked': 900,
        'total': 1119,
        'original': 300,
        'thumb_only': 0,
        'missing': 219,
      },
      'file': {
        'linked': 759,
        'total': 788,
        'original': 759,
        'thumb_only': 0,
        'missing': 29,
      },
      'voice': {'linked': 0, 'total': 444},
    };

class _WechatFakeApi extends ApiService {
  _WechatFakeApi(
      {required this.syncEnabled,
      this.snapshotAt = 0,
      this.starting = false,
      this.wechatDataDir = '',
      Map<String, dynamic>? link})
      : link = link ?? _splitLink(),
        super('http://127.0.0.1');

  final bool syncEnabled;
  final int snapshotAt;
  final bool starting;
  final String wechatDataDir;
  final Map<String, dynamic> link;
  final updates = <Map<String, dynamic>>[];

  @override
  Future<Map<String, dynamic>> updateConfig(
      Map<String, dynamic> updates) async {
    this.updates.add(updates);
    return {...await getConfig(), ...updates};
  }

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': '/tmp/pb',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': syncEnabled,
        'wechat_data_dir': wechatDataDir,
      };

  @override
  Future<Map<String, dynamic>> getStatus() async => {
        'disk_total': 100,
        'disk_used': 40,
        'disk_free': 60,
        'photo_count': 0,
        'video_count': 0,
        'thumb_queue': 0,
      };

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async => {};

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [];

  @override
  Future<Map<String, dynamic>> wechatStatus() async => starting
      ? {'enabled': true, 'starting': true, 'last_run_at': 0, 'errors': null}
      : {
          'enabled': true,
          'last_run_at': 0,
          'changed_dbs': 0,
          'new_messages': 0,
          'errors': const [],
          'media': {'imported': 2, 'reused': 1, 'unlinked': 3, 'failed': 0},
          'link': link,
          'snapshot_at': snapshotAt,
          'ocr': {'ready': true, 'done': 1234, 'failed': 0, 'total': 6957},
          'asr': {'ready': true, 'done': 12, 'failed': 0, 'total': 682},
        };

  @override
  Future<Map<String, dynamic>> libraryStatus() async =>
      {'ready': true, 'waiting': const []};
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('WeChat section shows a toggle when sync is off', (tester) async {
    await tester.pumpWidget(MaterialApp(
      home:
          Scaffold(body: SettingsPage(api: _WechatFakeApi(syncEnabled: false))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('微信聊天记录'), findsOneWidget);
    expect(find.text('同步微信聊天记录'), findsOneWidget);
    expect(find.byType(Switch), findsWidgets);
    // Buttons only appear once enabled.
    expect(find.text('立即同步'), findsNothing);
  });

  testWidgets('WeChat data location reads default until a folder is picked',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home:
          Scaffold(body: SettingsPage(api: _WechatFakeApi(syncEnabled: true))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('微信数据位置'), findsOneWidget);
    expect(find.text('微信默认位置（本机）'), findsOneWidget);
    expect(find.text('恢复默认'), findsNothing);
  });

  testWidgets('WeChat data location shows the picked folder and can go back',
      (tester) async {
    const dir = '/Volumes/My Passport/WeChat';
    final api = _WechatFakeApi(syncEnabled: true, wechatDataDir: dir);
    var restarts = 0;
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body: SettingsPage(api: api, onNeedsServerRestart: () => restarts++)),
    ));
    await tester.pumpAndSettle();

    expect(find.text(dir), findsOneWidget);
    await tester.ensureVisible(find.text('恢复默认'));
    await tester.tap(find.text('恢复默认'));
    await tester.pumpAndSettle();

    expect(api.updates, [
      {'wechat_data_dir': ''}
    ]);
    expect(restarts, 1);
    expect(find.text('微信默认位置（本机）'), findsOneWidget);
  });

  testWidgets('WeChat section shows sync and copy buttons when enabled',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home:
          Scaffold(body: SettingsPage(api: _WechatFakeApi(syncEnabled: true))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('立即同步'), findsOneWidget);
    expect(find.text('复制 MCP 配置'), findsOneWidget);
    expect(find.text('图片：原图 1,500 · 仅缩略图 4,400 · 共 6,656'), findsOneWidget);
    expect(find.text('视频：原视频 300 · 仅封面 0 · 共 1,119'), findsOneWidget);
    expect(find.text('已关联：文件 759/788 · 语音 0/444'), findsOneWidget);
    expect(find.text('移动硬盘上的聊天记录快照：尚未生成'), findsOneWidget);
    expect(find.text('图片/视频封面文字识别：已识别 1,234/6,957'), findsOneWidget);
    expect(find.text('语音/视频转文字：已转写 12/682'), findsOneWidget);
  });

  const thumbHint = '电脑微信里只有缩略图的旧图片和视频，任我存只能备份到缩略图';

  testWidgets('WeChat section explains thumbnail-only images and videos',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home:
          Scaffold(body: SettingsPage(api: _WechatFakeApi(syncEnabled: true))),
    ));
    await tester.pumpAndSettle();

    expect(find.text(thumbHint), findsOneWidget);
  });

  testWidgets('WeChat section shows the hint for thumbnail-only videos alone',
      (tester) async {
    final link = _splitLink(imageThumbOnly: 0);
    link['video'] = {
      'linked': 900,
      'total': 1119,
      'original': 100,
      'thumb_only': 800,
      'missing': 219,
    };
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body:
              SettingsPage(api: _WechatFakeApi(syncEnabled: true, link: link))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('图片：原图 5,900 · 仅缩略图 0 · 共 6,656'), findsOneWidget);
    expect(find.text('视频：原视频 100 · 仅封面 800 · 共 1,119'), findsOneWidget);
    expect(find.text(thumbHint), findsOneWidget);
  });

  testWidgets('WeChat section leaves out the hint without thumbnail-only items',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body: SettingsPage(
              api: _WechatFakeApi(
                  syncEnabled: true, link: _splitLink(imageThumbOnly: 0)))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('图片：原图 5,900 · 仅缩略图 0 · 共 6,656'), findsOneWidget);
    expect(find.text(thumbHint), findsNothing);
  });

  testWidgets('WeChat section falls back to linked counts from an older node',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body: SettingsPage(
              api: _WechatFakeApi(syncEnabled: true, link: {
        'image': {'linked': 5900, 'total': 6656},
        'video': {'linked': 900, 'total': 1119},
        'file': {'linked': 759, 'total': 788},
        'voice': {'linked': 0, 'total': 444},
      }))),
    ));
    await tester.pumpAndSettle();

    expect(
        find.text('已关联：图片 5,900/6,656 · 视频 900/1,119 · 文件 759/788 · 语音 0/444'),
        findsOneWidget);
    expect(find.text(thumbHint), findsNothing);
  });

  testWidgets('WeChat section shows when the chat store was last snapshotted',
      (tester) async {
    final now = DateTime.now();
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body: SettingsPage(
              api: _WechatFakeApi(
                  syncEnabled: true,
                  snapshotAt: now.millisecondsSinceEpoch ~/ 1000))),
    ));
    await tester.pumpAndSettle();

    final hh = now.hour.toString().padLeft(2, '0');
    final mm = now.minute.toString().padLeft(2, '0');
    expect(find.text('移动硬盘上的聊天记录快照：今天 $hh:$mm'), findsOneWidget);
  });

  testWidgets('WeChat section says WeChat is starting and may need a prompt',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
          body: SettingsPage(
              api: _WechatFakeApi(syncEnabled: true, starting: true))),
    ));
    await tester.pumpAndSettle();

    expect(find.text('正在启动…（如有系统弹窗，请点"允许"）'), findsOneWidget);
  });
}
