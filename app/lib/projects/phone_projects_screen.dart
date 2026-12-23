import 'dart:async';

import 'package:flutter/material.dart';

import '../agents/agent_client.dart';
import '../agents/agent_files.dart';
import '../agents/agent_models.dart';
import '../agents/agent_thread_screen.dart';
import '../theme/pb_theme.dart';
import '../widgets/pulse_dot.dart';
import 'node_choice.dart';
import 'project_models.dart';
import 'projects_client.dart';
import 'projects_model.dart';

/// 项目 on the phone, as on the desktop: the 项目名册's projects; in one,
/// its conversations on every host and a box to start another, which
/// rwc runs on the host with the most Claude quota left.
class PhoneProjectsScreen extends StatefulWidget {
  const PhoneProjectsScreen({super.key, this.api, this.longPoll = true});

  /// Null: the paired node.
  final ProjectsApi? api;

  /// Off in tests: conversations fetch once.
  final bool longPoll;

  @override
  State<PhoneProjectsScreen> createState() => _PhoneProjectsScreenState();
}

class _PhoneProjectsScreenState extends State<PhoneProjectsScreen> {
  ProjectsApi? _api;
  List<RegistryProject> _projects = const [];
  List<ProjectHostState> _hosts = const [];
  bool _loading = true;
  String? _error;

  /// Bumped on each load and on leaving: older long polls stop.
  int _watchGen = 0;

  @override
  void dispose() {
    _watchGen++;
    super.dispose();
  }

  @override
  void initState() {
    super.initState();
    unawaited(_init());
  }

  Future<void> _init() async {
    _api = widget.api ?? await pairedProjectsApi();
    if (!mounted) return;
    if (_api == null) {
      setState(() {
        _loading = false;
        _error = '还没有连上电脑';
      });
      return;
    }
    await _load();
  }

  Future<void> _load() async {
    final api = _api;
    if (api == null) return;
    setState(() => _loading = true);
    void show(ProjectsLoad got) => setState(() {
          _projects = [
            for (final p in got.projects)
              if (!p.archived) p
          ];
          _hosts = got.hosts;
        });
    // The list as the phone saw it last, at once; the hosts are asked again
    // behind it.
    if (_projects.isEmpty) {
      final cached = await readProjectsCache();
      if (!mounted) return;
      if (cached != null && _projects.isEmpty) show(cached);
    }
    try {
      final got = await loadProjects(api,
          seed: (projects: _projects, hosts: _hosts, error: null),
          progress: (got) {
        if (mounted) show(got);
      });
      if (!mounted) return;
      if (got.error != null && _projects.isNotEmpty) {
        setState(() {
          _hosts = got.hosts;
          _error = got.error;
        });
        return;
      }
      setState(() {
        _projects = [
          for (final p in got.projects)
            if (!p.archived) p
        ];
        _hosts = got.hosts;
        _error = got.error;
      });
      if (got.error == null) {
        unawaited(saveProjectsCache(got.projects, got.hosts));
      }
      if (widget.longPoll) {
        final gen = ++_watchGen;
        for (final h in got.hosts) {
          unawaited(watchHostThreads(api, h,
              alive: () => mounted && gen == _watchGen,
              changed: () => setState(() {})));
        }
      }
    } catch (e) {
      if (mounted) setState(() => _error = '读取项目失败：${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _open(RegistryProject p) async {
    final api = _api;
    if (api == null) return;
    await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) => PhoneProjectScreen(
            api: api, project: p, hosts: _hosts, longPoll: widget.longPoll)));
    if (mounted) setState(() {});
  }

  @override
  Widget build(BuildContext context) {
    final now = DateTime.now();
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: const Text('项目'),
        actions: [
          IconButton(
              tooltip: '刷新',
              onPressed: _loading ? null : _load,
              icon: const Icon(Icons.refresh)),
        ],
      ),
      body: _loading && _projects.isEmpty
          ? const Center(child: CircularProgressIndicator(strokeWidth: 3))
          : RefreshIndicator(
              onRefresh: _load,
              child: ListView(
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
                children: [
                  if (_error case final e?)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 24),
                      child: Text(e,
                          key: const ValueKey('projects-error'),
                          textAlign: TextAlign.center,
                          style: const TextStyle(
                              color: PbColors.text2, height: 1.5)),
                    )
                  else if (_projects.isEmpty)
                    const Padding(
                      padding: EdgeInsets.symmetric(vertical: 24),
                      child: Text('项目名册还是空的',
                          textAlign: TextAlign.center,
                          style: TextStyle(color: PbColors.text2)),
                    ),
                  for (final p in projectsByActivity(_projects, _hosts))
                    Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: _ProjectRow(
                        key: ValueKey('phone-project-${p.name}'),
                        project: p,
                        threads: projectThreads(p, _hosts),
                        now: now,
                        onTap: () => _open(p),
                      ),
                    ),
                ],
              ),
            ),
    );
  }
}

/// 工作 tab's 项目: the projects most recently worked in, right on the first
/// screen, each opening as it does from the 项目 page. [shown] of them; the
/// rest are behind 全部.
class PhoneProjectsSection extends StatefulWidget {
  const PhoneProjectsSection({
    super.key,
    this.api,
    this.longPoll = true,
    this.shown = 6,
  });

  /// Null: the paired node.
  final ProjectsApi? api;

  /// Off in tests: read once, no timer.
  final bool longPoll;

  final int shown;

  @override
  State<PhoneProjectsSection> createState() => _PhoneProjectsSectionState();
}

class _PhoneProjectsSectionState extends State<PhoneProjectsSection>
    with WidgetsBindingObserver {
  ProjectsApi? _api;
  List<RegistryProject> _projects = const [];
  List<ProjectHostState> _hosts = const [];
  String? _error;
  bool _loaded = false;
  bool _loading = false;
  bool _disposed = false;

  /// Bumped on each load and on leaving: older long polls stop.
  int _watchGen = 0;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_init());
  }

  Future<void> _init() async {
    _api = widget.api ?? await pairedProjectsApi();
    if (_disposed || _api == null) return;
    await _load();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && _api != null) {
      unawaited(_load());
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _watchGen++;
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  Future<void> _load() async {
    final api = _api;
    if (api == null || _loading) return;
    _loading = true;
    void show(ProjectsLoad got) => setState(() {
          _projects = [
            for (final p in got.projects)
              if (!p.archived) p
          ];
          _hosts = got.hosts;
          _loaded = true;
        });
    if (_projects.isEmpty) {
      final cached = await readProjectsCache();
      if (_disposed) {
        _loading = false;
        return;
      }
      if (cached != null && _projects.isEmpty) show(cached);
    }
    try {
      final got = await loadProjects(api,
          seed: (projects: _projects, hosts: _hosts, error: null),
          progress: (got) {
        if (!_disposed) show(got);
      });
      if (_disposed) return;
      if (got.error == null) {
        unawaited(saveProjectsCache(got.projects, got.hosts));
      }
      setState(() {
        _projects = [
          for (final p in got.projects)
            if (!p.archived) p
        ];
        _hosts = got.hosts;
        _error = got.error;
        _loaded = true;
      });
      // What runs shows as it runs: each host answers a long poll when
      // anything changes there.
      if (widget.longPoll) {
        final gen = ++_watchGen;
        for (final h in got.hosts) {
          unawaited(watchHostThreads(api, h,
              alive: () => !_disposed && gen == _watchGen,
              changed: () => setState(() {})));
        }
      }
    } catch (e) {
      if (_disposed) return;
      setState(() {
        _error = '读取项目失败：${agentsErrorText(e)}';
        _loaded = true;
      });
    } finally {
      _loading = false;
    }
  }

  Future<void> _open(RegistryProject p) async {
    final api = _api;
    if (api == null) return;
    await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) => PhoneProjectScreen(
            api: api, project: p, hosts: _hosts, longPoll: widget.longPoll)));
    if (!_disposed) await _load();
  }

  Future<void> _openAll() async {
    await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) =>
            PhoneProjectsScreen(api: widget.api, longPoll: widget.longPoll)));
    if (!_disposed) await _load();
  }

  @override
  Widget build(BuildContext context) {
    if (_api == null) return const SizedBox.shrink();
    final now = DateTime.now();
    // What waits on the owner or runs first, then the most recently
    // worked in; projects with no conversation keep the 项目名册's order.
    final rows = [
      for (final p in projectsByActivity(_projects, _hosts))
        (project: p, threads: projectThreads(p, _hosts)),
    ];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(8, 4, 4, 6),
          child: Row(
            children: [
              const Expanded(
                child: Text('项目',
                    style: TextStyle(
                        color: PbColors.text2,
                        fontSize: 13,
                        fontWeight: FontWeight.w600)),
              ),
              TextButton(
                key: const ValueKey('home-projects-all'),
                onPressed: _openAll,
                style: TextButton.styleFrom(foregroundColor: PbColors.amber),
                child: Text(_projects.length > widget.shown
                    ? '全部 ${_projects.length}'
                    : '全部'),
              ),
            ],
          ),
        ),
        if (!_loaded)
          const Padding(
            padding: EdgeInsets.symmetric(vertical: 16),
            child: Center(
                child: SizedBox(
                    width: 20,
                    height: 20,
                    child: CircularProgressIndicator(strokeWidth: 2.5))),
          )
        else if (_error case final e? when _projects.isEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(8, 0, 8, 8),
            child: Text(e,
                key: const ValueKey('home-projects-error'),
                style: const TextStyle(
                    color: PbColors.text3, fontSize: 12.5, height: 1.4)),
          )
        else if (_projects.isEmpty)
          const Padding(
            padding: EdgeInsets.fromLTRB(8, 0, 8, 8),
            child: Text('项目名册还是空的',
                style: TextStyle(color: PbColors.text3, fontSize: 12.5)),
          ),
        for (final r in rows.take(widget.shown))
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: _ProjectRow(
              key: ValueKey('home-project-${r.project.name}'),
              project: r.project,
              threads: r.threads,
              now: now,
              onTap: () => _open(r.project),
            ),
          ),
      ],
    );
  }
}

class _ProjectRow extends StatelessWidget {
  const _ProjectRow({
    super.key,
    required this.project,
    required this.threads,
    required this.now,
    required this.onTap,
  });

  final RegistryProject project;
  final List<ProjectThread> threads;
  final DateTime now;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final waiting = threads.where((o) => o.thread.waiting).length;
    final busy = threads.where((o) => o.thread.busy).length;
    final line = threads.isEmpty
        ? '还没有对话'
        : [
            '${threads.length} 个对话',
            if (waiting > 0) '$waiting 个等你',
            if (busy > 0) '$busy 个在做',
            '最近 ${agentAgo(threads.first.thread.updatedAt, now)}',
          ].join(' · ');
    final active = waiting > 0 || busy > 0;
    return Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.row),
        side: BorderSide(
            color: active ? PbColors.amberTintBorder : PbColors.hairline),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(14, 14, 10, 14),
          child: Row(
            children: [
              const Icon(Icons.folder_outlined,
                  size: 22, color: PbColors.text2),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(project.label,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text,
                            fontSize: 15,
                            fontWeight: FontWeight.w600)),
                    const SizedBox(height: 3),
                    Row(
                      children: [
                        if (busy > 0) ...[
                          const PulseDot(key: ValueKey('project-running-dot')),
                          const SizedBox(width: 6),
                        ],
                        Expanded(
                          child: Text(line,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                  color:
                                      active ? PbColors.amber : PbColors.text3,
                                  fontSize: 12.5)),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
              const Icon(Icons.chevron_right, color: PbColors.text3),
            ],
          ),
        ),
      ),
    );
  }
}

/// One project on the phone: its conversations, newest first, and the box
/// that starts another.
class PhoneProjectScreen extends StatefulWidget {
  const PhoneProjectScreen({
    super.key,
    required this.api,
    required this.project,
    required this.hosts,
    this.longPoll = true,
  });

  final ProjectsApi api;
  final RegistryProject project;
  final List<ProjectHostState> hosts;
  final bool longPoll;

  @override
  State<PhoneProjectScreen> createState() => _PhoneProjectScreenState();
}

class _PhoneProjectScreenState extends State<PhoneProjectScreen> {
  final _input = TextEditingController();
  final _files = AgentAttachments();
  String _mode = agentModes.first;
  bool _starting = false;
  String? _preparing;

  /// The host picked in 运行在; null leaves it to rwc (the one with
  /// the most Claude quota left).
  String? _onHost;

  RegistryProject get _p => widget.project;

  /// 运行在, as a sheet: 自动, then every host with its quota, the ones that
  /// cannot take the conversation greyed with why.
  Future<void> _pickHost() async {
    final now = DateTime.now();
    final options = hostOptions(_p, widget.hosts);
    final auto = options.where((o) => o.why == null).firstOrNull;
    final picked = await showModalBottomSheet<String>(
      context: context,
      backgroundColor: PbColors.surface,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            const Padding(
              padding: EdgeInsets.fromLTRB(20, 0, 20, 8),
              child: Text('在哪台主机上运行',
                  style: TextStyle(
                      color: PbColors.text,
                      fontSize: 16,
                      fontWeight: FontWeight.w600)),
            ),
            ListTile(
              key: const ValueKey('phone-run-on-auto'),
              title: const Text('自动'),
              subtitle: Text(auto == null
                  ? 'Claude 限额剩得最多的主机'
                  : '现在是 ${auto.host.host.name}，限额剩得最多'),
              trailing: _onHost == null
                  ? const Icon(Icons.check, color: PbColors.amber)
                  : null,
              onTap: () => Navigator.of(context).pop(''),
            ),
            const Divider(height: 1),
            for (final o in options)
              ListTile(
                key: ValueKey('phone-run-on-${o.host.host.name}'),
                enabled: o.why == null,
                title: Text(o.host.host.name),
                subtitle: Text(
                  o.why ?? quotaLine(o.host.info?.quota, now),
                  style: TextStyle(
                      color: o.why == null ? PbColors.text3 : PbColors.coral),
                ),
                trailing: _onHost == o.host.host.name
                    ? const Icon(Icons.check, color: PbColors.amber)
                    : null,
                onTap: () => Navigator.of(context).pop(o.host.host.name),
              ),
          ],
        ),
      ),
    );
    if (picked == null || !mounted) return;
    setState(() => _onHost = picked.isEmpty ? null : picked);
  }

  @override
  void dispose() {
    _input.dispose();
    _files.dispose();
    super.dispose();
  }

  Future<void> _reload() async {
    await Future.wait([for (final h in widget.hosts) h.load(widget.api)]);
    if (mounted) setState(() {});
  }

  Future<void> _openThread(ProjectThread o) async {
    await Navigator.of(context).push(_threadRoute(o));
    await _reload();
  }

  MaterialPageRoute<void> _threadRoute(ProjectThread o) => MaterialPageRoute(
        builder: (context) => AgentThreadScreen(
          key: ValueKey('thread-${o.host.host.name}-${o.thread.id}'),
          store: threadStore(widget.api, widget.hosts, o),
          threadId: o.thread.id,
          initial: o.thread,
          hostName: o.host.host.name,
          longPoll: widget.longPoll,
          hostChoices: moveChoices(widget.hosts, DateTime.now()),
          // Its quota ran out there: carry on where it went.
          onMoved: (host, thread) async {
            final moved =
                await findMovedThread(widget.api, widget.hosts, host, thread);
            if (moved != null && context.mounted) {
              unawaited(
                  Navigator.of(context).pushReplacement(_threadRoute(moved)));
            }
          },
        ),
      );

  Future<void> _start() async {
    final text = _input.text.trim();
    final files = _files.files;
    if ((text.isEmpty && files.isEmpty) || _starting) return;
    if (_onHost == null && projectPick(_p, widget.hosts) == null) {
      ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(projectNoHost(_p, widget.hosts))));
      return;
    }
    setState(() => _starting = true);
    try {
      final o = await startProjectConversation(
        widget.api,
        _p,
        widget.hosts,
        text: text,
        mode: _mode,
        files: files,
        preparing: (note) => setState(() => _preparing = note),
        onHost: _onHost,
      );
      if (o == null || !mounted) return;
      _input.clear();
      _files.clear();
      setState(() {
        _starting = false;
        _preparing = null;
      });
      await _openThread(o);
    } on AgentsException catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(e.message)));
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
    final threads = projectThreads(_p, widget.hosts);
    final pick = projectPick(_p, widget.hosts);
    final now = DateTime.now();
    final on = _onHost;
    final chosen = on == null
        ? null
        : hostOptions(_p, widget.hosts)
            .where((o) => o.host.host.name == on)
            .firstOrNull;
    // 运行在: tap to pick the host by hand.
    final runOn = on == null
        ? '运行在：自动 · ${pick?.host.name} · ${quotaLine(pick?.info?.quota, now)}'
        : chosen == null
            ? '运行在：$on · 不在主机互联里了'
            : chosen.why != null
                ? '运行在：$on · 现在接不了：${chosen.why}'
                : '运行在：$on · ${quotaLine(chosen.host.info?.quota, now)}';
    final problem = _preparing == null &&
        (on == null ? pick == null : chosen?.why != null || chosen == null);
    final note = _preparing ??
        (on == null && pick == null
            ? '${projectNoHost(_p, widget.hosts)}设备、登录和限额在电脑上 rwc 左边的「设备」里。'
            : runOn);
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: Text(_p.label, maxLines: 1, overflow: TextOverflow.ellipsis),
        actions: [
          IconButton(
              tooltip: '刷新',
              onPressed: _reload,
              icon: const Icon(Icons.refresh)),
        ],
      ),
      body: SafeArea(
        top: false,
        child: Column(
          children: [
            Expanded(
              child: RefreshIndicator(
                onRefresh: _reload,
                child: ListView(
                  keyboardDismissBehavior:
                      ScrollViewKeyboardDismissBehavior.onDrag,
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
                  children: [
                    if (threads.isEmpty)
                      const Padding(
                        padding: EdgeInsets.symmetric(vertical: 32),
                        child: Text('还没有对话。在下面告诉 Claude 要在这个项目里做什么。',
                            textAlign: TextAlign.center,
                            style:
                                TextStyle(color: PbColors.text3, height: 1.5)),
                      ),
                    for (final o in threads)
                      Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: _ConversationRow(
                          key: ValueKey('phone-thread-${o.thread.id}'),
                          item: o,
                          now: now,
                          onTap: () => _openThread(o),
                        ),
                      ),
                  ],
                ),
              ),
            ),
            AgentComposer(
              controller: _input,
              files: _files,
              sending: _starting,
              busy: false,
              mode: _mode,
              onMode: (m) => setState(() => _mode = m),
              onSend: _start,
              onInterrupt: () {},
              hint: '要 Claude 在「${_p.label}」里做什么？',
            ),
            InkWell(
              key: const ValueKey('phone-run-on'),
              onTap: _preparing == null && !_starting ? _pickHost : null,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(24, 4, 24, 10),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(note,
                          key: const ValueKey('phone-project-note'),
                          maxLines: 3,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                              color: problem ? PbColors.coral : PbColors.text3,
                              fontSize: 12)),
                    ),
                    if (_preparing == null)
                      const Icon(Icons.unfold_more,
                          size: 16, color: PbColors.text3),
                  ],
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _ConversationRow extends StatelessWidget {
  const _ConversationRow({
    super.key,
    required this.item,
    required this.now,
    required this.onTap,
  });

  final ProjectThread item;
  final DateTime now;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final t = item.thread;
    final color = t.waiting
        ? PbColors.amber
        : t.busy
            ? PbColors.cyan
            : t.status == 'error'
                ? PbColors.coral
                : PbColors.text3;
    final detail = t.waiting && t.pending.isNotEmpty
        ? (t.pending.first.isQuestion
            ? '它问你：${t.pending.first.summary}'
            : '要你批准：${t.pending.first.tool} ${t.pending.first.summary}')
        : t.error.isNotEmpty
            ? t.error
            : t.lastText;
    return Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.row),
        side: BorderSide(
            color: t.waiting ? PbColors.amberTintBorder : PbColors.hairline),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(t.title.isEmpty ? '（没有标题）' : t.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text,
                            fontSize: 15,
                            fontWeight: FontWeight.w600)),
                  ),
                  const SizedBox(width: 8),
                  Text(agentStatusLabel(t.status),
                      style: TextStyle(
                          color: color,
                          fontSize: 12,
                          fontWeight: FontWeight.w600)),
                ],
              ),
              const SizedBox(height: 3),
              Text(
                  '${item.host.host.name}${t.offline ? '（离线）' : ''} · ${agentAgo(t.updatedAt, now)}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(color: PbColors.text3, fontSize: 12)),
              if (detail.isNotEmpty) ...[
                const SizedBox(height: 6),
                Text(detail,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                        color: t.waiting
                            ? PbColors.amber
                            : t.error.isNotEmpty
                                ? PbColors.coral
                                : PbColors.text2,
                        fontSize: 13,
                        height: 1.35)),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
