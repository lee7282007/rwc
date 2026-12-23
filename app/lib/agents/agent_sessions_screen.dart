import 'dart:async';

import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'agent_client.dart';
import 'agent_models.dart';
import 'agent_thread_screen.dart';

/// A conversation the computer's Claude Code had outside rwc — in the
/// Claude desktop app, in a terminal — as one row of a list.
class AgentSessionRow extends StatelessWidget {
  const AgentSessionRow(
      {super.key,
      required this.session,
      required this.hostName,
      required this.now,
      required this.onTap});

  final AgentDiskSession session;
  final String hostName;
  final DateTime now;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final s = session;
    return Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.row),
        side: const BorderSide(color: PbColors.hairline),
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
                    child: Text(s.title.isEmpty ? '（没有标题）' : s.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text,
                            fontSize: 15,
                            fontWeight: FontWeight.w600)),
                  ),
                  const SizedBox(width: 8),
                  Text(s.active ? '进行中' : agentSourceLabel(s.source),
                      style: TextStyle(
                          color: s.active ? PbColors.cyan : PbColors.text3,
                          fontSize: 12,
                          fontWeight: FontWeight.w600)),
                ],
              ),
              const SizedBox(height: 3),
              Row(
                children: [
                  if (hostName.isNotEmpty) ...[
                    const Icon(Icons.computer_rounded,
                        size: 13, color: PbColors.text3),
                    const SizedBox(width: 4),
                  ],
                  Expanded(
                    child: Text(
                        [
                          if (hostName.isNotEmpty) hostName,
                          s.projectName,
                          if (s.active) agentSourceLabel(s.source),
                          agentAgo(s.updatedAt, now),
                        ].join(' · '),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text3, fontSize: 12)),
                  ),
                ],
              ),
              if (s.lastText.isNotEmpty) ...[
                const SizedBox(height: 6),
                Text(s.lastText,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                        color: PbColors.text2, fontSize: 13, height: 1.35)),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Every conversation the computer's Claude Code had outside rwc in the
/// last month, newest first. What scripts and other apps ran stays folded
/// away until asked for.
class AgentSessionsScreen extends StatefulWidget {
  const AgentSessionsScreen(
      {super.key, required this.store, this.host, this.longPoll = true});

  final AgentsStore store;
  final AgentHost? host;
  final bool longPoll;

  @override
  State<AgentSessionsScreen> createState() => _AgentSessionsScreenState();
}

class _AgentSessionsScreenState extends State<AgentSessionsScreen> {
  List<AgentDiskSession>? _sessions;
  String? _problem;
  bool _showOthers = false;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final ss = await widget.store.sessions();
      if (!mounted) return;
      setState(() {
        _sessions = ss;
        _problem = null;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _problem = agentsErrorText(e));
    }
  }

  Future<void> _open(AgentDiskSession s) async {
    await openAgentSession(context,
        store: widget.store,
        session: s,
        host: widget.host,
        longPoll: widget.longPoll);
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final all = _sessions ?? const <AgentDiskSession>[];
    final others = all.where((s) => !s.byHand).length;
    final shown =
        _showOthers ? all : all.where((s) => s.byHand).toList(growable: false);
    final now = DateTime.now();
    final hostName = widget.host?.name ?? '';
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        backgroundColor: PbColors.bg,
        foregroundColor: PbColors.text,
        title: const Text('桌面端和终端里的对话', style: TextStyle(fontSize: 16)),
      ),
      body: RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 24),
          children: [
            const Padding(
              padding: EdgeInsets.fromLTRB(4, 0, 4, 10),
              child: Text(
                '这台电脑上的 Claude Code 在 rwc 之外的对话，比如 Claude 桌面端和终端里的，最近一个月。点开可以看记录，也可以在手机上接着做。',
                style: TextStyle(
                    color: PbColors.text3, fontSize: 12.5, height: 1.4),
              ),
            ),
            if (_problem case final p?)
              Padding(
                padding: const EdgeInsets.fromLTRB(4, 0, 4, 10),
                child: Text(p,
                    style:
                        const TextStyle(color: PbColors.coral, fontSize: 12.5)),
              ),
            if (_sessions != null && shown.isEmpty)
              const Padding(
                padding: EdgeInsets.fromLTRB(4, 8, 4, 8),
                child: Text('没有找到。',
                    style: TextStyle(color: PbColors.text3, fontSize: 13)),
              ),
            for (final s in shown)
              Padding(
                padding: const EdgeInsets.only(bottom: 8),
                child: AgentSessionRow(
                    session: s,
                    hostName: hostName,
                    now: now,
                    onTap: () => _open(s)),
              ),
            if (others > 0)
              TextButton(
                key: const ValueKey('agent-sessions-others'),
                onPressed: () => setState(() => _showOthers = !_showOthers),
                child: Text(
                    _showOthers ? '只看桌面端和终端的' : '还有 $others 个是脚本或其他程序开的，也显示'),
              ),
          ],
        ),
      ),
    );
  }
}

/// Opens a conversation started outside rwc. Returns once the owner
/// leaves it, or the thread it was carried on as.
Future<void> openAgentSession(BuildContext context,
    {required AgentsStore store,
    required AgentDiskSession session,
    AgentHost? host,
    bool longPoll = true}) {
  return Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => AgentSessionScreen(
          store: store, session: session, host: host, longPoll: longPoll)));
}

/// A conversation started outside rwc: its recent history, kept up to
/// date while it goes on where it was started, and a way to carry it on
/// from the phone.
class AgentSessionScreen extends StatefulWidget {
  const AgentSessionScreen({
    super.key,
    required this.store,
    required this.session,
    this.host,
    this.longPoll = true,
  });

  final AgentsStore store;
  final AgentDiskSession session;
  final AgentHost? host;
  final bool longPoll;

  @override
  State<AgentSessionScreen> createState() => _AgentSessionScreenState();
}

class _AgentSessionScreenState extends State<AgentSessionScreen>
    with WidgetsBindingObserver {
  late AgentDiskSession _session = widget.session;
  List<AgentEvent> _events = const [];
  bool _loaded = false;
  String? _problem;
  bool _continuing = false;
  bool _disposed = false;
  int _generation = 0;
  final _scroll = ScrollController();

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_start());
  }

  Future<void> _start() async {
    await _fetch(wait: 0);
    if (widget.longPoll) unawaited(_poll(++_generation));
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && widget.longPoll) {
      unawaited(_poll(++_generation));
    }
  }

  @override
  void dispose() {
    _disposed = true;
    WidgetsBinding.instance.removeObserver(this);
    _scroll.dispose();
    super.dispose();
  }

  Future<bool> _fetch({required int wait}) async {
    try {
      final v = await widget.store.session(widget.session.id,
          since: _loaded ? _session.size : -1, wait: wait);
      if (_disposed) return false;
      final atBottom = !_scroll.hasClients ||
          _scroll.position.maxScrollExtent - _scroll.offset < 80;
      setState(() {
        _session = v.session;
        _events = v.events;
        _loaded = true;
        _problem = null;
      });
      if (atBottom) {
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (_scroll.hasClients) {
            _scroll.jumpTo(_scroll.position.maxScrollExtent);
          }
        });
      }
      return true;
    } catch (e) {
      if (_disposed) return false;
      setState(() => _problem = agentsErrorText(e));
      return false;
    }
  }

  Future<void> _poll(int gen) async {
    while (!_disposed && gen == _generation) {
      final ok = await _fetch(wait: 25);
      if (!ok) await Future<void>.delayed(const Duration(seconds: 5));
    }
  }

  Future<void> _continue() async {
    final host = widget.host;
    if (host != null && !host.canStart) {
      ScaffoldMessenger.of(context).showSnackBar(const SnackBar(
          content: Text('这台电脑还没允许手机控制 AI：在这台电脑的 rwc 设置里打开「允许手机控制 AI」。')));
      return;
    }
    if (_continuing) return;
    setState(() => _continuing = true);
    try {
      AgentThread t;
      try {
        t = await widget.store.continueSession(_session.id);
      } on AgentsException catch (e) {
        if (e.code != 'active_elsewhere' || !mounted) rethrow;
        // Not busy while the owner decides.
        setState(() => _continuing = false);
        final go = await _confirmActive(e.message);
        if (go != true || _disposed) return;
        setState(() => _continuing = true);
        t = await widget.store.continueSession(_session.id, force: true);
      }
      if (!mounted) return;
      await Navigator.of(context).pushReplacement(MaterialPageRoute(
          builder: (_) => AgentThreadScreen(
              store: widget.store,
              threadId: t.id,
              initial: t,
              hostName: host?.name ?? '',
              longPoll: widget.longPoll)));
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    } finally {
      if (!_disposed) setState(() => _continuing = false);
    }
  }

  Future<bool?> _confirmActive(String why) => showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          backgroundColor: PbColors.surface,
          title: const Text('它可能还开着', style: TextStyle(color: PbColors.text)),
          content: Text('$why。最好先在电脑上关掉它，再在手机上接着做。',
              style: const TextStyle(color: PbColors.text2, height: 1.4)),
          actions: [
            TextButton(
                onPressed: () => Navigator.pop(ctx, false),
                child: const Text('先不了')),
            TextButton(
                key: const ValueKey('agent-continue-anyway'),
                onPressed: () => Navigator.pop(ctx, true),
                child: const Text('仍然接着做')),
          ],
        ),
      );

  @override
  Widget build(BuildContext context) {
    final s = _session;
    final items = groupAgentWork(agentItems(_events, const AgentPartial()));
    final hostName = widget.host?.name ?? '';
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        backgroundColor: PbColors.bg,
        foregroundColor: PbColors.text,
        titleSpacing: 0,
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(s.title.isEmpty ? '对话' : s.title,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontSize: 16)),
            Text(
                [
                  if (hostName.isNotEmpty) hostName,
                  s.projectName,
                  agentSourceLabel(s.source),
                ].join(' · '),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontSize: 12, color: PbColors.text3)),
          ],
        ),
      ),
      body: SafeArea(
        child: Column(
          children: [
            if (_problem case final p?)
              _Banner(text: p, color: PbColors.coral)
            else if (s.active)
              _Banner(
                  text:
                      '${agentSourceLabel(s.source)}里可能还开着这个对话，这里会跟着更新。要在手机上接着做，最好先在电脑上关掉它。',
                  color: PbColors.cyan),
            Expanded(
              child: !_loaded && _problem == null
                  ? const Center(child: CircularProgressIndicator())
                  : SelectionArea(
                      child: ListView.builder(
                      controller: _scroll,
                      padding: const EdgeInsets.fromLTRB(12, 12, 12, 12),
                      itemCount: items.length + 1,
                      itemBuilder: (_, i) => i == 0
                          ? const Padding(
                              padding: EdgeInsets.only(bottom: 10),
                              child: Text('只显示最近的记录',
                                  textAlign: TextAlign.center,
                                  style: TextStyle(
                                      color: PbColors.text3, fontSize: 12)),
                            )
                          : AgentItemView(item: items[i - 1]),
                    )),
            ),
            Container(
              width: double.infinity,
              padding: const EdgeInsets.fromLTRB(12, 8, 12, 10),
              decoration: const BoxDecoration(
                color: PbColors.surface,
                border: Border(top: BorderSide(color: PbColors.hairline)),
              ),
              child: FilledButton.icon(
                key: const ValueKey('agent-continue'),
                onPressed: _continuing ? null : _continue,
                icon: _continuing
                    ? const SizedBox(
                        width: 16,
                        height: 16,
                        child: CircularProgressIndicator(strokeWidth: 2))
                    : const Icon(Icons.chat_bubble_outline_rounded, size: 18),
                label: const Text('在手机上接着做'),
                style: FilledButton.styleFrom(
                    backgroundColor: PbColors.amber,
                    foregroundColor: PbColors.onAmber),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _Banner extends StatelessWidget {
  const _Banner({required this.text, required this.color});
  final String text;
  final Color color;

  @override
  Widget build(BuildContext context) => Container(
        width: double.infinity,
        color: PbColors.surface2,
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 7),
        child: Text(text,
            style: TextStyle(color: color, fontSize: 12.5, height: 1.35)),
      );
}
