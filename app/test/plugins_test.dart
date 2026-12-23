import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/plugins/plugins_card.dart';
import 'package:rwc_app/plugins/plugins_client.dart';

class _FakePlugins implements PluginsApi {
  List<PluginInfo> plugins;
  final calls = <String>[];
  _FakePlugins(this.plugins);

  @override
  Future<List<PluginInfo>> list() async => plugins;

  @override
  Future<PluginInfo> setEnabled(String id, bool on) async {
    calls.add('$id=$on');
    plugins = [
      for (final p in plugins)
        p.id == id
            ? PluginInfo(
                id: p.id,
                name: p.name,
                enabled: on,
                state: on ? 'running' : 'off',
              )
            : p,
    ];
    return plugins.firstWhere((p) => p.id == id);
  }
}

Widget _wrap(Widget w) => MaterialApp(home: Scaffold(body: w));

void main() {
  test('PluginInfo reads the node and says how a plugin is doing', () {
    final p = PluginInfo.fromJson({
      'id': 'rustdesk',
      'name': '远程桌面',
      'description': '像 ToDesk 一样操作其他主机',
      'permissions': ['mesh:expose', 'exec'],
      'enabled': true,
      'state': 'running',
      'health': {'status': 'ok', 'detail': 'RustDesk 在运行'},
    });
    expect(p.permissions, ['mesh:expose', 'exec']);
    expect(p.statusLine, '在运行 · RustDesk 在运行');
    expect(
      const PluginInfo(
        id: 'x',
        name: 'x',
        state: 'failed',
        reason: '启动失败：缺少模型',
      ).statusLine,
      '启动失败：缺少模型',
    );
    expect(
      const PluginInfo(id: 'x', name: 'x', state: 'unsupported').supported,
      isFalse,
    );
  });

  testWidgets('no plugins yet says the core is always on', (tester) async {
    await tester.pumpWidget(_wrap(PluginsCard(api: _FakePlugins([]))));
    await tester.pumpAndSettle();
    expect(find.textContaining('核心功能一直开着'), findsOneWidget);
  });

  testWidgets('a switch turns a plugin on and the list follows', (
    tester,
  ) async {
    final api = _FakePlugins([
      const PluginInfo(id: 'dispatch', name: '调度助手'),
      const PluginInfo(id: 'win', name: '只在 Windows', state: 'unsupported'),
    ]);
    await tester.pumpWidget(_wrap(PluginsCard(api: api)));
    await tester.pumpAndSettle();
    expect(find.text('已关闭'), findsOneWidget);
    expect(find.text('这台电脑上用不了'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('plugin-dispatch')));
    await tester.pumpAndSettle();
    expect(api.calls, ['dispatch=true']);
    expect(find.text('在运行'), findsOneWidget);

    // An unsupported plugin cannot be switched.
    await tester.tap(find.byKey(const ValueKey('plugin-win')));
    await tester.pumpAndSettle();
    expect(api.calls, ['dispatch=true']);
  });

  test(
    'a node lists every kind; one from before the kinds lists built-ins',
    () {
      final wx = PluginInfo.fromJson({
        'id': 'wechat',
        'kind': 'process',
        'name': '微信',
        'version': '1.0.0',
        'enabled': true,
        'switchable': false,
        'state': 'installed',
      });
      expect(wx.kind, pluginKindProcess);
      expect(wx.switchable, isFalse);
      expect(wx.statusLine, '已安装 · 版本 1.0.0');
      final vocab = PluginInfo.fromJson({
        'id': 'local.vocab',
        'kind': 'web',
        'name': '背单词',
        'version': '1.0.0',
        'permissions': ['memo.read', 'network:api.example.com'],
        'enabled': true,
        'switchable': false,
        'state': 'installed',
        'reason': '新版本在等你到手机上同意权限',
      });
      expect(vocab.kind, pluginKindWeb);
      expect(vocab.switchable, isFalse);
      expect(vocab.statusLine, '已安装 · 版本 1.0.0 · 新版本在等你到手机上同意权限');
      expect(vocab.permissionLine, '能做的事：读备忘录、访问 api.example.com');
      expect(
        PluginInfo.fromJson({
          'id': 'local.off',
          'kind': 'web',
          'name': '记账',
          'state': 'off',
        }).statusLine,
        '已关闭 · 在手机「我的 › 应用」里打开',
      );
      final old = PluginInfo.fromJson({
        'id': 'remote',
        'name': '远程桌面',
        'state': 'off',
      });
      expect(old.kind, pluginKindBuiltin);
      expect(old.switchable, isTrue);
      expect(
        PluginInfo.fromJson({
          'id': 'w',
          'name': 'w',
          'state': 'unsupported',
        }).switchable,
        isFalse,
      );
      expect(
        const PluginInfo(
          id: 'x',
          name: 'x',
          permissions: ['read:recordings', 'network:api.deepseek.com', 'odd'],
        ).permissionLine,
        '能做的事：读录音、访问 api.deepseek.com、odd',
      );
    },
  );

  testWidgets('the card groups the kinds; a program has no switch', (
    tester,
  ) async {
    final api = _FakePlugins([
      const PluginInfo(
        id: 'transcribe',
        name: '录音转写',
        permissions: ['read:recordings', 'exec'],
        enabled: true,
        state: 'running',
      ),
      const PluginInfo(
        id: 'wechat',
        name: '微信',
        kind: pluginKindProcess,
        version: '1.0.0',
        enabled: true,
        switchable: false,
        state: 'installed',
      ),
    ]);
    await tester.pumpWidget(_wrap(PluginsCard(api: api)));
    await tester.pumpAndSettle();
    expect(find.text('内置插件'), findsOneWidget);
    expect(find.text('单独安装的程序'), findsOneWidget);
    expect(find.textContaining('能做的事：读录音、在这台电脑上运行程序'), findsOneWidget);
    expect(find.textContaining('已安装 · 版本 1.0.0'), findsOneWidget);
    final wx = find.byKey(const ValueKey('plugin-process-wechat'));
    expect(wx, findsOneWidget);
    expect(
      find.descendant(of: wx, matching: find.byType(Switch)),
      findsNothing,
    );
  });
}
