import 'dart:async';

import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_files.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/desktop/pages/claude_accounts_dialog.dart';
import 'package:rwc_app/desktop/pages/projects_page.dart';
import 'package:rwc_app/desktop/pages/hosts_page.dart';
import 'package:rwc_app/mesh/mesh_client.dart';
import 'package:rwc_app/mesh/mesh_models.dart';
import 'package:rwc_app/projects/node_choice.dart';
import 'package:rwc_app/projects/phone_projects_screen.dart';
import 'package:rwc_app/projects/project_models.dart';
import 'package:rwc_app/projects/projects_client.dart';
import 'package:rwc_app/projects/projects_model.dart';
import 'package:shared_preferences/shared_preferences.dart';

AgentThread _thread(String id, String cwd, String title) => AgentThread(
      id: id,
      cwd: cwd,
      title: title,
      status: 'idle',
      createdAt: DateTime(2026, 11, 15),
      updatedAt: DateTime(2026, 11, 15),
    );

AgentHost _host(
  String name, {
  double? used,
  bool operate = true,
  bool claude = true,
  bool sync = false,
}) =>
    AgentHost(
      name: name,
      operateEnabled: operate,
      projectSync: sync,
      providers: [
        AgentProviderInfo(
          id: 'claude',
          name: 'Claude Code',
          available: claude,
          version: '2.1.308 (Claude Code)',
        ),
      ],
      quota: used == null
          ? null
          : AgentQuota(
              status: 'allowed',
              left: 1 - used,
              fiveHour: AgentQuotaWindow(
                utilization: used,
                resetsAt: DateTime.now().add(const Duration(hours: 2)),
              ),
              sevenDay: AgentQuotaWindow(
                utilization: 0.3,
                resetsAt: DateTime.now().add(const Duration(days: 3)),
              ),
              seenAt: DateTime.now().subtract(const Duration(minutes: 5)),
            ),
    );

class _Agents implements AgentsStore {
  _Agents(this.host, this.threads);
  AgentHost host;
  final List<AgentThread> threads;
  final created = <String>[];

  /// What the open conversation reads, one answer per fetch; then it waits.
  final views = <AgentView>[];

  @override
  Future<AgentView> view(String id,
          {int after = 0, int pv = -1, int wait = 0}) =>
      views.isEmpty
          ? Completer<AgentView>().future
          : Future.value(views.removeAt(0));

  /// A long poll waits for a change, as a node's does: none comes here.
  @override
  Future<AgentsSnapshot> snapshot({int since = -1, int wait = 0}) async {
    if (wait > 0) return Completer<AgentsSnapshot>().future;
    if (hold case final h?) await h.future;
    return AgentsSnapshot(host: host, threads: threads);
  }

  /// While set, reading the host waits for it: a far or sleeping host.
  Completer<void>? hold;

  @override
  Future<AgentThread> create({
    required String cwd,
    required String text,
    String mode = 'auto',
    String model = '',
    String effort = '',
    List<AgentAttachment> files = const [],
  }) async {
    created.add('$cwd|$text|$mode');
    throw const AgentsException('operate_disabled', '这台电脑还没允许手机控制 AI');
  }

  /// "rename id title", "archive id true|false", "stop id".
  final calls = <String>[];

  AgentThread _change(String id, AgentThread Function(AgentThread) f) {
    final i = threads.indexWhere((t) => t.id == id);
    return threads[i] = f(threads[i]);
  }

  static AgentThread _with(AgentThread t,
          {String? title, String? status, bool? archived}) =>
      AgentThread(
        id: t.id,
        cwd: t.cwd,
        title: title ?? t.title,
        status: status ?? t.status,
        createdAt: t.createdAt,
        updatedAt: t.updatedAt,
        archived: archived ?? t.archived,
      );

  @override
  Future<AgentThread> rename(String id, String title) async {
    calls.add('rename $id $title');
    return _change(id, (t) => _with(t, title: title));
  }

  @override
  Future<AgentThread> stop(String id) async {
    calls.add('stop $id');
    return _change(id, (t) => _with(t, status: 'stopped'));
  }

  @override
  Future<void> delete(String id) async {
    calls.add('delete $id');
    threads.removeWhere((t) => t.id == id);
  }

  @override
  Future<AgentThread> archive(String id, bool archived) async {
    calls.add('archive $id $archived');
    return _change(
        id,
        (t) =>
            _with(t, archived: archived, status: archived ? 'stopped' : null));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// The 主节点's copy of a conversation whose host is offline.
class _Kept implements AgentsStore {
  _Kept(this.host, this.api);
  final String host;
  final _Api api;
  final moves = <String>[];

  @override
  Future<AgentView> view(String id,
      {int after = 0, int pv = -1, int wait = 0}) {
    if (wait > 0) return Completer<AgentView>().future;
    final k = api.keptList.firstWhere((k) => k.thread.id == id);
    return Future.value(AgentView(thread: k.thread.kept(k.project)));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

const _projects = [
  RegistryProject(
    name: 'zhongcan',
    title: '中餐知识库',
    code: [ProjectCode(host: 'mac.pb', path: '~/zc')],
    memoryFiles: 38,
  ),
  RegistryProject(
    name: 'stock',
    code: [
      ProjectCode(host: 'mac.pb', path: '~/stock'),
      ProjectCode(host: 'win.pb', path: r'C:\rwc\projects\stock'),
    ],
  ),
  RegistryProject(
    name: 'knowledge',
    code: [ProjectCode(host: 'gpu', path: '/x')],
  ),
];

class _Api implements ProjectsApi {
  /// What the 主节点 keeps of every host's conversations.
  final keptList = <KeptThread>[];

  @override
  Future<List<KeptThread>> keptThreads(ProjectHost primary) async => keptList;

  @override
  AgentsStore kept(ProjectHost primary, String host) => _Kept(host, this);

  _Api({
    this.selfPrimary = true,
    this.primaryOnline = true,
    this.lend = false,
  }) : win = _Agents(_host('win.pb', used: 0.3, sync: lend), []);
  final List<RegistryProject> projects = _projects;

  /// Whether this computer (mac.pb) is the 主节点; when not, win.pb is.
  final bool selfPrimary;
  final bool primaryOnline;
  final registryFrom = <String>[];

  /// The Mac keeps its projects in its project root and lends them.
  final bool lend;
  final mac = _Agents(_host('mac.pb', used: 0.8), [
    _thread('t1', '/Users/alice/zc', '改详情页'),
  ]);
  final _Agents win;
  final probed = <String>[];
  final prepared = <String>[];

  @override
  Future<List<RegistryProject>> registry(ProjectHost primary) async {
    registryFrom.add(primary.name);
    if (!primary.isPrimary) return const [];
    return [
      ...projects,
      for (var i = 1; i <= made.length; i++)
        RegistryProject(name: 'chat-$i', title: made[i - 1]),
    ];
  }

  @override
  Future<List<ProjectHost>> hosts() async => [
        ProjectHost(
          nodeId: '',
          name: 'mac.pb',
          role: selfPrimary ? 'primary' : 'secondary',
          online: true,
          self: true,
        ),
        ProjectHost(
          nodeId: 'w1',
          name: 'win.pb',
          role: selfPrimary ? 'secondary' : 'primary',
          online: selfPrimary || primaryOnline,
        ),
        const ProjectHost(nodeId: 'n1', name: 'linuxbox.pb', online: false),
      ];

  /// Titles of the projects 新对话 made, and the hosts that pulled them.
  final made = <String>[];
  final pulled = <String>[];

  @override
  Future<RegistryProject> newProject(ProjectHost primary, String title) async {
    if (!primary.isPrimary) {
      throw const AgentsException('not_primary', '新项目只能建在主节点上');
    }
    made.add(title);
    return RegistryProject(name: 'chat-${made.length}', title: title);
  }

  @override
  Future<HostFolders> pullProjects(ProjectHost host) async {
    pulled.add(host.name);
    return folders(host);
  }

  /// What each host's Claude sums a message up as; a host not here fails.
  final summaries = <String, String>{'win.pb': '记账小程序'};

  /// "host|text" asked to sum up, and "host|name|title" put in the 项目名册.
  final summarized = <String>[];
  final retitled = <String>[];

  @override
  Future<String> summarizeTitle(ProjectHost host, String text) async {
    summarized.add('${host.name}|$text');
    final s = summaries[host.name];
    if (s == null) throw const AgentsException('no_title', 'Claude 没有回答');
    return s;
  }

  @override
  Future<RegistryProject> retitleProject(
      ProjectHost primary, String name, String title) async {
    retitled.add('${primary.name}|$name|$title');
    return RegistryProject(name: name, title: title);
  }

  /// "host|name|archived" put in the 项目名册.
  final archived = <String>[];

  @override
  Future<RegistryProject> archiveProject(
      ProjectHost primary, String name, bool archived) async {
    this.archived.add('${primary.name}|$name|$archived');
    final p = projects.firstWhere((p) => p.name == name);
    return RegistryProject(
        name: name, title: p.title, code: p.code, archived: archived);
  }

  @override
  Future<HostFolders> folders(ProjectHost host) async {
    final base = await _baseFolders(host);
    final primary = host.self == selfPrimary;
    if (!primary && !pulled.contains(host.name)) return base;
    return HostFolders(root: base.root, folders: {
      ...base.folders,
      for (var i = 1; i <= made.length; i++)
        'chat-$i': host.self
            ? '${base.root.isEmpty ? '/Users/alice' : base.root}/chat-$i'
            : 'C:\\rwc\\projects\\chat-$i',
    });
  }

  Future<HostFolders> _baseFolders(ProjectHost host) async {
    if (lend) {
      return host.self
          ? const HostFolders(
              root: '/Volumes/WD/projects',
              folders: {
                'zhongcan': '/Volumes/WD/projects/zhongcan',
                'stock': '/Volumes/WD/projects/stock',
                'knowledge': '/Users/alice/k',
              },
            )
          : const HostFolders(
              root: r'C:\rwc\projects',
              folders: {
                'zhongcan': r'C:\rwc\projects\zhongcan',
                'stock': r'C:\rwc\projects\stock',
                'knowledge': r'C:\rwc\projects\knowledge',
              },
            );
    }
    return host.self
        ? const HostFolders(
            folders: {
              'zhongcan': '/Users/alice/zc',
              'stock': '/Users/alice/stock',
              'knowledge': '/Users/alice/k',
            },
          )
        : const HostFolders(folders: {'stock': r'C:\rwc\projects\stock'});
  }

  @override
  AgentsStore agents(ProjectHost host) => host.self ? mac : win;

  final logins = <String, ClaudeLogin>{
    'mac.pb': ClaudeLogin(
      hasToken: true,
      label: '旧号',
      expiresAt: DateTime(2027, 11, 16),
    ),
    'win.pb': const ClaudeLogin(),
  };
  final finished = <String>[];

  @override
  Future<ClaudeLogin> claudeLogin(ProjectHost host) async => logins[host.name]!;

  @override
  Future<ClaudeLoginPending> startClaudeLogin(ProjectHost host) async =>
      const ClaudeLoginPending(
        id: 'l1',
        url: 'https://claude.com/cai/oauth/authorize?code=true',
      );

  @override
  Future<ClaudeLogin> finishClaudeLogin(
    ProjectHost host,
    String id,
    String code,
    String label,
  ) async {
    finished.add('${host.name}|$id|$code|$label');
    if (code != 'good#code') {
      throw const AgentsException('login_failed', 'Claude Code 没给出登录令牌就退出了');
    }
    return logins[host.name] = ClaudeLogin(
      hasToken: true,
      label: label,
      expiresAt: DateTime(2027, 11, 16),
    );
  }

  @override
  Future<void> cancelClaudeLogin(ProjectHost host, String id) async {}

  @override
  Future<ClaudeLogin> logoutClaude(ProjectHost host) async =>
      logins[host.name] = const ClaudeLogin();

  @override
  Future<String> prepareProject(ProjectHost host, String cwd) async {
    prepared.add('${host.name}|$cwd');
    return '从主节点同步了 12 个文件';
  }

  @override
  Future<AgentHost> refreshQuota(ProjectHost host) async {
    probed.add(host.name);
    final a = host.self ? mac : win;
    return a.host = _host(host.name, used: 0.1);
  }
}

HostCandidate _c(
  String name,
  AgentHost? info, {
  String? folder = '/p',
  bool online = true,
  bool self = false,
}) =>
    HostCandidate(
      host: ProjectHost(nodeId: name, name: name, online: online, self: self),
      info: info,
      folder: folder,
    );

Future<void> _pumpPage(WidgetTester tester, _Api api) async {
  await tester.binding.setSurfaceSize(const Size(1200, 900));
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(body: ProjectsPage(api: api)),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _pumpNodes(WidgetTester tester, _Api api) async {
  await tester.binding.setSurfaceSize(const Size(1200, 900));
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(body: HostsPage(projects: api)),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('a restart opens the conversation open before it',
      (tester) async {
    SharedPreferences.setMockInitialValues(
        {'projects.last_open': 'zhongcan\nmac.pb\nt1'});
    await _pumpPage(tester, _Api());
    expect(find.byKey(const ValueKey('thread-mac.pb-t1')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('new-thread')));
    await tester.pumpAndSettle();
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getString('projects.last_open'), '');

    await tester.tap(find.byKey(const ValueKey('project-stock')));
    await tester.pumpAndSettle();
    expect(prefs.getString('projects.last_open'), 'stock\n\n');
  });

  testWidgets('a restart with nothing saved, or a project gone, opens 新对话',
      (tester) async {
    SharedPreferences.setMockInitialValues(
        {'projects.last_open': 'gone\nmac.pb\nt1'});
    await _pumpPage(tester, _Api());
    expect(
        tester.widget<Text>(find.byKey(const ValueKey('composer-title'))).data,
        '新对话');
  });

  testWidgets(
      'the list kept from last time shows at once; a slow host holds up '
      'only its own conversations', (tester) async {
    await _pumpPage(tester, _Api());
    await tester.pump(const Duration(seconds: 3)); // kept a moment after
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getString(projectsCacheKey), contains('改详情页'));
    await tester.pumpWidget(const SizedBox());

    // Opened again: no host has answered yet.
    final api = _Api();
    api.mac.hold = Completer<void>();
    api.win.hold = Completer<void>();
    await tester
        .pumpWidget(MaterialApp(home: Scaffold(body: ProjectsPage(api: api))));
    await tester.pump();
    await tester.pump();
    expect(find.byKey(const ValueKey('projects-loading')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('thread-row-t1')), findsOneWidget);
    expect(find.byKey(const ValueKey('from-cache')), findsOneWidget);

    // mac.pb answers, with a new conversation; win.pb is still away.
    api.mac.threads.add(_thread('t9', '/Users/alice/zc', '新的对话'));
    api.mac.hold!.complete();
    await tester.pump();
    await tester.pump();
    expect(find.byKey(const ValueKey('thread-row-t9')), findsOneWidget);
    expect(find.byKey(const ValueKey('projects-loading')), findsOneWidget);

    api.win.hold!.complete();
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('projects-loading')), findsNothing);
    expect(find.byKey(const ValueKey('from-cache')), findsNothing);
    expect(find.byKey(const ValueKey('thread-row-t1')), findsOneWidget);
  });

  testWidgets('projects with the latest conversations come first',
      (tester) async {
    final api = _Api();
    api.win.threads.add(AgentThread(
      id: 't_new',
      cwd: r'C:\rwc\projects\stock',
      title: '看看行情',
      status: 'idle',
      createdAt: DateTime(2026, 11, 23),
      updatedAt: DateTime(2026, 11, 23),
    ));
    await _pumpPage(tester, api);
    double y(String name) =>
        tester.getTopLeft(find.byKey(ValueKey('project-$name'))).dy;
    // stock's conversation is newer than zhongcan's; knowledge has none.
    expect(y('stock'), lessThan(y('zhongcan')));
    expect(y('zhongcan'), lessThan(y('knowledge')));
  });

  test('registry entries parse code, notes and memory count', () {
    final ps = parseRegistry({
      'projects': [
        {
          'name': 'zhongcan',
          'title': '中餐知识库',
          'code': [
            {'host': 'mac.pb', 'path': '~/zc'},
          ],
          'notes': {'linuxbox.pb': '经 Mac 中转'},
          'memory': {'MEMORY.md': 'x', 'a.md': 'y'},
        },
      ],
    });
    expect(ps.single.label, '中餐知识库');
    expect(ps.single.code.single.path, '~/zc');
    expect(ps.single.notes['linuxbox.pb'], '经 Mac 中转');
    expect(ps.single.memoryFiles, 2);
  });

  test('a host quota parses, Go zero times read as none', () {
    final h = AgentHost.fromJson({
      'name': 'mac.pb',
      'quota': {
        'status': 'allowed',
        'resets_at': '0001-01-01T00:00:00Z',
        'five_hour': {'utilization': 0.6, 'resets_at': '2026-11-17T08:00:00Z'},
        'seen_at': '2026-11-17T03:00:00Z',
        'left': 0.4,
      },
      'quota_problem': '',
    });
    expect(h.quota!.left, 0.4);
    expect(h.quota!.resetsAt, isNull);
    expect(h.quota!.fiveHour!.utilization, 0.6);
    expect(h.quota!.sevenDay, isNull);
  });

  test('the host with the most quota left takes the project', () {
    const stock = RegistryProject(
      name: 'stock',
      code: [
        ProjectCode(host: 'mac.pb', path: '~/s'),
        ProjectCode(host: 'win.pb', path: r'C:\s'),
      ],
    );
    final mac = _c('mac.pb', _host('mac.pb', used: 0.8), self: true);
    final win = _c('win.pb', _host('win.pb', used: 0.3));
    expect(pickHost(stock, [mac, win])!.host.name, 'win.pb');

    // A known quota beats an unknown one; this computer wins a tie.
    final winUnknown = _c('win.pb', _host('win.pb'));
    expect(pickHost(stock, [winUnknown, mac])!.host.name, 'mac.pb');
    final macUnknown = _c('mac.pb', _host('mac.pb'), self: true);
    expect(pickHost(stock, [winUnknown, macUnknown])!.host.name, 'mac.pb');

    // Only hosts that can run it, and have the code, count.
    final winOff = _c('win.pb', _host('win.pb', used: 0, operate: false));
    expect(pickHost(stock, [mac, winOff])!.host.name, 'mac.pb');
    expect(whyNotHere(stock, winOff), contains('允许手机控制 AI'));
    final linuxbox = _c('linuxbox.pb', _host('linuxbox.pb', used: 0));
    expect(whyNotHere(stock, linuxbox), '这台上没有项目代码');
    expect(whyNotHere(stock, _c('win.pb', null, online: false)), '不在线');
    expect(pickHost(stock, [linuxbox]), isNull);

    // The 项目名册 may name the login, alice@xxx.pb, where ssh needs it.
    const withLogin = RegistryProject(
      name: 'stock',
      code: [ProjectCode(host: 'alice@mac.pb', path: '/r/stock')],
    );
    expect(codeHost('alice@mac.pb'), 'mac.pb');
    expect(whyNotHere(withLogin, mac), isNull);
  });

  test('a project the 主节点 lends can go to any host that syncs', () {
    const zc = RegistryProject(
      name: 'zhongcan',
      code: [ProjectCode(host: 'mac.pb', path: '/r/zc')],
    );
    const primary = HostFolders(
      root: '/r',
      folders: {'zhongcan': '/r/zc', 'pb': '/u/pb'},
    );
    expect(primaryLends(zc, primary), isTrue);
    // The rwc repository stays out until it is moved into the root.
    expect(primaryLends(const RegistryProject(name: 'pb'), primary), isFalse);
    expect(primaryLends(zc, null), isFalse);

    final linuxbox =
        _c('linuxbox.pb', _host('linuxbox.pb', used: 0.1, sync: true));
    final old = _c('old.pb', _host('old.pb', used: 0));
    final mac = HostCandidate(
      host: const ProjectHost(
        nodeId: '',
        name: 'mac.pb',
        role: 'primary',
        online: true,
        self: true,
      ),
      info: _host('mac.pb', used: 0.5),
      folder: '/r/zc',
    );
    expect(whyNotHere(zc, linuxbox), '这台上没有项目代码');
    expect(whyNotHere(zc, linuxbox, lent: true), isNull);
    expect(whyNotHere(zc, old, lent: true), contains('还不会同步项目'));
    expect(
      pickHost(zc, [mac, linuxbox, old], lent: true)!.host.name,
      'linuxbox.pb',
    );
    expect(needsPull(zc, linuxbox, lent: true), isTrue);
    expect(needsPull(zc, mac, lent: true), isFalse);
  });

  testWidgets('a lent project is pulled to the host before it starts there', (
    tester,
  ) async {
    final api = _Api(lend: true);
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
    await tester.pumpAndSettle();
    // Only the Mac had zhongcan's code; now Windows, with more left, takes it.
    expect(find.text('运行在：自动 · win.pb · 5 小时剩 70% · 本周剩 70%'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('agent-input')), '改菜单');
    await tester.tap(find.byKey(const ValueKey('agent-send')));
    await tester.pumpAndSettle();
    expect(api.prepared, [r'win.pb|C:\rwc\projects\zhongcan']);
    expect(api.win.created, [r'C:\rwc\projects\zhongcan|改菜单|auto']);
    // knowledge is not in the Mac's project root: not lent.
    await tester.tap(find.byKey(const ValueKey('project-knowledge')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('no-host')), findsOneWidget);
  });

  test('quota words', () {
    final now = DateTime(2026, 11, 17, 10);
    expect(
      resetText(now.add(const Duration(hours: 3, minutes: 5)), now),
      '3 小时后重置',
    );
    expect(resetText(DateTime(2026, 11, 20, 8, 5), now), '11月20日 8:05 重置');
    expect(quotaLine(null, now), '限额还不知道');
    expect(
      quotaLine(const AgentQuota(status: 'allowed', left: 0.42), now),
      '限额剩 42%',
    );
    // Both windows, the week's too.
    expect(
      quotaLine(
        AgentQuota(
          status: 'allowed',
          left: 0.35,
          fiveHour: AgentQuotaWindow(
              utilization: 0.2, resetsAt: now.add(const Duration(hours: 2))),
          sevenDay: AgentQuotaWindow(
              utilization: 0.65, resetsAt: now.add(const Duration(days: 3))),
        ),
        now,
      ),
      '5 小时剩 80% · 本周剩 35%',
    );
    expect(
      quotaLine(
        AgentQuota(
          status: 'rejected',
          left: 0,
          resetsAt: now.add(const Duration(minutes: 30)),
        ),
        now,
      ),
      startsWith('限额已用完'),
    );
  });

  test('a host whose 5-hour or week quota is used up is spent', () {
    final now = DateTime(2026, 12, 2, 23);
    AgentQuota q(double five, {DateTime? at}) => AgentQuota(
          status: 'allowed',
          left: 1 - five,
          fiveHour: AgentQuotaWindow(
              utilization: five,
              resetsAt: at ?? now.add(const Duration(minutes: 50))),
          sevenDay: AgentQuotaWindow(
              utilization: 0.16, resetsAt: now.add(const Duration(days: 5))),
        );
    expect(quotaSpent(null, now), isFalse);
    expect(quotaSpent(q(0.83), now), isFalse);
    expect(quotaSpent(q(1), now), isTrue);
    // Its window has reset since it was read.
    expect(quotaSpent(q(1, at: now.subtract(const Duration(minutes: 1))), now),
        isFalse);
    expect(quotaLine(q(1), now), '限额已用完，51 分钟后重置');
  });

  test('the host menu greys out hosts with no quota left', () {
    final now = DateTime.now();
    ProjectHostState host(String name, double five) => ProjectHostState(
        ProjectHost(nodeId: name, name: '$name.pb', online: true))
      ..info = AgentHost(
        name: name,
        providers: const [
          AgentProviderInfo(id: 'claude', name: 'Claude Code', available: true)
        ],
        quota: AgentQuota(
          status: 'allowed',
          left: 1 - five,
          fiveHour: AgentQuotaWindow(
              utilization: five, resetsAt: now.add(const Duration(hours: 1))),
        ),
      );
    final got = moveChoices([host('linuxbox', 1), host('mini', 0.3)], now);
    expect(got.map((o) => o.label), ['linuxbox', 'mini']);
    expect(got[0].enabled, isFalse);
    expect(got[0].hint, startsWith('限额已用完'));
    expect(got[1].enabled, isTrue);
    expect(got[1].hint, '5 小时剩 70%');
  });

  testWidgets('a project starts on the host with the most quota left', (
    tester,
  ) async {
    final api = _Api();
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
    await tester.pumpAndSettle();

    // The first project's conversations sit under it, Claude Code style.
    expect(find.text('改详情页'), findsOneWidget);
    expect(find.text('运行在：自动 · mac.pb · 5 小时剩 20% · 本周剩 70%'), findsOneWidget);

    // stock is on both hosts: Windows has more left.
    await tester.tap(find.byKey(const ValueKey('project-stock')));
    await tester.pumpAndSettle();
    expect(find.text('运行在：自动 · win.pb · 5 小时剩 70% · 本周剩 70%'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('agent-input')), '看看行情');
    await tester.tap(find.byKey(const ValueKey('agent-send')));
    await tester.pumpAndSettle();
    expect(api.win.created, [r'C:\rwc\projects\stock|看看行情|auto']);
    expect(api.mac.created, isEmpty);
    // A refused start says why.
    expect(find.textContaining('还没允许手机控制 AI'), findsOneWidget);
  });

  testWidgets('运行在 picks the host by hand, and says why one cannot', (
    tester,
  ) async {
    final api = _Api();
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('project-stock')));
    await tester.pumpAndSettle();
    expect(find.text('运行在：自动 · win.pb · 5 小时剩 70% · 本周剩 70%'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('run-on')));
    await tester.pumpAndSettle();
    // A host that is offline, or has no Claude Code, is not offered.
    expect(find.byKey(const ValueKey('run-on-linuxbox.pb')), findsNothing);
    expect(find.text('不在线'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('run-on-mac.pb')));
    await tester.pumpAndSettle();
    expect(find.text('运行在：mac.pb · 5 小时剩 20% · 本周剩 70%'), findsOneWidget);

    await tester.enterText(find.byKey(const ValueKey('agent-input')), '看看行情');
    await tester.tap(find.byKey(const ValueKey('agent-send')));
    await tester.pumpAndSettle();
    // The Mac, though Windows has more left.
    expect(api.mac.created, ['/Users/alice/stock|看看行情|auto']);
    expect(api.win.created, isEmpty);
  });

  testWidgets('a conversation that moves on is followed to its new host',
      (tester) async {
    final api = _Api();
    final t1 = api.mac.threads.single;
    final there = _thread('t_there', r'C:\rwc\projects\stock', '改详情页');
    AgentEvent note(int seq, Map<String, dynamic> data) => AgentEvent(
        seq: seq, kind: 'notice', data: data, at: DateTime(2026, 11, 17));
    api.mac.views.addAll([
      AgentView(thread: t1, events: [
        note(1, {'text': '开始'})
      ]),
      AgentView(thread: t1, events: [
        note(2, {
          'text': '已转到 win.pb 接着做，在那里继续这个对话',
          'moved_to': {'host': 'win.pb', 'thread': 't_there'},
        })
      ]),
    ]);
    api.win.threads.add(there);
    api.win.views.add(AgentView(thread: there, events: [
      note(1, {'text': '这个对话从 mac.pb 转过来'})
    ]));
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('thread-row-t1')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('thread-win.pb-t_there')), findsOneWidget);
    expect(find.textContaining('从 mac.pb 转过来'), findsOneWidget);
  });

  testWidgets('a project no host can take says why', (tester) async {
    await _pumpPage(tester, _Api());
    await tester.tap(find.byKey(const ValueKey('project-knowledge')));
    await tester.pumpAndSettle();
    final why =
        tester.widget<Text>(find.byKey(const ValueKey('no-host'))).data!;
    expect(why, contains('mac.pb 这台上没有项目代码'));
    expect(why, contains('linuxbox.pb 不在线'));
    expect(why, contains('「设备」'));
  });

  test('a login parses its account, expiry and pending link', () {
    final l = ClaudeLogin.fromJson({
      'has_token': true,
      'label': 'a@b.com',
      'expires_at': '2027-11-16T14:10:00Z',
      'pending': {'id': 't_1', 'url': 'https://x/oauth/authorize?a=1'},
    });
    expect(l.hasToken, isTrue);
    expect(l.expiresAt!.toUtc(), DateTime.utc(2027, 11, 16, 14, 10));
    expect(l.pending!.url, 'https://x/oauth/authorize?a=1');
    expect(describeLogin(const ClaudeLogin()), contains('自己的登录'));
  });

  testWidgets('设备 lists every host; the panel shows the one picked', (
    tester,
  ) async {
    final api = _Api();
    await _pumpNodes(tester, api);
    Finder inPanel(Finder f) => find.descendant(
        of: find.byKey(const ValueKey('device-panel')), matching: f);

    // This computer is picked first.
    expect(find.byKey(const ValueKey('device-mac.pb')), findsOneWidget);
    expect(find.byKey(const ValueKey('device-win.pb')), findsOneWidget);
    expect(find.byKey(const ValueKey('device-linuxbox.pb')), findsOneWidget);
    // Names read without .pb.
    expect(find.text('win'), findsOneWidget);
    expect(find.text('win.pb'), findsNothing);
    expect(
      inPanel(find.text('用 rwc 登录的账号：旧号 · 2027年11月16日到期')),
      findsOneWidget,
    );
    expect(inPanel(find.textContaining('已用 80%')), findsOneWidget);
    expect(inPanel(find.text('限额 5 分钟前更新')), findsOneWidget);
    expect(inPanel(find.text('这就是这台电脑')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('quota-refresh-mac.pb')));
    await tester.pumpAndSettle();
    expect(api.probed, ['mac.pb']);
    expect(inPanel(find.textContaining('已用 10%')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('device-win.pb')));
    await tester.pumpAndSettle();
    expect(inPanel(find.text('用这台电脑上 Claude Code 自己的登录')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('device-linuxbox.pb')));
    await tester.pumpAndSettle();
    expect(inPanel(find.text('不在线')), findsWidgets);
  });

  testWidgets('each host logs in its own Claude account', (tester) async {
    final api = _Api();
    await _pumpNodes(tester, api);
    // Another host's account is logged in on that host, not from here.
    await tester.tap(find.byKey(const ValueKey('device-win.pb')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('claude-login-win.pb')), findsNothing);
    expect(find.textContaining('在那台电脑上的 rwc 里点「登录」'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('device-mac.pb')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('claude-login-mac.pb')));
    await tester.pumpAndSettle();
    expect(
      find.text('https://claude.com/cai/oauth/authorize?code=true'),
      findsOneWidget,
    );

    // A code Claude Code refuses needs a new link.
    await tester.enterText(
      find.byKey(const ValueKey('claude-login-code')),
      'bad',
    );
    await tester.tap(find.text('完成登录'));
    await tester.pumpAndSettle();
    expect(find.textContaining('没给出登录令牌'), findsOneWidget);
    await tester.tap(find.text('重新开始'));
    await tester.pumpAndSettle();

    await tester.enterText(
      find.byKey(const ValueKey('claude-login-code')),
      'good#code',
    );
    await tester.enterText(
      find.byKey(const ValueKey('claude-login-label')),
      '新号',
    );
    await tester.tap(find.text('完成登录'));
    await tester.pumpAndSettle();
    expect(api.finished.last, 'mac.pb|l1|good#code|新号');
    expect(find.text('用 rwc 登录的账号：新号 · 2027年11月16日到期'), findsOneWidget);
    // A new account has its own quota.
    expect(api.probed, ['mac.pb']);
  });

  testWidgets('a login that finishes by itself closes the dialog', (
    tester,
  ) async {
    final api = _Api();
    await _pumpNodes(tester, api);
    await tester.tap(find.byKey(const ValueKey('claude-login-mac.pb')));
    await tester.pumpAndSettle();
    expect(find.text('完成登录'), findsOneWidget);

    // Signed in on the page the browser opened there: no code comes back.
    api.logins['mac.pb'] = ClaudeLogin(
      hasToken: true,
      createdAt: DateTime.now(),
      expiresAt: DateTime(2027, 11, 16),
    );
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
    expect(find.text('完成登录'), findsNothing);
    expect(find.text('用 rwc 登录的账号 · 2027年11月16日到期'), findsOneWidget);
  });

  testWidgets('设备: another host’s screen, terminal and 主节点', (tester) async {
    final mesh = _Mesh();
    final viewed = <String>[];
    final terminals = <String>[];
    await tester.binding.setSurfaceSize(const Size(1200, 900));
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: HostsPage(
          projects: _Api(),
          mesh: mesh,
          openViewer: (s) async {
            viewed.add(s.address);
            return true;
          },
          openTerminal: (_, h) => terminals.add(h.name),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(
        find.descendant(
            of: find.byKey(const ValueKey('device-win.pb')),
            matching: find.text('中转')),
        findsOneWidget);
    // Not this computer's own screen, nor one that is off.
    expect(find.byKey(const ValueKey('device-desktop-mac.pb')), findsNothing);
    expect(
        find.byKey(const ValueKey('device-desktop-linuxbox.pb')), findsNothing);

    // The quick button on the row.
    await tester.tap(find.byKey(const ValueKey('device-desktop-win.pb')));
    await tester.pumpAndSettle();
    expect(mesh.opened, ['win.pb']);
    expect(viewed, ['127.0.0.1:21200']);
    expect(find.text('正在打开 win.pb 的屏幕'), findsOneWidget);

    // Picked, its panel opens it too, and a terminal on it.
    await tester.tap(find.byKey(const ValueKey('device-win.pb')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('device-control')));
    await tester.pumpAndSettle();
    expect(mesh.opened, ['win.pb', 'win.pb']);
    await tester.tap(find.byKey(const ValueKey('device-tile-terminal')));
    await tester.pumpAndSettle();
    expect(terminals, ['win.pb']);
    await tester.tap(find.byKey(const ValueKey('device-terminal-win.pb')));
    expect(terminals, ['win.pb', 'win.pb']);

    await tester.tap(find.byKey(const ValueKey('device-tile-primary')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '设为主节点'));
    await tester.pumpAndSettle();
    expect(mesh.primary, ['w1']);
  });

  testWidgets('新对话 starts in a new project made on the 主节点', (tester) async {
    // The 主节点 lends what is in its project root, as a new project is.
    final api = _Api(lend: true);
    await tester.pumpWidget(
      MaterialApp(home: Scaffold(body: ProjectsPage(api: api))),
    );
    await tester.pumpAndSettle();
    // The page opens on 新对话, not inside the first project.
    expect(
        tester.widget<Text>(find.byKey(const ValueKey('composer-title'))).data,
        '新对话');
    expect(find.textContaining('会在主节点 mac.pb 的备份目录里新建项目文件夹'), findsOneWidget);

    await tester.enterText(
        find.byKey(const ValueKey('agent-input')), '做个记账小程序');
    await tester.tap(find.byKey(const ValueKey('agent-send')));
    await tester.pumpAndSettle();
    expect(api.made, ['做个记账小程序']);
    expect(api.pulled, ['win.pb']);
    expect(api.prepared, [r'win.pb|C:\rwc\projects\chat-1']);
    // win.pb has the most quota left, and now has the new folder.
    expect(api.win.created, [r'C:\rwc\projects\chat-1|做个记账小程序|auto']);
    expect(find.byKey(const ValueKey('project-chat-1')), findsOneWidget);
    // win.pb has not allowed phone control: the project stays, picked, and
    // sending again starts there instead of making another one.
    expect(find.textContaining('还没允许手机控制 AI'), findsOneWidget);
    expect(
        tester.widget<Text>(find.byKey(const ValueKey('composer-title'))).data,
        '做个记账小程序');
    await tester.enterText(find.byKey(const ValueKey('agent-input')), '再试');
    await tester.tap(find.byKey(const ValueKey('agent-send')));
    await tester.pumpAndSettle();
    expect(api.made, ['做个记账小程序']);
    expect(api.win.created.last, r'C:\rwc\projects\chat-1|再试|auto');

    // 新对话 again is a fresh page, not the project just made.
    await tester.tap(find.byKey(const ValueKey('new-thread')));
    await tester.pumpAndSettle();
    expect(
        tester.widget<Text>(find.byKey(const ValueKey('composer-title'))).data,
        '新对话');
  });

  group('a new project is named by Claude, as Claude Code names its own', () {
    const primary =
        ProjectHost(nodeId: '', name: 'mac.pb', role: 'primary', self: true);
    const win = ProjectHost(nodeId: 'w1', name: 'win.pb');
    const p = RegistryProject(name: 'chat-1', title: 'rwc左边的第一栏标题太宽了，要改成可…');

    test('by the host the conversation runs on, put on the 主节点', () async {
      final api = _Api();
      final r = await retitleNewProject(
          api, primary, win, p, 'rwc左边的第一栏标题太宽了，要改成可伸缩的');
      expect(r?.title, '记账小程序');
      expect(api.summarized, ['win.pb|rwc左边的第一栏标题太宽了，要改成可伸缩的']);
      expect(api.retitled, ['mac.pb|chat-1|记账小程序']);
    });

    test('keeps the first words when Claude does not answer', () async {
      final api = _Api()..summaries.clear();
      expect(await retitleNewProject(api, primary, win, p, 'x'), isNull);
      expect(api.retitled, isEmpty);
    });

    test('leaves the 项目名册 alone when the title is the same', () async {
      final api = _Api()..summaries['win.pb'] = p.title;
      expect(await retitleNewProject(api, primary, win, p, 'x'), isNull);
      expect(api.retitled, isEmpty);
    });
  });

  testWidgets('新对话 waits for the 主节点', (tester) async {
    final api = _Api(selfPrimary: false, primaryOnline: false);
    await tester.pumpWidget(
      MaterialApp(home: Scaffold(body: ProjectsPage(api: api))),
    );
    await tester.pumpAndSettle();
    expect(api.made, isEmpty);
  });

  testWidgets('a secondary reads the 项目名册 from the 主节点', (tester) async {
    final api = _Api(selfPrimary: false);
    await tester.pumpWidget(
      MaterialApp(home: Scaffold(body: ProjectsPage(api: api))),
    );
    await tester.pumpAndSettle();
    expect(api.registryFrom, ['win.pb']);
    expect(find.textContaining('项目名册在主节点上'), findsNothing);
    expect(find.textContaining('中餐知识库'), findsWidgets);
  });

  testWidgets('a secondary says when the 主节点 is offline', (tester) async {
    final api = _Api(selfPrimary: false, primaryOnline: false);
    await tester.pumpWidget(
      MaterialApp(home: Scaffold(body: ProjectsPage(api: api))),
    );
    await tester.pumpAndSettle();
    expect(api.registryFrom, isEmpty);
    expect(find.textContaining('主节点 win.pb 不在线'), findsOneWidget);
  });

  group('the desktop list: running, rename, archive', () {
    // The running dot pulses; with animations off it holds still, so the
    // page settles.
    Future<void> pump(WidgetTester tester, _Api api) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      await tester.pumpWidget(MaterialApp(
        home: MediaQuery(
          data: const MediaQueryData(
              size: Size(1200, 900), disableAnimations: true),
          child: Scaffold(body: ProjectsPage(api: api)),
        ),
      ));
      await tester.pumpAndSettle();
    }

    AgentThread running(String id, String cwd, String title) => AgentThread(
          id: id,
          cwd: cwd,
          title: title,
          status: 'running',
          createdAt: DateTime(2026, 11, 16),
          updatedAt: DateTime(2026, 11, 16),
        );

    Future<void> rightClick(WidgetTester tester, Key key) async {
      await tester.tap(find.byKey(key), buttons: kSecondaryButton);
      await tester.pumpAndSettle();
    }

    testWidgets('进行中 lists what runs in any project, with a pulsing dot',
        (tester) async {
      final api = _Api();
      api.mac.threads.add(running('t2', '/Users/alice/stock', '跑回测'));
      await pump(tester, api);
      // No project is open, and still the running one shows, under 进行中.
      expect(find.byKey(const ValueKey('running-section')), findsOneWidget);
      expect(find.byKey(const ValueKey('thread-row-t2')), findsOneWidget);
      expect(find.byKey(const ValueKey('running-dot')), findsOneWidget);
      expect(find.byKey(const ValueKey('project-running-dot')), findsOneWidget);

      // It opens from there, and the new conversation's composer is one
      // click away while it keeps running.
      await tester.tap(find.byKey(const ValueKey('thread-row-t2')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('thread-mac.pb-t2')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('new-thread')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('composer-title')), findsOneWidget);
      expect(find.byKey(const ValueKey('thread-row-t2')), findsOneWidget);
    });

    testWidgets("an offline host's conversation stays, from the 主节点's copy",
        (tester) async {
      final api = _Api();
      // linuxbox.pb is offline; the 主节点 keeps its conversation.
      api.keptList.add((
        host: 'linuxbox.pb',
        project: 'zhongcan',
        thread: AgentThread(
          id: 't_away',
          cwd: '/home/linuxbox/zc',
          title: '在 Linux 上改的',
          status: 'running',
          createdAt: DateTime(2026, 11, 20),
          updatedAt: DateTime(2026, 11, 20),
        ),
      ));
      await pump(tester, api);
      await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
      await tester.pumpAndSettle();
      final row = find.byKey(const ValueKey('thread-row-t_away'));
      expect(row, findsOneWidget);
      expect(
          find.descendant(of: row, matching: find.text('离线')), findsOneWidget);
      // Away, nothing runs there: it is not in 进行中.
      expect(find.byKey(const ValueKey('running-section')), findsNothing);

      await tester.tap(row);
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('thread-linuxbox.pb-t_away')),
          findsOneWidget);
    });

    testWidgets('a conversation row: no host name, a ⋯ menu, and delete',
        (tester) async {
      final api = _Api();
      await pump(tester, api);
      await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
      await tester.pumpAndSettle();
      final row = find.byKey(const ValueKey('thread-row-t1'));
      expect(
          find.descendant(of: row, matching: find.text('mac')), findsNothing);

      await tester.tap(row);
      await tester.pumpAndSettle();
      // The open conversation's row shows its ⋯, as in Claude's list.
      await tester.tap(find.descendant(
          of: row, matching: find.byKey(const ValueKey('row-menu'))));
      await tester.pumpAndSettle();
      expect(find.text('重命名'), findsOneWidget);
      expect(find.text('归档'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('menu-delete')));
      await tester.pumpAndSettle();
      expect(find.textContaining('不能恢复'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('confirm-action')));
      await tester.pumpAndSettle();
      expect(api.mac.calls, ['delete t1']);
      expect(row, findsNothing);
      expect(find.byKey(const ValueKey('composer-title')), findsOneWidget);
    });

    testWidgets('a project is renamed and archived from its menu',
        (tester) async {
      final api = _Api();
      await pump(tester, api);
      await rightClick(tester, const ValueKey('project-stock'));
      await tester.tap(find.byKey(const ValueKey('menu-rename')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('rename-input')), '股票分析');
      await tester.tap(find.byKey(const ValueKey('rename-save')));
      await tester.pumpAndSettle();
      expect(api.retitled, ['mac.pb|stock|股票分析']);
      expect(find.text('股票分析'), findsOneWidget);

      await rightClick(tester, const ValueKey('project-zhongcan'));
      await tester.tap(find.byKey(const ValueKey('menu-archive')));
      await tester.pumpAndSettle();
      expect(api.archived, ['mac.pb|zhongcan|true']);
      expect(find.byKey(const ValueKey('project-zhongcan')), findsNothing);

      // 已归档 keeps it; its menu brings it back.
      await tester.tap(find.byKey(const ValueKey('archived-toggle')));
      await tester.pumpAndSettle();
      await rightClick(tester, const ValueKey('archived-project-zhongcan'));
      await tester.tap(find.byKey(const ValueKey('menu-unarchive')));
      await tester.pumpAndSettle();
      expect(api.archived.last, 'mac.pb|zhongcan|false');
      expect(find.byKey(const ValueKey('project-zhongcan')), findsOneWidget);
    });

    testWidgets("新对话 in a project's menu opens its composer", (tester) async {
      final api = _Api();
      await pump(tester, api);
      await tester.tap(find.byKey(const ValueKey('project-zhongcan')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('thread-row-t1')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('thread-mac.pb-t1')), findsOneWidget);

      await rightClick(tester, const ValueKey('project-stock'));
      await tester.tap(find.byKey(const ValueKey('menu-new')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('thread-mac.pb-t1')), findsNothing);
      expect(
          tester
              .widget<Text>(find.byKey(const ValueKey('composer-title')))
              .data,
          'stock');
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getString('projects.last_open'), 'stock\n\n');
    });

    testWidgets('archiving a running conversation asks, then files it away',
        (tester) async {
      final api = _Api();
      api.mac.threads.add(running('t2', '/Users/alice/zc', '改首页'));
      await pump(tester, api);
      await rightClick(tester, const ValueKey('thread-row-t2'));
      await tester.tap(find.byKey(const ValueKey('menu-archive')));
      await tester.pumpAndSettle();
      expect(find.text('这个对话还在运行，归档会先停掉它。'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('confirm-action')));
      await tester.pumpAndSettle();
      expect(api.mac.calls, ['archive t2 true']);
      expect(find.byKey(const ValueKey('running-section')), findsNothing);
      expect(find.text('已归档（1）'), findsOneWidget);

      // Renamed from the menu too.
      await tester.tap(find.byKey(const ValueKey('archived-toggle')));
      await tester.pumpAndSettle();
      await rightClick(tester, const ValueKey('thread-row-t2'));
      await tester.tap(find.byKey(const ValueKey('menu-rename')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('rename-input')), '首页改版');
      await tester.tap(find.byKey(const ValueKey('rename-save')));
      await tester.pumpAndSettle();
      expect(api.mac.calls.last, 'rename t2 首页改版');
    });
  });

  group('项目 on the phone', () {
    Future<void> pumpPhone(WidgetTester tester, _Api api) async {
      await tester.binding.setSurfaceSize(const Size(390, 844));
      await tester.pumpWidget(
          MaterialApp(home: PhoneProjectsScreen(api: api, longPoll: false)));
      await tester.pumpAndSettle();
    }

    testWidgets('a project with a running conversation comes first, pulsing',
        (tester) async {
      final api = _Api();
      api.mac.threads.add(AgentThread(
        id: 't9',
        cwd: '/Users/alice/stock',
        title: '跑回测',
        status: 'running',
        createdAt: DateTime(2026, 11, 1),
        updatedAt: DateTime(2026, 11, 1),
      ));
      await tester.binding.setSurfaceSize(const Size(390, 844));
      await tester.pumpWidget(MaterialApp(
        home: MediaQuery(
          data: const MediaQueryData(
              size: Size(390, 844), disableAnimations: true),
          child: PhoneProjectsScreen(api: api, longPoll: false),
        ),
      ));
      await tester.pumpAndSettle();
      // stock's conversation is older than zhongcan's, and still it leads:
      // it is running.
      final stock =
          tester.getTopLeft(find.byKey(const ValueKey('phone-project-stock')));
      final zhongcan = tester
          .getTopLeft(find.byKey(const ValueKey('phone-project-zhongcan')));
      expect(stock.dy, lessThan(zhongcan.dy));
      expect(
          find.descendant(
              of: find.byKey(const ValueKey('phone-project-stock')),
              matching: find.byKey(const ValueKey('project-running-dot'))),
          findsOneWidget);
      expect(find.textContaining('1 个在做'), findsOneWidget);
    });

    testWidgets('lists the projects with their conversations', (tester) async {
      await pumpPhone(tester, _Api());
      expect(
          find.byKey(const ValueKey('phone-project-zhongcan')), findsOneWidget);
      expect(find.textContaining('1 个对话'), findsOneWidget);
      expect(find.text('还没有对话'), findsNWidgets(2));

      await tester.tap(find.byKey(const ValueKey('phone-project-zhongcan')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('phone-thread-t1')), findsOneWidget);
      expect(
          find.text('运行在：自动 · mac.pb · 5 小时剩 20% · 本周剩 70%'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('phone-thread-t1')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('thread-mac.pb-t1')), findsOneWidget);
    });

    testWidgets('starts on the host with the most quota left', (tester) async {
      final api = _Api();
      await pumpPhone(tester, api);
      await tester.tap(find.byKey(const ValueKey('phone-project-stock')));
      await tester.pumpAndSettle();
      expect(
          find.text('运行在：自动 · win.pb · 5 小时剩 70% · 本周剩 70%'), findsOneWidget);
      await tester.enterText(find.byKey(const ValueKey('agent-input')), '看看行情');
      await tester.tap(find.byKey(const ValueKey('agent-send')));
      await tester.pumpAndSettle();
      expect(api.win.created, [r'C:\rwc\projects\stock|看看行情|auto']);
      expect(find.textContaining('还没允许手机控制 AI'), findsOneWidget);
    });

    testWidgets('运行在 on the phone picks the host by hand', (tester) async {
      final api = _Api();
      await pumpPhone(tester, api);
      await tester.tap(find.byKey(const ValueKey('phone-project-stock')));
      await tester.pumpAndSettle();
      expect(
          find.text('运行在：自动 · win.pb · 5 小时剩 70% · 本周剩 70%'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('phone-run-on')));
      await tester.pumpAndSettle();
      expect(
          find.byKey(const ValueKey('phone-run-on-linuxbox.pb')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('phone-run-on-mac.pb')));
      await tester.pumpAndSettle();
      expect(find.text('运行在：mac.pb · 5 小时剩 20% · 本周剩 70%'), findsOneWidget);

      await tester.enterText(find.byKey(const ValueKey('agent-input')), '看看行情');
      await tester.tap(find.byKey(const ValueKey('agent-send')));
      await tester.pumpAndSettle();
      expect(api.mac.created, ['/Users/alice/stock|看看行情|auto']);
      expect(api.win.created, isEmpty);
    });

    testWidgets('a project no host can take says why', (tester) async {
      await pumpPhone(tester, _Api());
      await tester.tap(find.byKey(const ValueKey('phone-project-knowledge')));
      await tester.pumpAndSettle();
      final why = tester
          .widget<Text>(find.byKey(const ValueKey('phone-project-note')))
          .data!;
      expect(why, contains('linuxbox.pb 不在线'));
      expect(why, contains('「设备」'));
    });

    testWidgets('a secondary reads the 项目名册 from the 主节点', (tester) async {
      final api = _Api(selfPrimary: false);
      await pumpPhone(tester, api);
      expect(api.registryFrom, ['win.pb']);
      expect(
          find.byKey(const ValueKey('phone-project-zhongcan')), findsOneWidget);
    });

    testWidgets('the 工作 tab lists projects, most recent first', (tester) async {
      await tester.binding.setSurfaceSize(const Size(390, 844));
      await tester.pumpWidget(MaterialApp(
          home: Scaffold(
              body: ListView(children: [
        PhoneProjectsSection(api: _Api(), longPoll: false, shown: 2),
      ]))));
      await tester.pumpAndSettle();
      final zc = find.byKey(const ValueKey('home-project-zhongcan'));
      final stock = find.byKey(const ValueKey('home-project-stock'));
      expect(tester.getTopLeft(zc).dy, lessThan(tester.getTopLeft(stock).dy));
      expect(
          find.byKey(const ValueKey('home-project-knowledge')), findsNothing);
      expect(find.textContaining('1 个对话'), findsOneWidget);
      expect(find.text('全部 3'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('home-project-zhongcan')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('phone-thread-t1')), findsOneWidget);
      await tester.pageBack();
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('home-projects-all')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('phone-project-stock')), findsOneWidget);
    });
  });
}

class _Mesh implements MeshNodeApi {
  final opened = <String>[];
  final primary = <String>[];

  @override
  Future<MeshStatus> status() async => MeshStatus.fromJson({
        'state': 'running',
        'name': 'mac.pb',
        'ip4': '10.77.0.1',
        'peers': [
          {
            'node_id': 'w1',
            'name': 'win.pb',
            'ip4': '10.77.0.2',
            'online': true,
            'desktop': 'rustdesk',
            'ssh': true,
            'path': 'relay',
            'os': 'windows',
          },
          {
            'node_id': 'n1',
            'name': 'linuxbox.pb',
            'online': false,
            'os': 'linux'
          },
        ],
      });

  @override
  Future<MeshDesktopSession> openDesktop(String host) async {
    opened.add(host);
    return MeshDesktopSession.fromJson({
      'host': host,
      'kind': 'rustdesk',
      'address': '127.0.0.1:21200',
      'password': 'pw',
      'viewer': '/Applications/RustDesk.app',
    });
  }

  @override
  Future<void> setPrimary({String nodeId = ''}) async => primary.add(nodeId);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
