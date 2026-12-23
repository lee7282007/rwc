import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/projects/phone_hosts_screen.dart';
import 'package:rwc_app/projects/project_models.dart';
import 'package:rwc_app/projects/projects_client.dart';

const _claude = [
  AgentProviderInfo(id: 'claude', name: 'Claude Code', available: true),
];

AgentHost _info(String name, AgentLogin? login) => AgentHost(
      name: name,
      operateEnabled: true,
      providers: _claude,
      login: login,
      quota: AgentQuota(
        status: 'allowed',
        left: 0.2,
        fiveHour: AgentQuotaWindow(
            utilization: 0.01,
            resetsAt: DateTime.now().add(const Duration(hours: 2))),
        sevenDay: AgentQuotaWindow(
            utilization: 0.78,
            resetsAt: DateTime.now().add(const Duration(days: 2))),
        seenAt: DateTime.now(),
      ),
    );

class _Store implements AgentsStore {
  _Store(this.host);
  AgentHost host;

  @override
  Future<AgentsSnapshot> snapshot({int since = -1, int wait = 0}) async =>
      AgentsSnapshot(host: host, threads: const []);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _Api implements ProjectsApi {
  final mac = _Store(_info(
      'mac',
      AgentLogin(
          state: 'ok',
          via: 'rwc',
          label: '主号',
          checkedAt: DateTime.now().subtract(const Duration(minutes: 2)))));
  final win =
      _Store(_info('win', const AgentLogin(state: 'unchecked', via: 'claude')));
  final checked = <String>[];

  @override
  Future<List<ProjectHost>> hosts() async => const [
        ProjectHost(
            nodeId: '',
            name: 'mac.pb',
            role: 'primary',
            online: true,
            self: true),
        ProjectHost(nodeId: 'w1', name: 'win.pb', online: true),
        ProjectHost(nodeId: 'n1', name: 'linuxbox.pb', online: false),
      ];

  @override
  AgentsStore agents(ProjectHost host) => host.self ? mac : win;

  @override
  Future<AgentHost> refreshQuota(ProjectHost host) async {
    checked.add(host.name);
    final s = host.self ? mac : win;
    return s.host = _info(
        host.name,
        AgentLogin(
            state: 'expired',
            via: 'claude',
            problem: '这台电脑上的 Claude Code 没有登录，或者登录失效了。',
            checkedAt: DateTime.now()));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  testWidgets('电脑 shows each login and checks the ones not checked lately',
      (tester) async {
    final api = _Api();
    await tester.pumpWidget(MaterialApp(home: PhoneHostsScreen(api: api)));
    await tester.pumpAndSettle();

    expect(find.textContaining('已登录 · 主号'), findsOneWidget);
    expect(find.textContaining('7 天内已用 78%'), findsNWidgets(2));
    expect(find.text('不在线'), findsOneWidget);
    // Only Windows had not been checked: it is now, and it is logged out.
    expect(api.checked, ['win.pb']);
    expect(find.textContaining('登录失效 · '), findsOneWidget);
    expect(find.textContaining('没有登录，或者登录失效了'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('phone-host-check-mac.pb')));
    await tester.pumpAndSettle();
    expect(api.checked, ['win.pb', 'mac.pb']);
  });

  test('an old node says it cannot tell', () {
    final l = loginLine(
        const AgentHost(name: 'x', providers: _claude), DateTime.now());
    expect(l.text, contains('旧了'));
  });
}
