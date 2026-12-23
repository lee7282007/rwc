import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/desktop/wechat_key_refresh.dart';
import 'package:rwc_app/desktop/wechat_keys.dart';
import 'package:rwc_app/desktop/wechat_plugin.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _KeysApi extends ApiService {
  _KeysApi(this.keys) : super('http://127.0.0.1');

  /// The status's keys section; null leaves it out (an older node).
  Map<String, dynamic>? keys;
  int syncs = 0;

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': '/tmp/pb',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': true,
        'wechat_data_dir': '',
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
  Future<Map<String, dynamic>> wechatStatus() async => {
        'enabled': true,
        'last_run_at': 1792300000,
        'errors': keys?['state'] == 'ok'
            ? const []
            : ['contact/contact.db: wechat: bad key'],
        if (keys != null) 'keys': keys,
      };

  @override
  Future<Map<String, dynamic>> wechatSyncNow() async {
    syncs++;
    keys = {'state': 'ok', 'since': 1792300100, 'dbs_failing': 0};
    return wechatStatus();
  }

  @override
  Future<Map<String, dynamic>> libraryStatus() async =>
      {'ready': true, 'waiting': const []};
}

const _bad = {'state': 'bad', 'since': 1792300000, 'dbs_failing': 3};

const _plugin = WechatPlugin(
    root: '/plugins/wechat', keysHelper: '/plugins/wechat/bin/rwc-wxkey');

/// A refresher whose helper process is faked: it prints [lines] and exits.
WechatKeyRefresher _fakeRefresher(List<String> lines,
        {bool wechatRunning = true, List<String>? started}) =>
    WechatKeyRefresher(
      helper: _plugin.keysHelper,
      runProcess: (exe, args) async =>
          ProcessResult(1, wechatRunning ? 0 : 1, '', ''),
      startProcess: (exe, args) async {
        started?.add([exe, ...args].join(' '));
        final dir = Directory.systemTemp.createTempSync('pb_wxkey_fake');
        addTearDown(() => dir.deleteSync(recursive: true));
        final script = File('${dir.path}/rwc-wxkey')
          ..writeAsStringSync(
              '#!/bin/sh\n${lines.map((l) => "echo '$l'").join('\n')}\n');
        Process.runSync('chmod', ['755', script.path]);
        return Process.start(script.path, args);
      },
    );

Future<void> _pump(WidgetTester tester, ApiService api,
    {WechatPlugin? plugin,
    WechatKeyRefresher Function(WechatPlugin)? refresher}) async {
  await tester.binding.setSurfaceSize(const Size(1200, 2400));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: SettingsPage(
        api: api,
        detectWechatPlugin: () async => plugin,
        keyRefresher: refresher,
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('bad keys with the plugin: notice and 重新获取密钥', (tester) async {
    await _pump(tester, _KeysApi(Map.of(_bad)), plugin: _plugin);
    expect(find.text(wechatKeysNotice), findsOneWidget);
    expect(find.text('重新获取密钥'), findsOneWidget);
    expect(find.textContaining(wechatKeysPluginHint), findsNothing);
    expect(find.text('需要重新获取密钥（3 个数据库）'), findsOneWidget);
  });

  testWidgets('missing keys without the plugin: notice with the plugin hint',
      (tester) async {
    await _pump(tester,
        _KeysApi({'state': 'missing', 'since': 1792300000, 'dbs_failing': 1}));
    expect(find.text('$wechatKeysNotice$wechatKeysPluginHint'), findsOneWidget);
    expect(find.text('重新获取密钥'), findsNothing);
  });

  testWidgets('keys ok: no notice, no button', (tester) async {
    await _pump(tester,
        _KeysApi({'state': 'ok', 'since': 1792300000, 'dbs_failing': 0}),
        plugin: _plugin);
    expect(find.textContaining(wechatKeysNotice), findsNothing);
    expect(find.text('重新获取密钥'), findsNothing);
  });

  testWidgets('an older node without keys: no notice', (tester) async {
    await _pump(tester, _KeysApi(null), plugin: _plugin);
    expect(find.textContaining(wechatKeysNotice), findsNothing);
    expect(find.text('重新获取密钥'), findsNothing);
  });

  testWidgets('WeChat not running: 请先打开并登录微信, the helper never starts',
      (tester) async {
    final started = <String>[];
    await _pump(tester, _KeysApi(Map.of(_bad)),
        plugin: _plugin,
        refresher: (_) =>
            _fakeRefresher(const [], wechatRunning: false, started: started));
    await tester.tap(find.text('重新获取密钥'));
    await tester.pumpAndSettle();
    expect(find.text('请先打开并登录微信'), findsOneWidget);
    expect(started, isEmpty);
  });

  testWidgets('the flow runs the helper, re-syncs and clears the notice',
      (tester) async {
    final api = _KeysApi(Map.of(_bad));
    final started = <String>[];
    await _pump(tester, api,
        plugin: _plugin,
        refresher: (_) => _fakeRefresher(const [
              '{"event":"progress","step":"read","message":"正在读取微信…"}',
              '{"event":"done","ok":true,"dbs":3}',
            ], started: started));
    await tester.tap(find.text('重新获取密钥'));
    for (var i = 0; i < 200 && find.text('微信备份已恢复').evaluate().isEmpty; i++) {
      await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 50)));
      await tester.pump(const Duration(milliseconds: 100));
    }
    expect(started, ['${_plugin.keysHelper} refresh --json']);
    expect(api.syncs, 1);
    expect(find.text('微信备份已恢复'), findsOneWidget);
    await tester.tap(find.text('好'));
    await tester.pumpAndSettle();
    expect(find.textContaining(wechatKeysNotice), findsNothing);
  });

  testWidgets('a helper error shows its message', (tester) async {
    await _pump(tester, _KeysApi(Map.of(_bad)),
        plugin: _plugin,
        refresher: (_) => _fakeRefresher(const [
              '{"event":"error","code":"unsupported_version","message":"这个版本的微信还不支持，请等插件更新"}',
            ]));
    await tester.tap(find.text('重新获取密钥'));
    for (var i = 0;
        i < 200 && find.text('这个版本的微信还不支持，请等插件更新').evaluate().isEmpty;
        i++) {
      await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 50)));
      await tester.pump(const Duration(milliseconds: 100));
    }
    expect(find.text('这个版本的微信还不支持，请等插件更新'), findsOneWidget);
  });

  group('sidebar', () {
    testWidgets('shows 微信需要重新获取密钥 with the notice on hover', (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.centerLeft,
            child: Sidebar(
              selected: SidebarPage.photos,
              onSelect: (_) {},
              serverRunning: true,
              userEmail: 'alice',
              wechatKeysWarning: true,
            ),
          ),
        ),
      ));
      expect(find.text(wechatKeysSidebarLabel), findsOneWidget);
      final tip = tester.widget<Tooltip>(find.ancestor(
          of: find.text(wechatKeysSidebarLabel),
          matching: find.byType(Tooltip)));
      expect(tip.message, wechatKeysNotice);
    });

    testWidgets('no warning while keys are fine', (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.centerLeft,
            child: Sidebar(
              selected: SidebarPage.photos,
              onSelect: (_) {},
              serverRunning: true,
              userEmail: 'alice',
            ),
          ),
        ),
      ));
      expect(find.text(wechatKeysSidebarLabel), findsNothing);
    });
  });
}
