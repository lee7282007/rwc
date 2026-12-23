import 'dart:convert';

import 'package:shared_preferences/shared_preferences.dart';

import '../agents/agent_client.dart';
import '../agents/agent_files.dart';
import '../agents/agent_models.dart';
import '../agents/agent_rich.dart' show AgentPickOption;
import 'node_choice.dart';
import 'project_models.dart';
import 'projects_client.dart';

/// What the 项目 pages, the desktop's and the phone's, know about one host.
class ProjectHostState {
  final ProjectHost host;
  HostFolders? folders;
  AgentHost? info;
  String? error;
  List<AgentThread> threads = const [];
  ProjectHostState(this.host);

  HostCandidate candidate(RegistryProject p) =>
      HostCandidate(host: host, info: info, folder: folders?.folders[p.name]);

  /// Reads the host's project folders, Claude Code and conversations.
  /// What it showed before (from this computer's copy) stays when the host
  /// cannot be read, marked as not live.
  Future<void> load(ProjectsApi api) async {
    if (!host.online) {
      error = '不在线';
      threads = _notLive(threads);
      return;
    }
    try {
      folders = await api.folders(host);
      final snap = await api.agents(host).snapshot();
      info = snap.host;
      threads = snap.threads;
      error = null;
    } on AgentsException catch (e) {
      error = e.message;
      threads = _notLive(threads);
    } catch (e) {
      error = '$e';
      threads = _notLive(threads);
    }
  }

  /// Starts from what [seed] showed for this host: its folders and its
  /// conversations, until the host itself answers.
  void seedFrom(ProjectsLoad? seed) {
    if (seed == null) return;
    for (final h in seed.hosts) {
      if (h.host.name != host.name) continue;
      folders = h.folders;
      threads = h.threads;
    }
  }

  /// [ts] as read from a copy, with nothing running: their host did not
  /// answer this time.
  List<AgentThread> _notLive(List<AgentThread> ts) {
    String project(AgentThread t) {
      for (final e in (folders?.folders ?? const <String, String>{}).entries) {
        if (e.value == t.cwd) return e.key;
      }
      return t.project;
    }

    return [for (final t in ts) t.offline ? t : t.kept(project(t))];
  }
}

/// A conversation of a project, and the host it runs on.
typedef ProjectThread = ({ProjectHostState host, AgentThread thread});

/// The 项目名册 and every host's state; [error] when there is nothing to
/// show.
typedef ProjectsLoad = ({
  List<RegistryProject> projects,
  List<ProjectHostState> hosts,
  String? error,
});

/// The 项目名册 lives on the 主节点; a 子节点 reads it there through 主机互联.
///
/// Each host starts from what [seed] (what the page shows now, or this
/// computer's copy from last time) had for it, so nothing blinks away while
/// it is asked again. [progress] hears of the 项目名册 as soon as it is read
/// and again as each host answers: a slow or sleeping host holds up only its
/// own conversations, not the page.
Future<ProjectsLoad> loadProjects(
  ProjectsApi api, {
  ProjectsLoad? seed,
  void Function(ProjectsLoad got)? progress,
}) async {
  final hosts = [
    for (final h in await api.hosts()) ProjectHostState(h)..seedFrom(seed)
  ];
  final primary = hosts.where((h) => h.host.isPrimary).firstOrNull;
  List<RegistryProject>? read;
  final loading = Future.wait([
    for (final h in hosts)
      h.load(api).then((_) {
        if (read case final projects?) {
          progress?.call((projects: projects, hosts: hosts, error: null));
        }
      }),
  ]);
  if (primary == null || !primary.host.online) {
    await loading;
    return (
      projects: const <RegistryProject>[],
      hosts: hosts,
      error: primary == null
          ? '主机互联里还没有主节点：项目名册在主节点上，请先在「设备」里设一台主节点'
          : '主节点 ${primary.host.name} 不在线：项目名册在主节点上，等它上线后再试',
    );
  }
  final projects = await api.registry(primary.host);
  read = projects;
  progress?.call((projects: projects, hosts: hosts, error: null));
  await loading;
  await keepOfflineThreads(api, primary.host, hosts);
  return (projects: projects, hosts: hosts, error: null);
}

/// Where this computer keeps the 项目 list between runs.
const projectsCacheKey = 'projects.cache.v1';

/// The 项目 list as this computer last saw it: the 项目名册, every host's
/// folders and conversations. The page shows it the moment it opens, while
/// the hosts are asked again; null when there is none.
Future<ProjectsLoad?> readProjectsCache() async {
  try {
    final prefs = await SharedPreferences.getInstance();
    final raw = prefs.getString(projectsCacheKey);
    if (raw == null || raw.isEmpty) return null;
    final j = (jsonDecode(raw) as Map).cast<String, dynamic>();
    final projects = [
      for (final p in (j['projects'] as List<dynamic>? ?? const []))
        if (p is Map) RegistryProject.fromJson(p.cast())
    ];
    final hosts = <ProjectHostState>[];
    for (final h in (j['hosts'] as List<dynamic>? ?? const [])) {
      if (h is! Map) continue;
      final m = h.cast<String, dynamic>();
      final s = ProjectHostState(ProjectHost.fromJson(m));
      if (m['folders'] is Map) {
        s.folders = HostFolders.fromJson((m['folders'] as Map).cast());
      }
      s.threads = [
        for (final t in (m['threads'] as List<dynamic>? ?? const []))
          if (t is Map) _cachedThread(t.cast()),
      ];
      hosts.add(s);
    }
    if (projects.isEmpty) return null;
    return (projects: projects, hosts: hosts, error: null);
  } catch (_) {
    return null; // none kept, or from an older rwc
  }
}

AgentThread _cachedThread(Map<String, dynamic> j) {
  final t = AgentThread.fromJson(j);
  return j['offline'] == true ? t.kept(j['project']?.toString() ?? '') : t;
}

/// Keeps [projects] and [hosts] on this computer for the next time the
/// 项目 page opens.
Future<void> saveProjectsCache(
    List<RegistryProject> projects, List<ProjectHostState> hosts) async {
  if (projects.isEmpty) return;
  try {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(
      projectsCacheKey,
      jsonEncode({
        'projects': [for (final p in projects) p.toJson()],
        'hosts': [
          for (final h in hosts)
            {
              ...h.host.toJson(),
              if (h.folders case final f?) 'folders': f.toJson(),
              'threads': [for (final t in h.threads) t.toJson()],
            },
        ],
      }),
    );
  } catch (_) {
    // Only a head start for the next opening.
  }
}

/// Where conversation [o] is read and driven from: its host, or, while
/// that host is offline, the 主节点's copy of it.
AgentsStore threadStore(
    ProjectsApi api, List<ProjectHostState> hosts, ProjectThread o) {
  if (o.thread.offline) {
    for (final h in hosts) {
      if (h.host.isPrimary) return api.kept(h.host, o.host.host.name);
    }
  }
  return api.agents(o.host.host);
}

/// A host that cannot be reached shows its conversations as the 主节点
/// keeps them (offline), so none vanish while it is away.
Future<void> keepOfflineThreads(
    ProjectsApi api, ProjectHost primary, List<ProjectHostState> hosts) async {
  final away = [
    for (final h in hosts)
      if (!h.host.online || h.error != null) h
  ];
  if (away.isEmpty) return;
  List<KeptThread> kept;
  try {
    kept = await api.keptThreads(primary);
  } catch (_) {
    return; // an older 主节点 keeps none
  }
  for (final h in away) {
    h.threads = [
      for (final k in kept)
        if (k.host == h.host.name) k.thread.kept(k.project),
    ];
  }
}

/// [p]'s conversations on every host, most recent first; the archived
/// ones only with [archived].
List<ProjectThread> projectThreads(
  RegistryProject p,
  List<ProjectHostState> hosts, {
  bool archived = false,
}) {
  final all = [
    for (final h in hosts)
      for (final t in h.threads)
        if ((t.offline
                ? t.project == p.name
                : h.folders?.folders[p.name] == t.cwd) &&
            (archived || !t.archived))
          (host: h, thread: t),
  ];
  all.sort((a, b) => b.thread.updatedAt.compareTo(a.thread.updatedAt));
  return all;
}

/// [projects] in the order the phone lists them: what waits on the owner,
/// then what is running, then the most recently worked in; the rest keep
/// the 项目名册's order.
List<RegistryProject> projectsByActivity(
  List<RegistryProject> projects,
  List<ProjectHostState> hosts,
) {
  int rank(List<ProjectThread> ts) => ts.any((o) => o.thread.waiting)
      ? 0
      : ts.any((o) => o.thread.busy)
          ? 1
          : 2;
  final rows = [
    for (final (i, p) in projects.indexed)
      (i: i, p: p, ts: projectThreads(p, hosts)),
  ]..sort((a, b) {
      final r = rank(a.ts).compareTo(rank(b.ts));
      if (r != 0) return r;
      final ta = a.ts.firstOrNull?.thread.updatedAt;
      final tb = b.ts.firstOrNull?.thread.updatedAt;
      if (ta != null && tb != null) return tb.compareTo(ta);
      if (ta != null) return -1;
      if (tb != null) return 1;
      return a.i.compareTo(b.i);
    });
  return [for (final r in rows) r.p];
}

/// Keeps [h]'s conversations current while [alive]: a long poll that the
/// host answers when anything changes there; [changed] after each answer.
Future<void> watchHostThreads(
  ProjectsApi api,
  ProjectHostState h, {
  required bool Function() alive,
  required void Function() changed,
}) async {
  if (!h.host.online) return;
  final store = api.agents(h.host);
  var version = -1;
  while (alive()) {
    final asked = DateTime.now();
    try {
      final snap = await store.snapshot(since: version, wait: 25);
      if (!alive()) return;
      final same = snap.version == version;
      version = snap.version;
      h.threads = snap.threads;
      changed();
      // A node that answers at once with nothing new (an old one, without
      // the long poll) is asked again in a while, not in a busy loop.
      if (same &&
          DateTime.now().difference(asked) < const Duration(seconds: 1)) {
        await Future<void>.delayed(const Duration(seconds: 3));
      }
    } catch (_) {
      await Future<void>.delayed(const Duration(seconds: 5));
    }
  }
}

/// Whether the 主节点 lends [p] to the other hosts.
bool projectLent(RegistryProject p, List<ProjectHostState> hosts) {
  for (final h in hosts) {
    if (h.host.isPrimary) return primaryLends(p, h.folders);
  }
  return false;
}

/// The host a new conversation in [p] would start on; null when none can.
HostCandidate? projectPick(RegistryProject p, List<ProjectHostState> hosts) =>
    pickHost(p, [for (final h in hosts) h.candidate(p)],
        lent: projectLent(p, hosts));

/// Why no host can take [p], host by host.
String projectNoHost(RegistryProject p, List<ProjectHostState> hosts) {
  final lent = projectLent(p, hosts);
  return '没有能接这个项目的节点：${[
    for (final h in hosts)
      '${h.host.name} ${whyNotHere(p, h.candidate(p), lent: lent)}'
  ].join('；')}。';
}

/// One host in the 运行在 menu: why it cannot take the conversation now,
/// null when it can.
typedef HostOption = ({ProjectHostState host, String? why});

/// Every host for the 运行在 menu of a conversation in [p], or of a new
/// project when [p] is null (its folder is made on the 主节点 and pulled
/// to the others when it starts): the ones that can take it first, most
/// Claude quota left first, then the others with why not.
/// Whether [h] can run AI conversations at all: online, answering, with
/// Claude Code. The host menus leave the others out.
bool hostHasAI(ProjectHostState h) =>
    h.host.online && h.error == null && (h.info?.claude?.available ?? false);

/// The hosts a conversation could be moved to, for its host chip: those
/// that can run AI, with their quota; one whose quota is used up is greyed
/// out, since the conversation could not go on there.
List<AgentPickOption> moveChoices(List<ProjectHostState> hosts, DateTime now) =>
    [
      for (final h in hosts)
        if (hostHasAI(h))
          AgentPickOption(
            h.host.name,
            h.host.name.split('.').first,
            hint: quotaLine(h.info?.quota, now),
            enabled: !quotaSpent(h.info?.quota, now),
          ),
    ];

List<HostOption> hostOptions(RegistryProject? p, List<ProjectHostState> hosts) {
  final lent = p != null && projectLent(p, hosts);
  String? why(ProjectHostState h) {
    if (p != null) return whyNotHere(p, h.candidate(p), lent: lent);
    // A new project: everything but its folder and code, which come with it.
    if (!h.host.online) return '不在线';
    final info = h.info;
    if (info == null) return '读不到这台电脑上的 rwc';
    final claude = info.claude;
    if (claude == null || !claude.available) {
      final problem = claude?.problem ?? '';
      return problem.isNotEmpty ? problem : '没有 Claude Code';
    }
    if (!info.operateEnabled) return '没打开「允许手机控制 AI」';
    if (!h.host.isPrimary && !info.projectSync) {
      return '这台的 rwc 还不会同步项目，要更新';
    }
    return null;
  }

  double left(ProjectHostState h) => h.info?.quota?.left ?? -1;
  final out = [
    for (final h in hosts)
      if (hostHasAI(h)) (host: h, why: why(h)),
  ];
  out.sort((a, b) {
    if ((a.why == null) != (b.why == null)) return a.why == null ? -1 : 1;
    final byLeft = left(b.host).compareTo(left(a.host));
    if (byLeft != 0) return byLeft;
    if (a.host.host.self != b.host.host.self) return a.host.host.self ? -1 : 1;
    return a.host.host.name.compareTo(b.host.host.name);
  });
  return out;
}

/// The host a conversation in [p] runs on: [onHost] when the owner picked
/// one in 运行在 and it can take it, else rwc's pick. Throws when the
/// picked host cannot take it now, rather than quietly running elsewhere.
HostCandidate? projectRunHost(
  RegistryProject p,
  List<ProjectHostState> hosts, {
  String? onHost,
}) {
  if (onHost == null) return projectPick(p, hosts);
  final h = hosts.where((h) => h.host.name == onHost).firstOrNull;
  if (h == null) {
    throw AgentsException('host_gone', '$onHost 不在主机互联里了，请重新选择运行的主机');
  }
  final c = h.candidate(p);
  final why = whyNotHere(p, c, lent: projectLent(p, hosts));
  if (why != null) {
    throw AgentsException('host_unavailable', '$onHost 现在接不了这个对话：$why');
  }
  return c;
}

/// Starts a conversation in [p] on [onHost] when the owner picked one, else
/// on the host with the most Claude quota left, first pulling the project
/// there from the 主节点 when it needs it ([preparing] says so). Null when
/// no host can take it.
Future<ProjectThread?> startProjectConversation(
  ProjectsApi api,
  RegistryProject p,
  List<ProjectHostState> hosts, {
  required String text,
  required String mode,
  String model = '',
  String effort = '',
  List<AgentAttachment> files = const [],
  void Function(String note)? preparing,
  String? onHost,
}) async {
  final lent = projectLent(p, hosts);
  final pick = projectRunHost(p, hosts, onHost: onHost);
  if (pick == null) return null;
  final h = hosts.firstWhere((h) => h.host.name == pick.host.name);
  if (needsPull(p, pick, lent: lent)) {
    preparing?.call('正在把「${p.label}」的项目记忆同步到 ${pick.host.name}…');
    await api.prepareProject(h.host, pick.folder!);
  }
  final t = await api.agents(h.host).create(
      cwd: pick.folder!, text: text, mode: mode, model: model, files: files);
  h.threads = [t, ...h.threads];
  return (host: h, thread: t);
}

/// The 主节点 when it is online, where 新对话 makes its project.
ProjectHostState? onlinePrimary(List<ProjectHostState> hosts) {
  for (final h in hosts) {
    if (h.host.isPrimary) return h.host.online ? h : null;
  }
  return null;
}

/// 新对话: a project of its own, made on the 主节点 in its backup folder and
/// named after the first message, then a conversation in it on the host with
/// the most Claude quota left. The other hosts pull the 项目名册 at once so
/// the new project has its folder there too. [made] hears of the project
/// as soon as it exists, so a start that fails after leaves it in the list.
/// Once the conversation is under way, [retitled] hears of the project again
/// with a title summed up from the message (see [retitleNewProject]).
Future<ProjectThread?> startNewConversation(
  ProjectsApi api,
  List<ProjectHostState> hosts, {
  required String text,
  required String mode,
  String model = '',
  String effort = '',
  List<AgentAttachment> files = const [],
  void Function(String note)? preparing,
  void Function(RegistryProject project)? made,
  void Function(RegistryProject project)? retitled,
  String? onHost,
}) async {
  final primary = onlinePrimary(hosts);
  if (primary == null) {
    throw const AgentsException('no_primary', '主节点不在线，现在不能新建项目');
  }
  final title = text.trim().isNotEmpty
      ? text
      : files.isNotEmpty
          ? files.first.name
          : '新对话';
  preparing?.call('正在主节点 ${primary.host.name} 上新建项目文件夹…');
  final p = await api.newProject(primary.host, title);
  made?.call(p);
  primary.folders = await api.folders(primary.host);
  await Future.wait([
    for (final h in hosts)
      if (h != primary && h.host.online && h.error == null)
        api.pullProjects(h.host).then((f) => h.folders = f).catchError((_) {
          // This host stays without the folder and is not picked.
          return h.folders ?? const HostFolders();
        }),
  ]);
  final started = await startProjectConversation(api, p, hosts,
      text: text,
      mode: mode,
      model: model,
      effort: effort,
      files: files,
      preparing: preparing,
      onHost: onHost);
  if (started != null && text.trim().isNotEmpty) {
    // Not awaited: the conversation is under way while it is named.
    retitleNewProject(api, primary.host, started.host.host, p, text).then((r) {
      if (r != null) retitled?.call(r);
    });
  }
  return started;
}

/// Names new project [p] the way Claude Code names a conversation: a few
/// words from Claude's small model on [runHost] (the host the conversation
/// went to, with the most quota left) summing up [text], put in the 项目名册
/// on [primary]. Null, and the cut-off first words stay, when that fails.
Future<RegistryProject?> retitleNewProject(
  ProjectsApi api,
  ProjectHost primary,
  ProjectHost runHost,
  RegistryProject p,
  String text,
) async {
  try {
    final title = (await api.summarizeTitle(runHost, text)).trim();
    if (title.isEmpty || title == p.title) return null;
    return await api.retitleProject(primary, p.name, title);
  } catch (_) {
    return null;
  }
}

/// Finds the conversation an open one moved on as: [thread] on [host].
Future<ProjectThread?> findMovedThread(
  ProjectsApi api,
  List<ProjectHostState> hosts,
  String host,
  String thread,
) async {
  ProjectHostState? h;
  for (final s in hosts) {
    if (s.host.name == host) h = s;
  }
  if (h == null) return null;
  for (var i = 0; i < 3; i++) {
    await h.load(api);
    for (final t in h.threads) {
      if (t.id == thread) return (host: h, thread: t);
    }
    await Future<void>.delayed(const Duration(seconds: 2));
  }
  return null;
}
