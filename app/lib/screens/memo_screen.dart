import 'dart:async';

import 'package:flutter/material.dart';
import 'package:intl/intl.dart';

import '../models/memo.dart';
import '../services/connection_service.dart';
import '../services/memo_client.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_phone.dart';

/// "10-29 15:40" today and this year; "2025-10-29" before.
String memoTimeLabel(DateTime t, {DateTime? now}) {
  final local = t.toLocal();
  final n = (now ?? DateTime.now()).toLocal();
  if (local.year != n.year) return DateFormat('yyyy-MM-dd').format(local);
  if (local.month == n.month && local.day == n.day) {
    return '今天 ${DateFormat('HH:mm').format(local)}';
  }
  return DateFormat('MM-dd HH:mm').format(local);
}

/// The line under an item: who it is for, who is on it, who wrote it.
String memoMetaLabel(Memo m, {DateTime? now}) {
  final parts = <String>[];
  if (m.isWaiting && m.claimedBy.isNotEmpty) {
    parts.add('${m.claimedBy} 等你决定');
  } else if (m.status == MemoStatus.doing && m.claimedBy.isNotEmpty) {
    parts.add(m.replied ? '${m.claimedBy} 在做 · 你已回复' : '${m.claimedBy} 在做');
  } else if (m.assignee.isNotEmpty && !m.isDone) {
    parts.add('指派给 ${m.assignee}');
  }
  if (m.isDone) {
    if (m.claimedBy.isNotEmpty) parts.add('${m.claimedBy} 完成');
    parts.add(memoTimeLabel(m.doneAt ?? m.updatedAt, now: now));
  } else {
    if (m.byAgent) parts.add('${m.createdBy} 记');
    parts.add(memoTimeLabel(m.createdAt, now: now));
  }
  if (m.logCount > 0) parts.add('${m.logCount} 条记录');
  return parts.join(' · ');
}

/// 备忘录: what the owner wants done, written here or by an AI tool (Claude
/// Code, Codex) on one of their computers, which can also take an item and
/// say what it did. The node keeps it; this screen reads it every so often.
/// The home tab is 工作 (work_screen.dart); this is its 全部待办 page.
class MemoScreen extends StatefulWidget {
  /// Injectable for tests; defaults to the paired node.
  final MemoStore? store;
  final String title;

  /// Opened from another page: a way back beside the title.
  final bool showBack;
  const MemoScreen(
      {super.key, this.store, this.title = '备忘录', this.showBack = false});

  @override
  State<MemoScreen> createState() => _MemoScreenState();
}

class _MemoScreenState extends State<MemoScreen> with WidgetsBindingObserver {
  MemoStore? _store;
  List<Memo> _memos = const [];
  bool _loading = true;
  String? _problem;
  bool _showAllDone = false;
  Timer? _poll;
  final _input = TextEditingController();
  String _assignee = '';

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _init();
  }

  Future<void> _init() async {
    _store = widget.store;
    if (_store == null) {
      final conn = ConnectionService();
      final url = await conn.getSavedServer();
      if (url != null && url.isNotEmpty) {
        _store = MemoClient(url, deviceId: await conn.getDeviceId());
      }
    }
    await _refresh();
    // AI tools write here too: look again now and then while it is open.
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
    _input.dispose();
    super.dispose();
  }

  Future<void> _refresh() async {
    final store = _store;
    if (store == null) {
      if (mounted) {
        setState(() {
          _loading = false;
          _problem = '还没有连接存储节点';
        });
      }
      return;
    }
    try {
      final memos = await store.list();
      if (!mounted) return;
      setState(() {
        _memos = memos;
        _loading = false;
        _problem = null;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _problem = '存储节点暂时连不上，显示的是上次的内容';
      });
    }
  }

  void _say(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  /// Runs a change on the node, then shows the list as it now is.
  Future<void> _change(Future<void> Function(MemoStore s) action,
      {String failure = '没有保存，存储节点暂时连不上'}) async {
    final store = _store;
    if (store == null) {
      _say('还没有连接存储节点');
      return;
    }
    try {
      await action(store);
    } catch (_) {
      _say(failure);
    }
    await _refresh();
  }

  Future<void> _add() async {
    final text = _input.text.trim();
    if (text.isEmpty) return;
    final assignee = _assignee;
    _input.clear();
    setState(() => _assignee = '');
    await _change((s) => s.create(text, assignee: assignee));
  }

  Future<void> _toggle(Memo m) => _change(
      (s) => s.setStatus(m.id, m.isDone ? MemoStatus.todo : MemoStatus.done));

  /// Names seen in the memo — the computers' AI tools — to assign to.
  List<String> get _knownAgents {
    final names = <String>{};
    for (final m in _memos) {
      for (final n in [m.assignee, m.claimedBy, m.createdBy]) {
        if (n.isNotEmpty && n != memoOwnerAuthor) names.add(n);
      }
    }
    return names.toList()..sort();
  }

  Future<String?> _pickAssignee(String current) async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      backgroundColor: PbColors.surface,
      builder: (ctx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const ListTile(
                title: Text('指派给', style: TextStyle(color: PbColors.text2))),
            ListTile(
              leading: const Icon(Icons.person_outline, color: PbColors.text2),
              title: const Text('不指派（谁都可以做）'),
              trailing: current.isEmpty ? const Icon(Icons.check) : null,
              onTap: () => Navigator.of(ctx).pop(''),
            ),
            for (final name in _knownAgents)
              ListTile(
                leading:
                    const Icon(Icons.smart_toy_outlined, color: PbColors.cyan),
                title: Text(name),
                trailing: current == name ? const Icon(Icons.check) : null,
                onTap: () => Navigator.of(ctx).pop(name),
              ),
            ListTile(
              leading: const Icon(Icons.edit_outlined, color: PbColors.text2),
              title: const Text('其他…'),
              subtitle: const Text('例如「Mac mini · Claude Code」'),
              onTap: () => Navigator.of(ctx).pop('\u0000other'),
            ),
          ],
        ),
      ),
    );
    if (picked != '\u0000other') return picked;
    if (!mounted) return null;
    final controller = TextEditingController(text: current);
    final typed = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('指派给'),
        content: TextField(
          controller: controller,
          autofocus: true,
          decoration:
              const InputDecoration(hintText: '主机 · 工具，例如 Windows · Codex'),
          onSubmitted: (v) => Navigator.of(ctx).pop(v),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(ctx).pop(),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.of(ctx).pop(controller.text),
              child: const Text('好')),
        ],
      ),
    );
    return typed?.trim();
  }

  Future<void> _open(Memo m) async {
    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      backgroundColor: PbColors.surface,
      builder: (ctx) => _MemoDetail(
        memo: m,
        load: () => _store!.get(m.id),
        onToggle: () async {
          Navigator.of(ctx).pop();
          await _toggle(m);
        },
        onAssign: () async {
          final a = await _pickAssignee(m.assignee);
          if (a == null) return;
          if (ctx.mounted) Navigator.of(ctx).pop();
          await _change((s) => s.update(m.id, assignee: a));
        },
        onNote: (text) => _store!.addLog(m.id, text),
        onDelete: () async {
          Navigator.of(ctx).pop();
          await _change((s) => s.delete(m.id));
        },
      ),
    );
    await _refresh();
  }

  @override
  Widget build(BuildContext context) {
    final waiting = _memos.where((m) => m.isWaiting).toList();
    final doing = _memos.where((m) => m.status == MemoStatus.doing).toList();
    final todo = _memos.where((m) => m.status == MemoStatus.todo).toList();
    final done = _memos.where((m) => m.isDone).toList();
    final shownDone = _showAllDone ? done : done.take(10).toList();
    return Scaffold(
      body: SafeArea(
        bottom: false,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (widget.showBack)
              Row(
                children: [
                  const Padding(
                    padding: EdgeInsets.only(left: 4),
                    child: BackButton(color: PbColors.text),
                  ),
                  Expanded(child: PbPhoneHeader(title: widget.title)),
                ],
              )
            else
              PbPhoneHeader(title: widget.title),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
              child: _AddBar(
                controller: _input,
                assignee: _assignee,
                onAssign: () async {
                  final a = await _pickAssignee(_assignee);
                  if (a != null) setState(() => _assignee = a);
                },
                onAdd: _add,
              ),
            ),
            if (_problem case final p?)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 6),
                child: Text(p,
                    style:
                        const TextStyle(color: PbColors.coral, fontSize: 12.5)),
              ),
            Expanded(
              child: RefreshIndicator(
                onRefresh: _refresh,
                child: ListView(
                  physics: const AlwaysScrollableScrollPhysics(),
                  padding: EdgeInsets.fromLTRB(
                      16, 4, 16, widget.showBack ? 24 : 118),
                  children: [
                    if (_loading)
                      const Padding(
                        padding: EdgeInsets.only(top: 40),
                        child: Center(child: CircularProgressIndicator()),
                      )
                    else if (_memos.isEmpty)
                      const _Empty()
                    else ...[
                      if (waiting.isNotEmpty) ...[
                        _Section('等你决定', waiting.length),
                        for (final m in waiting) _row(m),
                      ],
                      if (doing.isNotEmpty) ...[
                        _Section('进行中', doing.length),
                        for (final m in doing) _row(m),
                      ],
                      if (todo.isNotEmpty) ...[
                        _Section('待办', todo.length),
                        for (final m in todo) _row(m),
                      ],
                      if (done.isNotEmpty) ...[
                        _Section('已完成', done.length),
                        for (final m in shownDone) _row(m),
                        if (done.length > shownDone.length)
                          TextButton(
                            onPressed: () =>
                                setState(() => _showAllDone = true),
                            child: Text('显示全部 ${done.length} 条'),
                          ),
                      ],
                    ],
                  ],
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _row(Memo m) => Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: _MemoRow(
            memo: m, onToggle: () => _toggle(m), onTap: () => _open(m)),
      );
}

class _AddBar extends StatelessWidget {
  const _AddBar({
    required this.controller,
    required this.assignee,
    required this.onAssign,
    required this.onAdd,
  });

  final TextEditingController controller;
  final String assignee;
  final VoidCallback onAssign;
  final VoidCallback onAdd;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 4, 6, 4),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: TextField(
                  controller: controller,
                  minLines: 1,
                  maxLines: 4,
                  textInputAction: TextInputAction.done,
                  onSubmitted: (_) => onAdd(),
                  style: const TextStyle(color: PbColors.text, fontSize: 15),
                  decoration: const InputDecoration(
                    hintText: '记一件要做的事…',
                    border: InputBorder.none,
                  ),
                ),
              ),
              IconButton(
                tooltip: '指派给',
                icon: Icon(Icons.smart_toy_outlined,
                    color: assignee.isEmpty ? PbColors.text3 : PbColors.cyan),
                onPressed: onAssign,
              ),
              IconButton(
                tooltip: '添加',
                icon: const Icon(Icons.add_circle_rounded,
                    color: PbColors.amber, size: 30),
                onPressed: onAdd,
              ),
            ],
          ),
          if (assignee.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(bottom: 6),
              child: PbChip(
                label: '指派给 $assignee',
                color: PbColors.cyan,
                icon: Icons.smart_toy_outlined,
                height: 22,
              ),
            ),
        ],
      ),
    );
  }
}

class _Section extends StatelessWidget {
  const _Section(this.title, this.count);
  final String title;
  final int count;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 14, 4, 8),
      child: Row(
        children: [
          Text(title,
              style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 15,
                  fontWeight: FontWeight.w700)),
          const SizedBox(width: 8),
          Text('$count', style: pbPhoneMono(color: PbColors.text3)),
        ],
      ),
    );
  }
}

class _Empty extends StatelessWidget {
  const _Empty();

  @override
  Widget build(BuildContext context) {
    return const Padding(
      padding: EdgeInsets.fromLTRB(12, 48, 12, 0),
      child: Column(
        children: [
          Icon(Icons.checklist_rounded, color: PbColors.text3, size: 40),
          SizedBox(height: 12),
          Text('还没有要做的事',
              style: TextStyle(color: PbColors.text2, fontSize: 15)),
          SizedBox(height: 6),
          Text(
            '在上面记下来；电脑上的 Claude Code、Codex 也能通过 MCP 往这里写待办和完成记录。',
            textAlign: TextAlign.center,
            style: TextStyle(color: PbColors.text3, fontSize: 12.5),
          ),
        ],
      ),
    );
  }
}

class _MemoRow extends StatelessWidget {
  const _MemoRow(
      {required this.memo, required this.onToggle, required this.onTap});

  final Memo memo;
  final VoidCallback onToggle;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final m = memo;
    final (icon, color) = switch (m.status) {
      MemoStatus.done => (Icons.check_circle_rounded, PbColors.green),
      MemoStatus.waiting => (Icons.help_rounded, PbColors.amber),
      MemoStatus.doing => (Icons.timelapse_rounded, PbColors.cyan),
      MemoStatus.todo => (Icons.radio_button_unchecked_rounded, PbColors.text3),
    };
    return Material(
      color: PbColors.surface,
      borderRadius: BorderRadius.circular(PbRadii.card),
      child: InkWell(
        borderRadius: BorderRadius.circular(PbRadii.card),
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.fromLTRB(4, 8, 12, 10),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(PbRadii.card),
            border: Border.all(color: PbColors.hairline),
          ),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              IconButton(
                tooltip: m.isDone ? '标为未完成' : '标为完成',
                icon: Icon(icon, color: color),
                onPressed: onToggle,
              ),
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        m.text,
                        maxLines: 3,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          color: m.isDone ? PbColors.text3 : PbColors.text,
                          fontSize: 15,
                          height: 21 / 15,
                          decoration:
                              m.isDone ? TextDecoration.lineThrough : null,
                        ),
                      ),
                      const SizedBox(height: 4),
                      Text(memoMetaLabel(m),
                          style: const TextStyle(
                              color: PbColors.text2, fontSize: 12)),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// One item in full: its text, who is on it, every note, and what can be done
/// with it.
class _MemoDetail extends StatefulWidget {
  const _MemoDetail({
    required this.memo,
    required this.load,
    required this.onToggle,
    required this.onAssign,
    required this.onNote,
    required this.onDelete,
  });

  final Memo memo;
  final Future<Memo> Function() load;
  final VoidCallback onToggle;
  final VoidCallback onAssign;
  final Future<MemoLog> Function(String text) onNote;
  final VoidCallback onDelete;

  @override
  State<_MemoDetail> createState() => _MemoDetailState();
}

class _MemoDetailState extends State<_MemoDetail> {
  late Memo _memo = widget.memo;
  final _note = TextEditingController();

  @override
  void initState() {
    super.initState();
    widget.load().then((m) {
      if (mounted) setState(() => _memo = m);
    }, onError: (_) {});
  }

  @override
  void dispose() {
    _note.dispose();
    super.dispose();
  }

  Future<void> _addNote() async {
    final text = _note.text.trim();
    if (text.isEmpty) return;
    _note.clear();
    try {
      await widget.onNote(text);
      final m = await widget.load();
      if (mounted) setState(() => _memo = m);
    } catch (_) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(const SnackBar(content: Text('没有保存，存储节点暂时连不上')));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final m = _memo;
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: ConstrainedBox(
          constraints: BoxConstraints(
              maxHeight: MediaQuery.sizeOf(context).height * 0.8),
          child: ListView(
            shrinkWrap: true,
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 16),
            children: [
              SelectableText(m.text,
                  style: const TextStyle(
                      color: PbColors.text, fontSize: 17, height: 1.4)),
              const SizedBox(height: 8),
              Text('#${m.id} · ${memoMetaLabel(m)}',
                  style:
                      const TextStyle(color: PbColors.text2, fontSize: 12.5)),
              const SizedBox(height: 14),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  FilledButton.tonal(
                    onPressed: widget.onToggle,
                    child: Text(m.isDone ? '标为未完成' : '标为完成'),
                  ),
                  OutlinedButton(
                    onPressed: widget.onAssign,
                    child: Text(m.assignee.isEmpty ? '指派给…' : '改指派'),
                  ),
                  TextButton(
                    onPressed: widget.onDelete,
                    style:
                        TextButton.styleFrom(foregroundColor: PbColors.coral),
                    child: const Text('删除'),
                  ),
                ],
              ),
              const SizedBox(height: 18),
              const Text('记录',
                  style: TextStyle(
                      color: PbColors.text,
                      fontSize: 15,
                      fontWeight: FontWeight.w700)),
              const SizedBox(height: 6),
              if (m.logs.isEmpty)
                const Text('还没有记录',
                    style: TextStyle(color: PbColors.text3, fontSize: 13)),
              for (final l in m.logs)
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 6),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('${l.author} · ${memoTimeLabel(l.createdAt)}',
                          style: const TextStyle(
                              color: PbColors.text2, fontSize: 12)),
                      const SizedBox(height: 2),
                      SelectableText(l.text,
                          style: const TextStyle(
                              color: PbColors.text, fontSize: 14, height: 1.4)),
                    ],
                  ),
                ),
              const SizedBox(height: 8),
              TextField(
                controller: _note,
                minLines: 1,
                maxLines: 4,
                style: const TextStyle(color: PbColors.text),
                decoration: InputDecoration(
                  // Waiting on the owner: what they write here is the answer.
                  hintText: m.isWaiting ? '回复它…' : '记一笔进展…',
                  suffixIcon: IconButton(
                    tooltip: '记下',
                    icon: const Icon(Icons.send_rounded),
                    onPressed: _addNote,
                  ),
                ),
                onSubmitted: (_) => _addNote(),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
