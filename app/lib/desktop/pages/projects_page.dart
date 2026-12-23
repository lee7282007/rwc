import 'dart:async';

import 'package:flutter/material.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../../agents/agent_client.dart';
import '../../agents/agent_files.dart';
import '../../agents/agent_models.dart';
import '../../agents/agent_rich.dart';
import '../../agents/agent_thread_screen.dart';
import '../../projects/node_choice.dart';
import 'document_import_dialog.dart';
import '../../projects/project_models.dart';
import '../../projects/projects_client.dart';
import '../../projects/projects_model.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../../widgets/pulse_dot.dart';

/// 项目: the projects of the 项目名册 with their conversations, laid out like
/// the Claude Code desktop app. The owner picks a project and writes;
/// rwc starts the conversation on the host with the most Claude quota
/// left (the sidebar's 设备 shows the hosts, their accounts and quotas).
class ProjectsPage extends StatefulWidget {
  final ProjectsApi api;

  /// This computer's node, for 「这个项目的文档」 (文档区); null leaves it out.
  final ApiService? docs;
  const ProjectsPage({super.key, required this.api, this.docs});

  @override
  State<ProjectsPage> createState() => _ProjectsPageState();
}

class _ProjectsPageState extends State<ProjectsPage> {
  List<RegistryProject> _projects = const [];
  List<ProjectHostState> _hosts = const [];
  String? _selected;
  bool _loading = true;
  String? _error;

  /// The conversation open on the right; null shows a new one's composer.
  ({ProjectHostState host, AgentThread thread})? _open;

  final _input = TextEditingController();
  final _files = AgentAttachments();
  String _mode = agentModes.first;

  /// The model a new conversation starts on; '' is the default.
  String _model = '';

  /// How hard it thinks; '' is the default.
  String _effort = '';
  bool _starting = false;

  /// The host the owner picked in 运行在; null leaves it to rwc (the
  /// one with the most Claude quota left).
  String? _onHost;

  /// What the page is doing before the conversation starts, shown under the
  /// composer: pulling the project to the host it picked.
  String? _preparing;

  /// The owner put the project list away, on a page wide enough for it.
  bool _listHidden = false;

  /// The list over a page too narrow to keep it beside the conversation.
  bool _listOver = false;

  /// The 已归档 part of the list is open.
  bool _showArchived = false;

  /// Bumped on each load: the hosts' long polls of an older one stop.
  int _watchGen = 0;

  /// What shows is this computer's copy from last time: the hosts have not
  /// all answered yet.
  bool _fromCache = false;

  /// Keeps the list on this computer a moment after it changes.
  Timer? _cacheTimer;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _watchGen++;
    _cacheTimer?.cancel();
    _input.dispose();
    _files.dispose();
    super.dispose();
  }

  /// The project and conversation open last, so a restart comes back to
  /// them: "project\nhost\nthread", the last two empty for its composer;
  /// nothing for 新对话.
  static const _lastKey = 'projects.last_open';
  bool _restored = false;

  Future<void> _saveLast() async {
    final o = _open;
    final value = _selected == null
        ? ''
        : [_selected!, o?.host.host.name ?? '', o?.thread.id ?? ''].join('\n');
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_lastKey, value);
    } catch (_) {
      // Only a convenience: the page opens on 新对话 instead.
    }
  }

  /// Opens what was open before the restart, once, when it is still there.
  Future<void> _restoreLast() async {
    if (_restored) return;
    _restored = true;
    String saved;
    try {
      saved = (await SharedPreferences.getInstance()).getString(_lastKey) ?? '';
    } catch (_) {
      return;
    }
    final parts = saved.split('\n');
    if (!mounted || parts.first.isEmpty || _selected != null || _open != null) {
      return;
    }
    if (!_projects.any((p) => p.name == parts.first)) return;
    ProjectThread? open;
    if (parts.length == 3 && parts[2].isNotEmpty) {
      for (final h in _hosts) {
        if (h.host.name != parts[1]) continue;
        for (final t in h.threads) {
          if (t.id == parts[2]) open = (host: h, thread: t);
        }
      }
    }
    setState(() {
      _selected = parts.first;
      _open = open;
    });
  }

  /// The projects, those with the latest conversations first, the way
  /// Claude Code lists recent work; the rest keep the 项目名册's order.
  List<RegistryProject> get _byRecent {
    DateTime? last(RegistryProject p) {
      final ts = projectThreads(p, _hosts);
      return ts.isEmpty ? null : ts.first.thread.updatedAt;
    }

    final shown = [
      for (final p in _projects)
        if (!p.archived) p
    ];
    final recent = [
      for (final p in shown)
        if (last(p) case final t?) (p: p, t: t)
    ]..sort((a, b) => b.t.compareTo(a.t));
    return [
      for (final r in recent) r.p,
      for (final p in shown)
        if (last(p) == null) p,
    ];
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    // The list as this computer saw it last, at once: the hosts, some of
    // them far or asleep, are asked again behind it.
    if (_projects.isEmpty) {
      final cached = await readProjectsCache();
      if (!mounted) return;
      if (cached != null && _projects.isEmpty) {
        setState(() {
          _projects = cached.projects;
          _hosts = cached.hosts;
          _fromCache = true;
        });
        await _restoreLast();
      }
    }
    try {
      final got = await loadProjects(
        widget.api,
        seed: (projects: _projects, hosts: _hosts, error: null),
        progress: (got) {
          if (!mounted) return;
          setState(() {
            _projects = got.projects;
            _setHosts(got.hosts);
          });
        },
      );
      if (!mounted) return;
      if (got.error != null && _projects.isNotEmpty) {
        // Still shows the list kept from last time, with why it is old.
        setState(() {
          _fromCache = false;
          _setHosts(got.hosts);
        });
        _say(got.error!);
        return;
      }
      setState(() {
        _fromCache = false;
        _setHosts(got.hosts);
        _error = got.error;
        if (got.error != null) return;
        _projects = got.projects;
        // No project picked is 新对话, a project of its own.
        if (!got.projects.any((p) => p.name == _selected)) _selected = null;
      });
      _watchHosts();
      if (got.error == null) {
        await _restoreLast();
        _saveCacheSoon();
      }
    } catch (e) {
      if (!mounted) return;
      if (_projects.isNotEmpty) {
        setState(() => _fromCache = false);
        _say('读取项目失败：$e');
      } else {
        setState(() => _error = '读取项目失败：$e');
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  /// Takes the hosts of a new load, the open conversation with them.
  void _setHosts(List<ProjectHostState> hosts) {
    _hosts = hosts;
    final o = _open;
    if (o == null) return;
    for (final h in hosts) {
      if (h.host.name == o.host.host.name) _open = (host: h, thread: o.thread);
    }
  }

  /// Keeps the list on this computer for the next opening, once it has
  /// been quiet for a moment.
  void _saveCacheSoon() {
    _cacheTimer?.cancel();
    _cacheTimer = Timer(const Duration(seconds: 2), () {
      if (mounted && !_fromCache) saveProjectsCache(_projects, _hosts);
    });
  }

  /// Keeps every host's conversations current, so the list shows what is
  /// running as it runs: a long poll per host, answered when anything
  /// changes there.
  void _watchHosts() {
    final gen = ++_watchGen;
    for (final h in _hosts) {
      if (h.host.online) unawaited(_watchHost(h, gen));
    }
  }

  Future<void> _watchHost(ProjectHostState h, int gen) async {
    final store = widget.api.agents(h.host);
    var version = -1;
    while (mounted && gen == _watchGen) {
      final asked = DateTime.now();
      try {
        final snap = await store.snapshot(since: version, wait: 25);
        if (!mounted || gen != _watchGen) return;
        final same = snap.version == version;
        version = snap.version;
        setState(() => h.threads = snap.threads);
        _saveCacheSoon();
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

  /// Conversations running or waiting on the owner, on every host and in
  /// every project, newest first.
  List<ProjectThread> get _running {
    final all = [
      for (final h in _hosts)
        for (final t in h.threads)
          if (!t.archived && (t.busy || t.waiting || t.queued))
            (host: h, thread: t),
    ]..sort((a, b) => b.thread.updatedAt.compareTo(a.thread.updatedAt));
    return all;
  }

  /// The project a conversation belongs to, by its host's folders.
  RegistryProject? _projectOf(ProjectThread o) {
    for (final p in _projects) {
      if (o.host.folders?.folders[p.name] == o.thread.cwd) return p;
    }
    return null;
  }

  ProjectHost? get _primary => onlinePrimary(_hosts)?.host;

  void _say(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  Future<String?> _askName(String title, String initial) async {
    final got = await showDialog<String>(
      context: context,
      builder: (context) => _NameDialog(title: title, initial: initial),
    );
    final name = got?.trim() ?? '';
    return name.isEmpty || name == initial ? null : name;
  }

  Future<bool> _confirm(String text, String action) async =>
      await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          backgroundColor: PbColors.surface,
          content: Text(text, style: const TextStyle(color: PbColors.text)),
          actions: [
            TextButton(
                onPressed: () => Navigator.pop(context, false),
                child: const Text('取消')),
            TextButton(
                key: const ValueKey('confirm-action'),
                onPressed: () => Navigator.pop(context, true),
                child: Text(action)),
          ],
        ),
      ) ??
      false;

  void _putProject(RegistryProject r) => setState(() => _projects = [
        for (final x in _projects) x.name == r.name ? r : x,
      ]);

  void _putThread(ProjectHostState h, AgentThread t) {
    setState(() {
      h.threads = [for (final x in h.threads) x.id == t.id ? t : x];
      if (_open?.thread.id == t.id) _open = (host: h, thread: t);
    });
  }

  Future<void> _renameProject(RegistryProject p) async {
    final primary = _primary;
    if (primary == null) return _say('主节点不在线，项目名改不了');
    final name = await _askName('项目改名', p.label);
    if (name == null) return;
    try {
      _putProject(await widget.api.retitleProject(primary, p.name, name));
    } on AgentsException catch (e) {
      _say(e.message);
    }
  }

  Future<void> _archiveProject(RegistryProject p, bool archived) async {
    final primary = _primary;
    if (primary == null) return _say('主节点不在线，现在没法归档');
    if (archived) {
      final live = [
        for (final o in projectThreads(p, _hosts))
          if (o.thread.busy || o.thread.waiting) o
      ];
      if (live.isNotEmpty &&
          !await _confirm(
              '「${p.label}」里还有 ${live.length} 个对话在运行，归档会先停掉它们。', '停掉并归档')) {
        return;
      }
      for (final o in live) {
        try {
          _putThread(
              o.host, await widget.api.agents(o.host.host).stop(o.thread.id));
        } on AgentsException catch (e) {
          return _say(e.message);
        }
      }
    }
    try {
      _putProject(await widget.api.archiveProject(primary, p.name, archived));
      if (archived && _selected == p.name) {
        setState(() {
          _selected = null;
          _open = null;
        });
        _saveLast();
      }
    } on AgentsException catch (e) {
      _say(e.message);
    }
  }

  Future<void> _renameThread(ProjectThread o) async {
    final t = o.thread;
    final name = await _askName('对话改名', t.title.isEmpty ? t.lastText : t.title);
    if (name == null) return;
    try {
      _putThread(
          o.host, await widget.api.agents(o.host.host).rename(t.id, name));
    } on AgentsException catch (e) {
      _say(e.message);
    }
  }

  Future<void> _archiveThread(ProjectThread o, bool archived) async {
    final t = o.thread;
    if (archived &&
        (t.busy || t.waiting) &&
        !await _confirm('这个对话还在运行，归档会先停掉它。', '停掉并归档')) {
      return;
    }
    try {
      _putThread(
          o.host, await widget.api.agents(o.host.host).archive(t.id, archived));
      if (archived && _open?.thread.id == t.id) {
        setState(() => _open = null);
        _saveLast();
      }
    } on AgentsException catch (e) {
      _say(e.message);
    }
  }

  Future<void> _menu(
      Offset at, List<(String, String, Future<void> Function())> items) async {
    final overlay = Overlay.of(context).context.findRenderObject() as RenderBox;
    final picked = await showMenu<int>(
      context: context,
      color: PbColors.surface2,
      position: RelativeRect.fromRect(
          at & const Size(1, 1), Offset.zero & overlay.size),
      items: [
        for (var i = 0; i < items.length; i++)
          PopupMenuItem<int>(
            key: ValueKey('menu-${items[i].$1}'),
            value: i,
            child: Text(items[i].$2,
                style: TextStyle(
                    color: items[i].$1 == 'delete'
                        ? PbColors.coral
                        : PbColors.text,
                    fontSize: 13.5)),
          ),
      ],
    );
    if (picked != null) await items[picked].$3();
  }

  void _projectMenu(RegistryProject p, Offset at) => _menu(at, [
        if (!p.archived) ('new', '新对话', () async => _newInProject(p)),
        if (widget.docs != null)
          ('docs', '这个项目的文档…', () => _projectDocuments(p)),
        ('rename', '重命名', () => _renameProject(p)),
        p.archived
            ? ('unarchive', '恢复', () => _archiveProject(p, false))
            : ('archive', '归档', () => _archiveProject(p, true)),
      ]);

  void _threadMenu(ProjectThread o, Offset at) => _menu(at, [
        ('rename', '重命名', () => _renameThread(o)),
        o.thread.archived
            ? ('unarchive', '恢复', () => _archiveThread(o, false))
            : ('archive', '归档', () => _archiveThread(o, true)),
        ('delete', '删除', () => _deleteThread(o)),
      ]);

  /// The project's documents in 文档区, and its files to archive there.
  Future<void> _projectDocuments(RegistryProject p) => showDialog<void>(
        context: context,
        builder: (_) =>
            DocumentImportDialog(api: widget.docs!, project: p.name),
      );

  /// A new conversation in [p]: its composer, on the right.
  void _newInProject(RegistryProject p) {
    setState(() {
      _selected = p.name;
      _open = null;
      _listOver = false;
    });
    _saveLast();
  }

  Future<void> _deleteThread(ProjectThread o) async {
    final t = o.thread;
    final name = t.title.isEmpty ? t.lastText : t.title;
    final live = t.busy || t.waiting ? '\n它还在运行，会先被停掉。' : '';
    if (!await _confirm(
        '删除「$name」？\n对话记录会从 rwc 里删掉，不能恢复；项目里的文件不受影响。$live', '删除')) {
      return;
    }
    try {
      await widget.api.agents(o.host.host).delete(t.id);
      if (!mounted) return;
      setState(() {
        o.host.threads = [
          for (final x in o.host.threads)
            if (x.id != t.id) x
        ];
        if (_open?.thread.id == t.id) _open = null;
      });
      _saveLast();
    } on AgentsException catch (e) {
      _say(e.message);
    }
  }

  /// A conversation row of the list.
  Widget _threadRow(ProjectThread o, {String? trailing, double indent = 22}) {
    final t = o.thread;
    return Padding(
      padding: EdgeInsets.only(left: indent),
      child: _SideButton(
        key: ValueKey('thread-row-${t.id}'),
        icon: null,
        lead: t.busy
            ? const PulseDot(key: ValueKey('running-dot'))
            : t.queued
                ? const Icon(Icons.schedule, size: 14, color: PbColors.text2)
                : t.waiting
                    ? const Icon(Icons.pan_tool_outlined,
                        size: 14, color: PbColors.amber)
                    : null,
        label: t.title.isEmpty ? t.lastText : t.title,
        trailing: t.offline ? '离线' : trailing,
        selected: _open?.thread.id == t.id,
        onTap: () {
          final p = _projectOf(o);
          if (p != null && p.name != _selected) {
            setState(() => _selected = p.name);
          }
          _openThread(o.host, t);
        },
        onMenu: (at) => _threadMenu(o, at),
      ),
    );
  }

  /// The hosts the open conversation could go to, for its host chip.
  List<AgentPickOption> get _hostChoices => moveChoices(_hosts, DateTime.now());

  RegistryProject? get _project {
    for (final p in _projects) {
      if (p.name == _selected) return p;
    }
    return null;
  }

  void _openThread(ProjectHostState h, AgentThread t) {
    setState(() {
      _open = (host: h, thread: t);
      _listOver = false;
    });
    _saveLast();
  }

  /// Opens the conversation an open one moved on as, on [host].
  Future<void> _followMove(String host, String thread) async {
    final o = await findMovedThread(widget.api, _hosts, host, thread);
    if (o != null && mounted) _openThread(o.host, o.thread);
  }

  Future<void> _newConversation() async {
    final h = _open?.host;
    setState(() {
      _open = null;
      _selected = null;
      _listOver = false;
    });
    _saveLast();
    if (h != null) {
      await h.load(widget.api);
      if (mounted) setState(() {});
    }
  }

  Future<void> _start() async {
    final p = _project;
    final text = _input.text.trim();
    final files = _files.files;
    if ((text.isEmpty && files.isEmpty) || _starting) return;
    if (!_canStart(p)) return;
    setState(() => _starting = true);
    try {
      void note(String n) {
        if (mounted) setState(() => _preparing = n);
      }

      ProjectThread? o;
      if (p == null) {
        o = await startNewConversation(
          widget.api,
          _hosts,
          text: text,
          mode: _mode,
          files: files,
          preparing: note,
          onHost: _onHost,
          model: _model,
          effort: _effort,
          // From here on a retry goes into this project, not another new one.
          made: (made) {
            if (mounted) {
              setState(() {
                _projects = [..._projects, made];
                _selected = made.name;
              });
              _saveLast();
            }
          },
          // Its title summed up by Claude, a few seconds in.
          retitled: (r) {
            if (mounted) {
              setState(() => _projects = [
                    for (final x in _projects) x.name == r.name ? r : x
                  ]);
            }
          },
        );
      } else {
        o = await startProjectConversation(widget.api, p, _hosts,
            text: text,
            mode: _mode,
            files: files,
            preparing: note,
            onHost: _onHost,
            model: _model,
            effort: _effort);
      }
      if (o == null || !mounted) return;
      _input.clear();
      _files.clear();
      _openThread(o.host, o.thread);
    } on AgentsException catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(e.message)));
      }
    } finally {
      if (mounted) {
        setState(() {
          _starting = false;
          _preparing = null;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_loading && _projects.isEmpty) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 3));
    }
    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(_error!, style: const TextStyle(color: PbColors.text2)),
            const SizedBox(height: 12),
            TextButton(onPressed: _load, child: const Text('重试')),
          ],
        ),
      );
    }
    if (_projects.isEmpty) {
      return const Center(
        child: Text(
          '项目名册还是空的',
          style: TextStyle(color: PbColors.text2, fontSize: 15),
        ),
      );
    }
    return LayoutBuilder(builder: (context, c) {
      // The list beside the conversation takes a third of a narrow page;
      // below this it comes over the page instead.
      final roomy = c.maxWidth >= _listBesideFrom;
      final beside = roomy && !_listHidden;
      final listWidth = c.maxWidth >= 1000 ? 272.0 : 240.0;
      final toggle = beside
          ? null
          : _ListToggle(
              onTap: () => setState(() {
                if (roomy) {
                  _listHidden = false;
                } else {
                  _listOver = true;
                }
              }),
            );
      final main =
          _open == null ? _composerPane(toggle) : _conversation(toggle);
      return Stack(
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (beside) ...[
                SizedBox(width: listWidth, child: _sidebar()),
                const VerticalDivider(width: 1, color: PbColors.hairline),
              ],
              Expanded(child: main),
            ],
          ),
          if (_listOver && !roomy) ...[
            Positioned.fill(
              child: GestureDetector(
                key: const ValueKey('project-list-scrim'),
                onTap: () => setState(() => _listOver = false),
                child: const ColoredBox(color: Color(0x99000000)),
              ),
            ),
            Positioned(
              left: 0,
              top: 0,
              bottom: 0,
              width: listWidth,
              child: Material(
                color: PbColors.bg,
                elevation: 8,
                child: _sidebar(),
              ),
            ),
          ],
        ],
      );
    });
  }

  /// The narrowest page that keeps the project list beside the
  /// conversation.
  static const double _listBesideFrom = 760;

  Widget _conversation(Widget? toggle) {
    final o = _open!;
    return AgentThreadScreen(
      toggle: toggle,
      key: ValueKey('thread-${o.host.host.name}-${o.thread.id}'),
      store: threadStore(widget.api, _hosts, o),
      threadId: o.thread.id,
      initial: o.thread,
      hostName: o.host.host.name,
      onClose: _newConversation,
      onMoved: _followMove,
      hostChoices: _hostChoices,
    );
  }

  Widget _sidebar() {
    final p = _project;
    return ListView(
      padding: const EdgeInsets.fromLTRB(12, 16, 12, 16),
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(8, 0, 4, 10),
          child: Row(
            children: [
              const Expanded(
                child: Text(
                  '项目',
                  style: TextStyle(
                    color: PbColors.text,
                    fontSize: 20,
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
              IconButton(
                tooltip: _loading ? '正在读取各台主机…' : '刷新',
                onPressed: _loading ? null : _load,
                icon: _loading
                    ? const SizedBox(
                        key: ValueKey('projects-loading'),
                        width: 16,
                        height: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(
                        Icons.refresh,
                        color: PbColors.text2,
                        size: 20,
                      ),
              ),
              IconButton(
                key: const ValueKey('project-list-hide'),
                tooltip: '收起项目列表',
                onPressed: () => setState(() {
                  _listHidden = true;
                  _listOver = false;
                }),
                icon: const Icon(
                  Icons.view_sidebar_outlined,
                  color: PbColors.text2,
                  size: 20,
                ),
              ),
            ],
          ),
        ),
        _SideButton(
          key: const ValueKey('new-thread'),
          icon: Icons.edit_square,
          label: '新对话',
          selected: _open == null && _selected == null,
          onTap: _newConversation,
        ),
        if (_running case final running when running.isNotEmpty) ...[
          const SizedBox(height: 14),
          const _SectionLabel('进行中', key: ValueKey('running-section')),
          for (final o in running)
            _threadRow(o,
                indent: 0,
                trailing:
                    _projectOf(o)?.label ?? o.host.host.name.split('.').first),
        ],
        const SizedBox(height: 14),
        for (final proj in _byRecent) ...[
          _SideButton(
            key: ValueKey('project-${proj.name}'),
            icon: Icons.folder_outlined,
            label: proj.label,
            selected: proj.name == _selected && _open == null,
            bold: proj.name == _selected,
            tail: projectThreads(proj, _hosts)
                    .any((o) => !o.thread.archived && o.thread.busy)
                ? const PulseDot(key: ValueKey('project-running-dot'))
                : null,
            onTap: () {
              setState(() {
                _selected = proj.name;
                _open = null;
                _listOver = false;
              });
              _saveLast();
            },
            onMenu: (at) => _projectMenu(proj, at),
          ),
          if (proj.name == p?.name)
            for (final o in projectThreads(proj, _hosts))
              if (!o.thread.archived) _threadRow(o),
        ],
        ..._archivedPart(),
      ],
    );
  }

  /// 已归档 at the foot of the list: the archived projects, and the archived
  /// conversations of the others. Each comes back through its menu.
  List<Widget> _archivedPart() {
    final projects = [
      for (final p in _projects)
        if (p.archived) p
    ];
    final threads = [
      for (final p in _projects)
        if (!p.archived)
          for (final o in projectThreads(p, _hosts, archived: true))
            if (o.thread.archived) (p: p, o: o)
    ];
    final n = projects.length + threads.length;
    if (n == 0) return const [];
    return [
      const SizedBox(height: 14),
      _SideButton(
        key: const ValueKey('archived-toggle'),
        icon: _showArchived ? Icons.expand_more : Icons.chevron_right,
        label: '已归档（$n）',
        onTap: () => setState(() => _showArchived = !_showArchived),
      ),
      if (_showArchived) ...[
        for (final proj in projects)
          Padding(
            padding: const EdgeInsets.only(left: 22),
            child: _SideButton(
              key: ValueKey('archived-project-${proj.name}'),
              icon: Icons.folder_outlined,
              label: proj.label,
              onTap: () => _say('右键（或长按）选「恢复」，它就回到列表里'),
              onMenu: (at) => _projectMenu(proj, at),
            ),
          ),
        for (final x in threads) _threadRow(x.o, trailing: x.p.label),
      ],
    ];
  }

  /// Whether 发送 can start the conversation: a 主节点 for a new project, and
  /// the host picked in 运行在 (or, left to rwc, any host) taking it.
  bool _canStart(RegistryProject? p) {
    if (p == null && onlinePrimary(_hosts) == null) return false;
    final options = hostOptions(p, _hosts);
    final on = _onHost;
    if (on == null) return options.any((o) => o.why == null);
    return options.any((o) => o.host.host.name == on && o.why == null);
  }

  static const _auto = '';

  /// 运行在: where the conversation will run. 自动 is rwc's pick, the
  /// host with the most Claude quota left; any other host can be picked by
  /// hand, and the ones that cannot take it now say why.
  Widget _runOnPicker(List<HostOption> options, DateTime now) {
    final auto = options.where((o) => o.why == null).firstOrNull;
    final on = _onHost;
    final chosen = on == null
        ? null
        : options.where((o) => o.host.host.name == on).firstOrNull;
    String quota(ProjectHostState h) => quotaLine(h.info?.quota, now);
    final label = on == null
        ? (auto == null
            ? '自动'
            : '自动 · ${auto.host.host.name} · ${quota(auto.host)}')
        : chosen == null
            ? on
            : '${chosen.host.host.name} · ${quota(chosen.host)}';
    final problem = on == null
        ? null
        : chosen == null
            ? '$on 不在主机互联里了'
            : chosen.why == null
                ? null
                : '${chosen.host.host.name} 现在接不了：${chosen.why}';
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        PopupMenuButton<String>(
          key: const ValueKey('run-on'),
          tooltip: '选择在哪台主机上运行',
          initialValue: on ?? _auto,
          onSelected: (v) => setState(() => _onHost = v == _auto ? null : v),
          itemBuilder: (_) => [
            PopupMenuItem(
              key: const ValueKey('run-on-auto'),
              value: _auto,
              child: Text(auto == null
                  ? '自动（Claude 限额剩得最多的）'
                  : '自动（现在是 ${auto.host.host.name}，限额剩得最多）'),
            ),
            const PopupMenuDivider(),
            for (final o in options)
              PopupMenuItem(
                key: ValueKey('run-on-${o.host.host.name}'),
                value: o.host.host.name,
                enabled: o.why == null,
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(o.host.host.name),
                    Text(
                      o.why ?? quota(o.host),
                      style: TextStyle(
                        fontSize: 11.5,
                        color: o.why == null ? PbColors.text3 : PbColors.coral,
                      ),
                    ),
                  ],
                ),
              ),
          ],
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 4),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                const Icon(Icons.dns_outlined, size: 14, color: PbColors.text3),
                const SizedBox(width: 6),
                Text(
                  '运行在：$label',
                  key: const ValueKey('picked-host'),
                  style: const TextStyle(color: PbColors.text2, fontSize: 12),
                ),
                const Icon(Icons.arrow_drop_down,
                    size: 18, color: PbColors.text3),
              ],
            ),
          ),
        ),
        if (problem != null)
          Text(
            problem,
            key: const ValueKey('run-on-problem'),
            style: const TextStyle(color: PbColors.coral, fontSize: 12),
          ),
      ],
    );
  }

  Widget _composerPane(Widget? toggle) {
    final p = _project;
    final primary = p == null ? onlinePrimary(_hosts) : null;
    final options = hostOptions(p, _hosts);
    final canSend = _canStart(p);
    final now = DateTime.now();
    final pane = Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 40),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 720),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text(
                p?.label ?? '新对话',
                key: const ValueKey('composer-title'),
                textAlign: TextAlign.center,
                style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 26,
                  fontWeight: FontWeight.w600,
                ),
              ),
              const SizedBox(height: 24),
              AgentComposer(
                controller: _input,
                files: _files,
                sending: _starting,
                busy: false,
                mode: _mode,
                onMode: (m) => setState(() => _mode = m),
                chips: [
                  agentModelChip(_model, (m) => setState(() => _model = m),
                      effort: _effort,
                      onEffort: (e) => setState(() => _effort = e)),
                ],
                onSend: canSend ? _start : () {},
                onInterrupt: () {},
                hint: p == null
                    ? '要 Claude 做什么？会新建一个项目文件夹'
                    : '要 Claude 在「${p.label}」里做什么？',
                autofocus: true,
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 2, 20, 0),
                child: _preparing != null
                    ? Text(
                        _preparing!,
                        key: const ValueKey('preparing'),
                        style: const TextStyle(
                          color: PbColors.text3,
                          fontSize: 12,
                        ),
                      )
                    : _fromCache
                        ? const Text(
                            '正在读取各台主机的最新状态…',
                            key: ValueKey('from-cache'),
                            style:
                                TextStyle(color: PbColors.text3, fontSize: 12),
                          )
                        : p == null && primary == null
                            ? const Text(
                                '主节点不在线，现在不能新建项目。',
                                key: ValueKey('new-project-note'),
                                style: TextStyle(
                                    color: PbColors.coral, fontSize: 12),
                              )
                            : p != null && options.every((o) => o.why != null)
                                ? Text(
                                    '${projectNoHost(p, _hosts)}设备、登录和限额在左边「设备」里。',
                                    key: const ValueKey('no-host'),
                                    style: const TextStyle(
                                      color: PbColors.coral,
                                      fontSize: 12,
                                    ),
                                  )
                                : Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    children: [
                                      if (p == null)
                                        Text(
                                          '会在主节点 ${primary!.host.name} 的备份目录里新建项目文件夹',
                                          key: const ValueKey(
                                              'new-project-note'),
                                          style: const TextStyle(
                                            color: PbColors.text3,
                                            fontSize: 12,
                                          ),
                                        ),
                                      _runOnPicker(options, now),
                                    ],
                                  ),
              ),
            ],
          ),
        ),
      ),
    );
    if (toggle == null) return pane;
    return Stack(
      children: [
        Positioned.fill(child: pane),
        Positioned(left: 8, top: 10, child: toggle),
      ],
    );
  }
}

/// Brings back the project list.
class _ListToggle extends StatelessWidget {
  final VoidCallback onTap;
  const _ListToggle({required this.onTap});

  @override
  Widget build(BuildContext context) => IconButton(
        key: const ValueKey('project-list-show'),
        tooltip: '项目列表',
        onPressed: onTap,
        icon: const Icon(Icons.view_sidebar_outlined,
            color: PbColors.text2, size: 20),
      );
}

/// A row of the sidebar, as in the Claude Code desktop app.
class _SideButton extends StatefulWidget {
  final IconData? icon;

  /// In place of [icon]: the running dot, the waiting hand.
  final Widget? lead;
  final String label;
  final String? trailing;

  /// After the label: the running dot of a project.
  final Widget? tail;
  final bool selected;
  final bool bold;
  final VoidCallback onTap;

  /// Right click or long press: 改名, 归档 or 恢复.
  final void Function(Offset at)? onMenu;
  const _SideButton({
    super.key,
    required this.icon,
    required this.label,
    required this.onTap,
    this.lead,
    this.trailing,
    this.tail,
    this.onMenu,
    this.selected = false,
    this.bold = false,
  });

  @override
  State<_SideButton> createState() => _SideButtonState();
}

class _SideButtonState extends State<_SideButton> {
  /// The mouse is over the row: its ⋯ shows, as in Claude's list.
  bool _hover = false;

  @override
  Widget build(BuildContext context) => MouseRegion(
        onEnter: (_) => setState(() => _hover = true),
        onExit: (_) => setState(() => _hover = false),
        child: GestureDetector(
          onSecondaryTapUp: widget.onMenu == null
              ? null
              : (d) => widget.onMenu!(d.globalPosition),
          onLongPressStart: widget.onMenu == null
              ? null
              : (d) => widget.onMenu!(d.globalPosition),
          child: Material(
            color: widget.selected ? PbColors.surface2 : Colors.transparent,
            borderRadius: BorderRadius.circular(PbRadii.thumb),
            child: InkWell(
              borderRadius: BorderRadius.circular(PbRadii.thumb),
              onTap: widget.onTap,
              child: Padding(
                padding:
                    const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
                child: Row(
                  children: [
                    if (widget.lead != null) ...[
                      SizedBox(width: 16, child: Center(child: widget.lead)),
                      const SizedBox(width: 10),
                    ] else if (widget.icon != null) ...[
                      Icon(widget.icon, size: 16, color: PbColors.text2),
                      const SizedBox(width: 10),
                    ],
                    Expanded(
                      child: Text(
                        widget.label,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          color: PbColors.text,
                          fontSize: 13.5,
                          fontWeight:
                              widget.bold ? FontWeight.w600 : FontWeight.w400,
                        ),
                      ),
                    ),
                    if (widget.onMenu != null && (_hover || widget.selected))
                      Builder(
                        builder: (context) => InkWell(
                          key: const ValueKey('row-menu'),
                          borderRadius: BorderRadius.circular(6),
                          onTap: () {
                            final box = context.findRenderObject() as RenderBox;
                            widget.onMenu!(
                                box.localToGlobal(Offset(0, box.size.height)));
                          },
                          child: const Padding(
                            padding: EdgeInsets.symmetric(horizontal: 4),
                            child: Icon(Icons.more_horiz,
                                size: 18, color: PbColors.text2),
                          ),
                        ),
                      ),
                    if (widget.tail != null) ...[
                      const SizedBox(width: 8),
                      widget.tail!,
                    ],
                    if (widget.trailing != null) ...[
                      const SizedBox(width: 6),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 80),
                        child: Text(
                          widget.trailing!,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                              color: PbColors.text3, fontSize: 11),
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            ),
          ),
        ),
      );
}

/// Asks for a new name; owns its text field, which outlives the pop.
class _NameDialog extends StatefulWidget {
  final String title;
  final String initial;
  const _NameDialog({required this.title, required this.initial});

  @override
  State<_NameDialog> createState() => _NameDialogState();
}

class _NameDialogState extends State<_NameDialog> {
  late final _c = TextEditingController(text: widget.initial);

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
        backgroundColor: PbColors.surface,
        title: Text(widget.title, style: const TextStyle(color: PbColors.text)),
        content: TextField(
          key: const ValueKey('rename-input'),
          controller: _c,
          autofocus: true,
          style: const TextStyle(color: PbColors.text),
          onSubmitted: (v) => Navigator.pop(context, v),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context), child: const Text('取消')),
          TextButton(
              key: const ValueKey('rename-save'),
              onPressed: () => Navigator.pop(context, _c.text),
              child: const Text('保存')),
        ],
      );
}

/// A small heading of the list.
class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text, {super.key});

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(10, 0, 10, 6),
        child: Text(text,
            style: const TextStyle(color: PbColors.text3, fontSize: 12)),
      );
}
