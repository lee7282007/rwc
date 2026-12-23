import 'dart:async';

import 'package:flutter/material.dart';

import '../models/memo.dart';
import '../services/connection_service.dart';
import '../services/memo_client.dart';
import '../agents/agent_section.dart';
import '../theme/pb_theme.dart';
import 'memo_screen.dart';

/// The label and colour of an item's state, from the owner's side.
(String, Color) memoStateLabel(Memo m) => switch (m.status) {
      MemoStatus.waiting => ('等你决定', PbColors.amber),
      MemoStatus.doing => (m.replied ? '在做 · 你已回复' : '在做', PbColors.cyan),
      MemoStatus.todo => ('还没人领', PbColors.text4),
      MemoStatus.done => (m.isAccepted ? '已验收' : '做完了', PbColors.green),
    };

/// The paired node's memo, or null before pairing.
Future<MemoStore?> pairedMemoStore() async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) return null;
  return MemoClient(url, deviceId: await conn.getDeviceId());
}

void _say(BuildContext context, String text) {
  ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(content: Text(text)));
}

/// 工作: the home tab — the 项目 and their conversations, as on the desktop.
///
/// The computers' AI tools work in those conversations now. What is left of
/// the memo here is their questions: while one waits on the owner, a line
/// under the title says so and leads to it.
class WorkScreen extends StatefulWidget {
  /// Injectable for tests; defaults to the paired node.
  final MemoStore? store;

  /// Off in tests: the 项目 fetch once.
  final bool longPoll;

  const WorkScreen({super.key, this.store, this.longPoll = true});

  @override
  State<WorkScreen> createState() => _WorkScreenState();
}

class _WorkScreenState extends State<WorkScreen> with WidgetsBindingObserver {
  MemoStore? _store;

  /// The questions waiting on the owner, newest first.
  List<Memo> _waiting = const [];
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _init();
  }

  Future<void> _init() async {
    _store = widget.store ?? await pairedMemoStore();
    await _refresh();
    if (!mounted) return;
    _poll = Timer.periodic(const Duration(seconds: 30), (_) => _refresh());
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_refresh());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _poll?.cancel();
    super.dispose();
  }

  Future<void> _refresh() async {
    final store = _store;
    if (store == null) return;
    try {
      final memos = await store.list();
      if (!mounted) return;
      setState(() => _waiting = [
            for (final m in memos)
              if (m.isWaiting) m
          ]..sort((a, b) => b.lastActivity.compareTo(a.lastActivity)));
    } catch (_) {
      // The memo plugin off, or the node out of reach: no questions to show.
    }
  }

  /// One question opens itself; several open the list, waiting ones first.
  Future<void> _openWaiting() async {
    final store = _store;
    if (store == null || _waiting.isEmpty) return;
    final Widget page = _waiting.length == 1
        ? MemoTaskScreen(
            store: store, memoId: _waiting.first.id, initial: _waiting.first)
        : MemoScreen(store: store, title: '等你决定', showBack: true);
    await Navigator.of(context).push(MaterialPageRoute(builder: (_) => page));
    await _refresh();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: SafeArea(
        bottom: false,
        child: RefreshIndicator(
          onRefresh: _refresh,
          child: ListView(
            physics: const AlwaysScrollableScrollPhysics(),
            padding: const EdgeInsets.fromLTRB(12, 0, 12, 118),
            children: [
              _WorkHeader(waiting: _waiting.length, onWaiting: _openWaiting),
              AgentThreadsSection(longPoll: widget.longPoll),
            ],
          ),
        ),
      ),
    );
  }
}

class _WorkHeader extends StatelessWidget {
  const _WorkHeader({required this.waiting, required this.onWaiting});

  final int waiting;
  final VoidCallback onWaiting;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(8, 16, 0, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text('工作',
              style: TextStyle(
                  color: PbColors.text,
                  fontSize: 30,
                  height: 36 / 30,
                  fontWeight: FontWeight.w700)),
          // Only while a computer's AI waits on an answer.
          if (waiting > 0) ...[
            const SizedBox(height: 4),
            InkWell(
              onTap: onWaiting,
              borderRadius: BorderRadius.circular(8),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 4),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text('$waiting 条等你决定',
                        style: const TextStyle(
                            color: PbColors.amber, fontSize: 13)),
                    const Icon(Icons.chevron_right_rounded,
                        size: 18, color: PbColors.amber),
                  ],
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class _StateChip extends StatelessWidget {
  const _StateChip(this.label, this.color);
  final String label;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8),
      height: 20,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Text(label,
          style: TextStyle(
              color: color, fontSize: 12, fontWeight: FontWeight.w600)),
    );
  }
}

class _QuestionCard extends StatelessWidget {
  const _QuestionCard({
    required this.question,
    required this.time,
    required this.enabled,
    required this.onPick,
  });

  final MemoQuestion question;
  final DateTime time;
  final bool enabled;
  final ValueChanged<String> onPick;

  @override
  Widget build(BuildContext context) {
    return Align(
      alignment: Alignment.centerLeft,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 300),
        child: Container(
          padding: const EdgeInsets.fromLTRB(13, 12, 13, 12),
          decoration: BoxDecoration(
            color: PbColors.amber.withValues(alpha: 0.10),
            borderRadius: const BorderRadius.only(
              topLeft: Radius.circular(4),
              topRight: Radius.circular(18),
              bottomLeft: Radius.circular(18),
              bottomRight: Radius.circular(18),
            ),
            border: Border.all(color: PbColors.amber.withValues(alpha: 0.30)),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  const Icon(Icons.help_outline_rounded,
                      size: 14, color: PbColors.amber),
                  const SizedBox(width: 6),
                  Text('问你 · ${memoTimeLabel(time)}',
                      style: const TextStyle(
                          color: PbColors.amber,
                          fontSize: 12,
                          fontWeight: FontWeight.w600)),
                ],
              ),
              const SizedBox(height: 8),
              SelectableText(question.text,
                  style: const TextStyle(
                      color: PbColors.text, fontSize: 15, height: 22 / 15)),
              if (question.options.isNotEmpty) ...[
                const SizedBox(height: 10),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final o in question.options)
                      OutlinedButton(
                        onPressed: enabled ? () => onPick(o) : null,
                        style: OutlinedButton.styleFrom(
                          foregroundColor: PbColors.amber,
                          backgroundColor: PbColors.surface,
                          side: BorderSide(
                              color: PbColors.amber.withValues(alpha: 0.40)),
                          minimumSize: const Size(64, 40),
                          shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12)),
                        ),
                        child: Text(o),
                      ),
                  ],
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// One item in full: where it stands, what came of it, every note in order,
/// and — once done — looking it over, or sending it back.
class MemoTaskScreen extends StatefulWidget {
  const MemoTaskScreen(
      {super.key, required this.store, required this.memoId, this.initial});

  final MemoStore store;
  final int memoId;
  final Memo? initial;

  @override
  State<MemoTaskScreen> createState() => _MemoTaskScreenState();
}

class _MemoTaskScreenState extends State<MemoTaskScreen> {
  late Memo? _memo = widget.initial;
  bool _busy = false;
  final _note = TextEditingController();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _note.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final m = await widget.store.get(widget.memoId);
      if (mounted) setState(() => _memo = m);
    } catch (_) {
      if (mounted) _say(context, '存储节点暂时连不上');
    }
  }

  Future<void> _run(Future<void> Function() action, String failure) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await action();
    } catch (_) {
      if (mounted) _say(context, failure);
    }
    if (mounted) setState(() => _busy = false);
    await _load();
  }

  Future<void> _reopen(Memo m) async {
    final controller = TextEditingController();
    final reason = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('没做好，重开'),
        content: TextField(
          controller: controller,
          autofocus: true,
          minLines: 2,
          maxLines: 5,
          decoration: InputDecoration(
              hintText: m.claimedBy.isEmpty
                  ? '哪里没做好？'
                  : '哪里没做好？${m.claimedBy} 下一轮来看时会读到'),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(ctx).pop(),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.of(ctx).pop(controller.text.trim()),
              child: const Text('退回')),
        ],
      ),
    );
    if (reason == null || reason.isEmpty) return;
    await _run(() => widget.store.reopen(m.id, reason), '没有退回，存储节点暂时连不上');
    if (mounted) {
      _say(context, m.claimedBy.isEmpty ? '已重开' : '已退回给 ${m.claimedBy}');
    }
  }

  Future<void> _delete(Memo m) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('删除这条？'),
        content: const Text('它和它的记录都会删掉，找不回来。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(ctx).pop(false),
              child: const Text('取消')),
          FilledButton(
              style: FilledButton.styleFrom(backgroundColor: PbColors.coral),
              onPressed: () => Navigator.of(ctx).pop(true),
              child: const Text('删除')),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.store.delete(m.id);
      if (mounted) Navigator.of(context).pop();
    } catch (_) {
      if (mounted) _say(context, '没有删掉，存储节点暂时连不上');
    }
  }

  Future<void> _addNote(Memo m) async {
    final text = _note.text.trim();
    if (text.isEmpty) return;
    await _run(() async {
      await widget.store.addLog(m.id, text);
      _note.clear();
    }, '没有保存，存储节点暂时连不上');
  }

  /// What came of it: the last word of whoever did it.
  MemoLog? _result(Memo m) {
    if (!m.isDone || m.logs.isEmpty) return null;
    for (final l in m.logs.reversed) {
      if (m.claimedBy.isEmpty || l.author == m.claimedBy) return l;
    }
    return null;
  }

  String _meta(Memo m) {
    final parts = <String>[
      m.byAgent ? '${m.createdBy} 记的' : '你记的',
      if (m.assignee.isNotEmpty) '指派给 ${m.assignee}',
      if (m.claimedBy.isNotEmpty && !m.isDone) '${m.claimedBy} 在做',
      if (m.isDone && m.claimedBy.isNotEmpty) '${m.claimedBy} 做完',
      if (m.isDone) memoTimeLabel(m.doneAt ?? m.updatedAt),
    ];
    return parts.join(' · ');
  }

  @override
  Widget build(BuildContext context) {
    final m = _memo;
    return Scaffold(
      body: SafeArea(
        child: m == null
            ? const Center(child: CircularProgressIndicator())
            : _body(m),
      ),
    );
  }

  Widget _body(Memo m) {
    final (label, color) = memoStateLabel(m);
    final result = _result(m);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(4, 4, 4, 0),
          child: Row(
            children: [
              const BackButton(color: PbColors.text),
              const Expanded(
                child: Text('一条活',
                    style: TextStyle(color: PbColors.text2, fontSize: 15)),
              ),
              PopupMenuButton<String>(
                tooltip: '更多',
                icon:
                    const Icon(Icons.more_horiz_rounded, color: PbColors.text2),
                onSelected: (v) {
                  if (v == 'done') {
                    _run(() => widget.store.setStatus(m.id, MemoStatus.done),
                        '没有保存，存储节点暂时连不上');
                  } else if (v == 'delete') {
                    _delete(m);
                  }
                },
                itemBuilder: (_) => [
                  if (!m.isDone)
                    const PopupMenuItem(value: 'done', child: Text('标为完成')),
                  const PopupMenuItem(value: 'delete', child: Text('删除')),
                ],
              ),
            ],
          ),
        ),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(20, 4, 20, 16),
            children: [
              Align(
                alignment: Alignment.centerLeft,
                child: _StateChip(label, color),
              ),
              const SizedBox(height: 10),
              SelectableText(m.text,
                  style: const TextStyle(
                      color: PbColors.text,
                      fontSize: 22,
                      height: 30 / 22,
                      fontWeight: FontWeight.w700)),
              const SizedBox(height: 8),
              Text(_meta(m),
                  style: const TextStyle(
                      color: PbColors.text2, fontSize: 13, height: 19 / 13)),
              if (m.isWaiting && m.question != null) ...[
                const SizedBox(height: 16),
                _QuestionCard(
                  question: m.question!,
                  time: m.lastActivity,
                  enabled: !_busy,
                  onPick: (answer) => _run(
                      () => widget.store.addLog(m.id, answer),
                      '没有发出去，存储节点暂时连不上'),
                ),
              ],
              if (result != null) ...[
                const SizedBox(height: 18),
                Container(
                  padding: const EdgeInsets.fromLTRB(16, 14, 16, 14),
                  decoration: BoxDecoration(
                    color: PbColors.surface,
                    borderRadius: BorderRadius.circular(PbRadii.statusCard),
                    border: Border.all(
                        color: PbColors.green.withValues(alpha: 0.25)),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      const Text('结果',
                          style: TextStyle(
                              color: PbColors.green,
                              fontSize: 12,
                              fontWeight: FontWeight.w600)),
                      const SizedBox(height: 6),
                      SelectableText(result.text,
                          style: const TextStyle(
                              color: PbColors.text,
                              fontSize: 15,
                              height: 22 / 15)),
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 22),
              Text(m.logs.isEmpty ? '记录' : '记录 · ${m.logs.length} 条',
                  style: const TextStyle(
                      color: PbColors.text2,
                      fontSize: 13,
                      fontWeight: FontWeight.w600)),
              const SizedBox(height: 12),
              if (m.logs.isEmpty)
                const Text('还没有记录',
                    style: TextStyle(color: PbColors.text3, fontSize: 13)),
              for (var i = 0; i < m.logs.length; i++)
                _TimelineEntry(
                  log: m.logs[i],
                  last: i == m.logs.length - 1,
                  finished: m.isDone && i == m.logs.length - 1,
                ),
            ],
          ),
        ),
        _bottom(m),
      ],
    );
  }

  Widget _bottom(Memo m) {
    if (m.isDone && !m.isAccepted) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(16, 10, 16, 12),
        child: Row(
          children: [
            Expanded(
              child: OutlinedButton(
                onPressed: _busy ? null : () => _reopen(m),
                style: OutlinedButton.styleFrom(minimumSize: const Size(0, 48)),
                child: const Text('没做好，重开'),
              ),
            ),
            const SizedBox(width: 10),
            Expanded(
              child: FilledButton(
                onPressed: _busy
                    ? null
                    : () =>
                        _run(() => widget.store.accept(m.id), '没有保存，存储节点暂时连不上'),
                style: FilledButton.styleFrom(minimumSize: const Size(0, 48)),
                child: const Text('验收，收起'),
              ),
            ),
          ],
        ),
      );
    }
    if (m.isAccepted) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(20, 10, 20, 14),
        child: Row(
          children: [
            Expanded(
              child: Text('已验收 · ${memoTimeLabel(m.acceptedAt!)}',
                  style: const TextStyle(color: PbColors.text3, fontSize: 13)),
            ),
            TextButton(
              onPressed: _busy ? null : () => _reopen(m),
              child: const Text('还是不对，重开'),
            ),
          ],
        ),
      );
    }
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 8, 12, 10),
      child: TextField(
        controller: _note,
        enabled: !_busy,
        minLines: 1,
        maxLines: 4,
        style: const TextStyle(color: PbColors.text),
        decoration: InputDecoration(
          hintText: m.isWaiting ? '回复它…' : '记一笔、给它留句话…',
          suffixIcon: IconButton(
            tooltip: '记下',
            icon: const Icon(Icons.send_rounded),
            onPressed: () => _addNote(m),
          ),
        ),
        onSubmitted: (_) => _addNote(m),
      ),
    );
  }
}

class _TimelineEntry extends StatelessWidget {
  const _TimelineEntry(
      {required this.log, required this.last, required this.finished});
  final MemoLog log;
  final bool last;
  final bool finished;

  @override
  Widget build(BuildContext context) {
    final dot = finished
        ? PbColors.green
        : log.byOwner
            ? PbColors.amber
            : PbColors.cyan;
    return IntrinsicHeight(
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          SizedBox(
            width: 12,
            child: Column(
              children: [
                const SizedBox(height: 5),
                Container(
                  width: 10,
                  height: 10,
                  decoration: BoxDecoration(color: dot, shape: BoxShape.circle),
                ),
                if (!last)
                  Expanded(
                    child: Container(width: 2, color: PbColors.surface2),
                  ),
              ],
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Padding(
              padding: EdgeInsets.only(bottom: last ? 0 : 16),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                      '${memoTimeLabel(log.createdAt)} · ${log.byOwner ? '你' : log.author}',
                      style:
                          const TextStyle(color: PbColors.text3, fontSize: 12)),
                  const SizedBox(height: 3),
                  SelectableText(log.text,
                      style: const TextStyle(
                          color: PbColors.text, fontSize: 14, height: 21 / 14)),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}
