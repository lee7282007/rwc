import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/mesh/mesh_client.dart';
import 'package:rwc_app/mesh/mesh_desktop_card.dart';
import 'package:rwc_app/mesh/mesh_desktop_viewer.dart';
import 'package:rwc_app/mesh/mesh_first_run.dart';
import 'package:rwc_app/mesh/mesh_models.dart';

class FakeNode implements MeshNodeApi {
  MeshSettings settings = const MeshSettings();
  bool sshConfig = false;
  final updates = <MeshSettings>[];

  MeshStatus get current => MeshStatus(
        state: settings.enabled ? 'running' : 'off',
        name: 'alicemac-mini.pb',
        ip4: '10.77.0.1',
        relay: true,
        role: primary ? 'primary' : 'secondary',
        settings: settings,
        peers: settings.enabled
            ? [
                MeshPeer(
                    nodeId: 'n2',
                    name: 'desk.pb',
                    ip4: '10.77.0.2',
                    online: true,
                    path: 'direct',
                    latencyMs: 3.4,
                    ssh: true,
                    desktop: 'rustdesk',
                    role: primary ? 'secondary' : 'primary'),
                MeshPeer(
                    nodeId: 'n3',
                    name: 'aixinjiao.pb',
                    ip4: '10.77.0.3',
                    online: true,
                    path: 'relay'),
              ]
            : const [],
      );

  @override
  Future<MeshStatus> status() async => current;

  @override
  Future<MeshStatus> update(MeshSettings s) async {
    updates.add(s);
    settings = s;
    return current;
  }

  @override
  Future<bool> sshConfigInstalled() async => sshConfig;

  @override
  Future<bool> setSSHConfig(bool install) async => sshConfig = install;

  final answers = <String, bool>{};
  bool primary = false;

  final opened = <String>[];
  MeshException? openError;

  /// The 远程桌面与终端 plugin is switched off on this computer.
  bool remoteOff = false;
  static const _off = MeshException('plugin_off', '插件「远程桌面与终端」没有打开');

  @override
  Future<MeshDesktopInfo> desktopInfo() async {
    if (remoteOff) throw _off;
    return MeshDesktopInfo(
        allowed: settings.desktop,
        listening: rd.listening,
        hint: '在「主机互联」里安装远程桌面组件 RustDesk');
  }

  @override
  Future<MeshDesktopSession> openDesktop(String host) async {
    if (remoteOff) throw _off;
    if (openError != null) throw openError!;
    opened.add(host);
    return MeshDesktopSession(
        host: host,
        kind: 'rustdesk',
        address: '127.0.0.1:53211',
        url: '',
        password: 'pw',
        viewer: rd.installed ? rd.path : '');
  }

  MeshRustDesk rd = const MeshRustDesk(path: '/opt/rustdesk');
  final setups = <bool>[];
  MeshException? setupError;
  String permissionsAfterSetup = '';

  @override
  Future<MeshRustDesk> rustDesk() async => rd;

  @override
  Future<MeshRustDesk> setupRustDesk({required bool serve}) async {
    setups.add(serve);
    if (setupError != null) throw setupError!;
    return rd = MeshRustDesk(
        installed: true,
        path: rd.path,
        serving: serve || rd.serving,
        listening: serve || rd.listening,
        permissions: serve ? permissionsAfterSetup : '');
  }

  @override
  Future<void> setPrimary({String nodeId = ''}) async => primary = true;

  @override
  Future<MeshJoinRequest> lookupJoin(String code) async {
    if (code.toUpperCase().replaceAll('-', '') != 'ABCDEFGH') {
      throw const MeshException('not_found', '没有这个代码，或者已经过期（代码 10 分钟内有效）');
    }
    return const MeshJoinRequest(
        code: 'ABCD-EFGH',
        hostname: 'aixinjiao',
        os: 'linux',
        ip: '203.0.113.7');
  }

  @override
  Future<void> answerJoin(String code, {required bool approve}) async =>
      answers[code] = approve;
}

Widget _wrap(Widget child) =>
    MaterialApp(home: Scaffold(body: SingleChildScrollView(child: child)));

void main() {
  group('desktop 主机互联 card', () {
    testWidgets('switching on asks first, then shows this host and the others',
        (tester) async {
      final node = FakeNode();
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      expect(find.text('其他主机'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('mesh-enabled')));
      await tester.pumpAndSettle();
      expect(find.text('打开主机互联？'), findsOneWidget);
      await tester.tap(find.text('打开'));
      await tester.pumpAndSettle();

      expect(node.updates.single.enabled, isTrue);
      expect(node.updates.single.ssh, isFalse,
          reason: 'SSH stays off until asked for');
      expect(find.textContaining('alicemac-mini.pb'), findsOneWidget);
      expect(find.text('desk.pb'), findsOneWidget);
      expect(find.text('直连 3ms'), findsOneWidget);
      expect(find.text('中转'), findsOneWidget);
    });

    testWidgets('SSH needs its own confirmation and cancelling changes nothing',
        (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('mesh-ssh')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('取消'));
      await tester.pumpAndSettle();
      expect(node.updates, isEmpty);

      await tester.tap(find.byKey(const ValueKey('mesh-ssh')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('允许'));
      await tester.pumpAndSettle();
      expect(node.updates.single.ssh, isTrue);
      expect(node.updates.single.enabled, isTrue);
    });

    testWidgets('writes and removes the ssh config', (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      await tester.tap(find.text('写入'));
      await tester.pumpAndSettle();
      expect(node.sshConfig, isTrue);
      expect(find.textContaining('已写入 ~/.ssh/config'), findsOneWidget);
      await tester.tap(find.text('移除'));
      await tester.pumpAndSettle();
      expect(node.sshConfig, isFalse);
    });
  });

  group('远程桌面', () {
    testWidgets('allowing it the first time installs RustDesk, after asking',
        (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('mesh-desktop')));
      await tester.pumpAndSettle();
      expect(
          find.textContaining('第一次要安装远程桌面组件 $remoteDeskName'), findsOneWidget);
      await tester.tap(find.text('取消'));
      await tester.pumpAndSettle();
      expect(node.updates, isEmpty);
      expect(node.setups, isEmpty);

      await tester.tap(find.byKey(const ValueKey('mesh-desktop')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('安装并允许'));
      await tester.pumpAndSettle();
      expect(node.setups, [true]);
      expect(node.updates.single.desktop, isTrue);
      expect(node.updates.single.ssh, isFalse);
      expect(find.textContaining('$remoteDeskShort 在运行'), findsOneWidget);
      expect(
          find.byKey(const ValueKey('mesh-rustdesk-progress')), findsNothing);
    });

    testWidgets('declining the system prompt leaves it off', (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..setupError = const MeshException('declined', '没有允许：系统的授权框点了取消');
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('安装并允许'));
      await tester.pumpAndSettle();
      expect(node.updates, isEmpty);
      expect(find.text('没有装：系统的授权框点了取消'), findsOneWidget);
    });

    testWidgets('on a Mac it then shows where to allow RustDesk',
        (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..permissionsAfterSetup = '给 RustDesk 打开「录屏与系统录音」和「辅助功能」';
      final panes = <String>[];
      await tester.pumpWidget(_wrap(MeshDesktopCard(
          api: node,
          pollEvery: const Duration(hours: 1),
          openSettings: (p) async => panes.add(p))));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('安装并允许'));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('mesh-rustdesk-permissions')),
          findsOneWidget);
      await tester.tap(find.text('打开「录屏与系统录音」'));
      await tester.tap(find.text('打开「辅助功能」'));
      expect(panes, ['Privacy_ScreenCapture', 'Privacy_Accessibility']);
      await tester.tap(find.text('已打开'));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('mesh-rustdesk-permissions-button')),
          findsOneWidget,
          reason: 'it can be found again later');
    });

    testWidgets('allowed but RustDesk not running offers to set it up again',
        (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true, desktop: true);
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      expect(find.text('远程桌面组件没有在运行'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('mesh-rustdesk-repair')));
      await tester.pumpAndSettle();
      expect(node.setups, [true]);
      expect(find.byKey(const ValueKey('mesh-rustdesk-repair')), findsNothing);
    });

    testWidgets('opens a RustDesk host with its password', (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..rd = const MeshRustDesk(installed: true, path: '/opt/rustdesk');
      final viewed = <MeshDesktopSession>[];
      await tester.pumpWidget(_wrap(MeshDesktopCard(
          api: node,
          pollEvery: const Duration(hours: 1),
          openViewer: (s) async {
            viewed.add(s);
            return true;
          })));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-desk.pb')));
      await tester.pumpAndSettle();
      expect(viewed.single.viewer, '/opt/rustdesk');
      expect(viewed.single.password, 'pw');
      expect(find.text('正在打开 desk.pb 的屏幕'), findsOneWidget);
      expect(node.setups, isEmpty);
    });

    testWidgets('with no RustDesk here, installs it first to look',
        (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      final viewed = <MeshDesktopSession>[];
      await tester.pumpWidget(_wrap(MeshDesktopCard(
          api: node,
          pollEvery: const Duration(hours: 1),
          openViewer: (s) async {
            viewed.add(s);
            return true;
          })));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-desk.pb')));
      await tester.pumpAndSettle();
      expect(find.text('这台电脑上还没有远程桌面组件'), findsOneWidget);
      await tester.tap(find.text('安装'));
      await tester.pumpAndSettle();
      expect(node.setups, [false],
          reason: 'looking needs no set-up for others');
      expect(node.opened, ['desk.pb', 'desk.pb']);
      expect(viewed.single.viewer, '/opt/rustdesk');
    });

    testWidgets('when RustDesk does not open by itself, shows the address',
        (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..rd = const MeshRustDesk(installed: true, path: '/opt/rustdesk');
      await tester.pumpWidget(_wrap(MeshDesktopCard(
          api: node,
          pollEvery: const Duration(hours: 1),
          openViewer: (s) async => false)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-desk.pb')));
      await tester.pumpAndSettle();
      expect(find.text('$remoteDeskShort 没有自己打开'), findsOneWidget);
      expect(find.text('127.0.0.1:53211'), findsOneWidget);
      expect(find.text('密码：pw'), findsOneWidget);
    });

    testWidgets('says why when RustDesk is not running there', (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..openError =
            const MeshException('desktop_off', '那台电脑上的 RustDesk 没有在运行');
      await tester.pumpWidget(_wrap(MeshDesktopCard(
          api: node,
          pollEvery: const Duration(hours: 1),
          openViewer: (s) async => fail('nothing to open'))));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-desk.pb')));
      await tester.pumpAndSettle();
      expect(find.text('没打开：那台电脑上的 RustDesk 没有在运行'), findsOneWidget);
    });

    testWidgets('with the plugin off, says where to switch it on',
        (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true, desktop: true)
        ..remoteOff = true;
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('mesh-remote-off')), findsOneWidget);
      expect(find.byKey(const ValueKey('mesh-desktop')), findsNothing);
      expect(find.byKey(const ValueKey('mesh-desktop-desk.pb')), findsNothing,
          reason: 'no screen is opened from here with the plugin off');
    });

    test('RustDesk here opens the far side with its password', () async {
      const rd = MeshDesktopSession(
          host: 'win.pb',
          kind: 'rustdesk',
          address: '127.0.0.1:7',
          url: '',
          password: 'pw',
          viewer: r'C:\Program Files\RustDesk\rustdesk.exe');
      expect(desktopViewerCommand(rd), [
        r'C:\Program Files\RustDesk\rustdesk.exe',
        '--connect',
        '127.0.0.1:7',
        '--password',
        'pw'
      ]);
      expect(
          await openDesktopViewer(
              const MeshDesktopSession(
                  host: 'win.pb', kind: 'rustdesk', address: 'x', url: ''),
              start: (_, __) async => fail('no RustDesk to start')),
          isFalse);

      // RustDesk still open after a moment counts as opened; one that
      // fails at once, or is not there at all, does not.
      expect(await openDesktopViewer(rd, start: (_, __) async => null), isTrue);
      expect(await openDesktopViewer(rd, start: (_, __) async => 1), isFalse);
      expect(
          await openDesktopViewer(rd,
              start: (_, __) async => throw const ProcessException('x', [])),
          isFalse);
    });

    test('settings keep the desktop choice on the way to the node', () {
      const s = MeshSettings(enabled: true, desktop: true);
      expect(s.toJson()['desktop'], isTrue);
      expect(MeshSettings.fromJson(s.toJson()).desktop, isTrue);
      expect(s.copyWith(ssh: true).desktop, isTrue);
    });
  });

  testWidgets('shows who is the 主节点 and can make this computer it',
      (tester) async {
    final node = FakeNode()..settings = const MeshSettings(enabled: true);
    await tester.pumpWidget(
        _wrap(MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
    await tester.pumpAndSettle();
    expect(find.textContaining('子节点'), findsWidgets);
    expect(find.text('主节点'), findsOneWidget, reason: 'desk.pb is primary');

    await tester.tap(find.byKey(const ValueKey('mesh-make-primary')));
    await tester.pumpAndSettle();
    expect(find.textContaining('现在的主节点 desk.pb 会变成子节点'), findsOneWidget);
    await tester.tap(find.text('设为主节点').last);
    await tester.pumpAndSettle();
    expect(node.primary, isTrue);
    expect(find.textContaining('·  主节点'), findsOneWidget);
    expect(find.byKey(const ValueKey('mesh-make-primary')), findsNothing);
  });

  group('first run asks about 远程桌面 once', () {
    Future<void> run(WidgetTester tester, FakeNode node) async {
      await tester.pumpWidget(MaterialApp(
          home: Builder(
              builder: (ctx) => Scaffold(
                  body: TextButton(
                      onPressed: () => offerMeshDesktop(ctx, () => node,
                          every: const Duration(milliseconds: 10)),
                      child: const Text('go'))))));
      await tester.tap(find.text('go'));
      await tester.pumpAndSettle();
    }

    testWidgets('allowed: RustDesk set up to serve, and 远程桌面 on',
        (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true, sshAsked: true);
      await run(tester, node);
      expect(find.byKey(const ValueKey('mesh-desktop-offer')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-offer-ok')));
      await tester.pumpAndSettle();
      expect(node.setups, [true]);
      expect(node.updates.single.desktop, isTrue);
      expect(node.updates.single.desktopAsked, isTrue);
      expect(node.updates.single.sshAsked, isTrue);
    });

    testWidgets('on a Mac it shows where to allow RustDesk', (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..permissionsAfterSetup = '要在 系统设置 › 隐私与安全性 里允许录屏和辅助功能';
      await run(tester, node);
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-offer-ok')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('mesh-desktop-offer-permissions')),
          findsOneWidget);
    });

    testWidgets('later: nothing installed, but not asked again',
        (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await run(tester, node);
      await tester.tap(find.byKey(const ValueKey('mesh-desktop-offer-later')));
      await tester.pumpAndSettle();
      expect(node.setups, isEmpty);
      expect(node.updates.single.desktop, isFalse);
      expect(node.updates.single.desktopAsked, isTrue);

      node.updates.clear();
      await run(tester, node);
      expect(find.byKey(const ValueKey('mesh-desktop-offer')), findsNothing);
      expect(node.updates, isEmpty);
    });

    testWidgets('not while the 远程桌面与终端 plugin is off', (tester) async {
      final node = FakeNode()
        ..settings = const MeshSettings(enabled: true)
        ..remoteOff = true;
      await run(tester, node);
      expect(find.byKey(const ValueKey('mesh-desktop-offer')), findsNothing);
      expect(node.updates, isEmpty);
    });
  });

  group('first run asks about SSH once', () {
    Future<void> run(WidgetTester tester, FakeNode node) async {
      await tester.pumpWidget(MaterialApp(
          home: Builder(
              builder: (ctx) => Scaffold(
                  body: TextButton(
                      onPressed: () => offerMeshSSH(ctx, () => node,
                          every: const Duration(milliseconds: 10)),
                      child: const Text('go'))))));
      await tester.tap(find.text('go'));
      await tester.pumpAndSettle();
    }

    testWidgets('both ticked: SSH on and ssh config written', (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await run(tester, node);
      expect(find.byKey(const ValueKey('mesh-ssh-offer')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('mesh-offer-ok')));
      await tester.pumpAndSettle();
      expect(node.updates.single.ssh, isTrue);
      expect(node.updates.single.sshAsked, isTrue);
      expect(node.sshConfig, isTrue);
    });

    testWidgets('later: nothing opened, but not asked again', (tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await run(tester, node);
      await tester.tap(find.byKey(const ValueKey('mesh-offer-later')));
      await tester.pumpAndSettle();
      expect(node.updates.single.ssh, isFalse);
      expect(node.updates.single.sshAsked, isTrue);
      expect(node.sshConfig, isFalse);

      node.updates.clear();
      await run(tester, node);
      expect(find.byKey(const ValueKey('mesh-ssh-offer')), findsNothing);
      expect(node.updates, isEmpty);
    });
  });

  group('adding a server on the desktop', () {
    Future<FakeNode> openCard(WidgetTester tester) async {
      final node = FakeNode()..settings = const MeshSettings(enabled: true);
      await tester.pumpWidget(_wrap(
          MeshDesktopCard(api: node, pollEvery: const Duration(hours: 1))));
      await tester.pumpAndSettle();
      return node;
    }

    testWidgets('approves a server by its code', (tester) async {
      final account = await openCard(tester);
      await tester.tap(find.byKey(const ValueKey('mesh-add-server')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('mesh-join-code')), 'abcdefgh');
      await tester.tap(find.byKey(const ValueKey('mesh-join-next')));
      await tester.pumpAndSettle();
      expect(find.text('让「aixinjiao」加入主机互联？'), findsOneWidget);
      expect(find.textContaining('203.0.113.7'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('mesh-join-approve')));
      await tester.pump();
      await tester.pump(const Duration(seconds: 4));
      await tester.pumpAndSettle();
      expect(account.answers, {'ABCD-EFGH': true});
    });

    testWidgets('a wrong code says so and approves nothing', (tester) async {
      final account = await openCard(tester);
      await tester.tap(find.byKey(const ValueKey('mesh-add-server')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('mesh-join-code')), 'WRONG-CODE');
      await tester.tap(find.byKey(const ValueKey('mesh-join-next')));
      await tester.pumpAndSettle();
      expect(find.textContaining('没有这个代码'), findsOneWidget);
      expect(account.answers, isEmpty);
    });

    testWidgets('declining tells the server no', (tester) async {
      final account = await openCard(tester);
      await tester.tap(find.byKey(const ValueKey('mesh-add-server')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('mesh-join-code')), 'ABCD-EFGH');
      await tester.tap(find.byKey(const ValueKey('mesh-join-next')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mesh-join-decline')));
      await tester.pumpAndSettle();
      expect(account.answers, {'ABCD-EFGH': false});
    });
  });
}
