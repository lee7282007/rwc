import 'dart:async';

import 'package:flutter/material.dart';

import '../agents/agent_client.dart';
import '../agents/agent_models.dart';
import '../agents/agent_thread_screen.dart';
import '../theme/pb_theme.dart';
import 'dispatch_client.dart';
import 'dispatch_push.dart';
import 'dispatch_models.dart';

/// 调度助手: one conversation with the model on the 主节点 that hands work to
/// the AI on the account's computers and reports back.
class DispatchScreen extends StatefulWidget {
  const DispatchScreen({super.key, this.store, this.longPoll = true});

  /// Null: the paired node.
  final DispatchStore? store;

  /// Off in tests: fetch once, and again after each action.
  final bool longPoll;

  @override
  State<DispatchScreen> createState() => _DispatchScreenState();
}

/// Something said but not yet confirmed by the node.
class _Outgoing {
  final String commandId;
  final String text;
  bool failed = false;
  _Outgoing(this.commandId, this.text);
}

class _DispatchScreenState extends State<DispatchScreen>
    with WidgetsBindingObserver {
  DispatchStore? _store;
  final _messages = <DispatchMessage>[];
  final _outgoing = <_Outgoing>[];
  Map<int, DispatchTask> _tasks = {};
  DispatchSnapshot? _snap;
  int _version = -1;
  String? _problem;
  bool _disposed = false;
  int _generation = 0;
  final _input = TextEditingController();
  final _answering = <String>{};

  int get _lastSeq => _messages.isEmpty ? 0 : _messages.last.seq;

  @override
  void initState() {
    super.initState();
    // Its news shows here while open; closed, it comes as a notification.
    DispatchPush.assistantVisible(true);
    unawaited(DispatchPush.enable());
    WidgetsBinding.instance.addObserver(this);
    unawaited(_init());
  }

  Future<void> _init() async {
    _store = widget.store ?? await pairedDispatchStore();
    if (_disposed) return;
    if (_store == null) {
      setState(() => _problem = '还没有连接电脑');
      return;
    }
    await _fetch(wait: 0);
    if (widget.longPoll) unawaited(_poll(++_generation));
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (!widget.longPoll || _store == null) return;
    if (state == AppLifecycleState.resumed) {
      unawaited(_poll(++_generation));
    } else if (state == AppLifecycleState.paused) {
      _generation++;
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _generation++;
    WidgetsBinding.instance.removeObserver(this);
    _input.dispose();
    DispatchPush.assistantVisible(false);
    super.dispose();
  }

  Future<void> _poll(int gen) async {
    while (!_disposed && gen == _generation) {
      final ok = await _fetch(wait: 25);
      if (!ok) await Future<void>.delayed(const Duration(seconds: 3));
    }
  }

  Future<bool> _fetch({required int wait}) async {
    final store = _store;
    if (store == null) return false;
    try {
      final snap =
          await store.fetch(after: _lastSeq, version: _version, wait: wait);
      if (_disposed) return true;
      setState(() {
        _snap = snap;
        _version = snap.version;
        _problem = null;
        final seen = _messages.map((m) => m.seq).toSet();
        for (final m in snap.messages) {
          if (!seen.contains(m.seq)) _messages.add(m);
        }
        _messages.sort((a, b) => a.seq.compareTo(b.seq));
        _tasks = {for (final t in snap.tasks) t.id: t};
      });
      return true;
    } catch (e) {
      if (!_disposed) setState(() => _problem = e.toString());
      return false;
    }
  }

  Future<void> _send([_Outgoing? retry]) async {
    final store = _store;
    if (store == null) return;
    final out = retry ?? _Outgoing(newCommandId(), _input.text.trim());
    if (out.text.isEmpty) return;
    if (retry == null) {
      _input.clear();
      setState(() => _outgoing.add(out));
    } else {
      setState(() => out.failed = false);
    }
    try {
      await store.say(out.text, commandId: out.commandId);
      if (_disposed) return;
      setState(() => _outgoing.remove(out));
      if (!widget.longPoll) await _fetch(wait: 0);
    } catch (e) {
      if (_disposed) return;
      setState(() {
        out.failed = true;
        _problem = e.toString();
      });
    }
  }

  Future<void> _answer(DispatchTask t, AgentPending p, bool allow) async {
    final store = _store;
    if (store == null) return;
    setState(() => _answering.add(p.requestId));
    try {
      await store.respond(t.id, p.requestId, allow: allow);
      await _fetch(wait: 0);
    } catch (e) {
      if (!_disposed) setState(() => _problem = e.toString());
    } finally {
      if (!_disposed) setState(() => _answering.remove(p.requestId));
    }
  }

  Future<void> _open(DispatchTask t) async {
    final store = _store;
    if (store == null) return;
    await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) => AgentThreadScreen(
              store: store.agentsFor(t.nodeId),
              threadId: t.threadId,
              hostName: t.hostName,
              longPoll: widget.longPoll,
            )));
  }

  Widget _item(DispatchMessage m) {
    if (!m.isCard) {
      return _Bubble(
          key: ValueKey('dispatch-msg-${m.seq}'),
          text: m.text,
          mine: m.mine,
          error: m.error);
    }
    final t = _tasks[m.taskId];
    if (t == null) return const SizedBox.shrink();
    return _TaskCard(
      key: ValueKey('dispatch-task-${t.id}'),
      task: t,
      answering: _answering,
      onOpen: () => _open(t),
      onAnswer: (p, allow) => _answer(t, p, allow),
    );
  }

  @override
  Widget build(BuildContext context) {
    final snap = _snap;
    final items = <Widget>[
      for (final m in _messages) _item(m),
      for (final o in _outgoing)
        _Bubble(
          text: o.text,
          mine: true,
          pending: !o.failed,
          failed: o.failed,
          onRetry: o.failed ? () => _send(o) : null,
        ),
      if (snap?.thinking ?? false)
        const Padding(
          key: ValueKey('dispatch-thinking'),
          padding: EdgeInsets.fromLTRB(16, 4, 16, 8),
          child: Text('正在想…',
              style: TextStyle(color: PbColors.text3, fontSize: 13)),
        ),
    ];
    return Scaffold(
      appBar: AppBar(title: const Text('调度助手')),
      body: SafeArea(
        child: Column(
          children: [
            if (snap != null && !snap.ready)
              const _Banner('还没设置好：到主节点电脑上打开 rwc 设置，在「调度助手」里填写模型和 API key。'),
            if (snap != null && !snap.primary && snap.primaryName.isNotEmpty)
              _Banner('这台电脑不是主节点。调度助手最好在主节点 ${snap.primaryName} 上用，手机要连那台电脑。'),
            if (_problem case final p?)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 6, 16, 0),
                child: Text(p,
                    style:
                        const TextStyle(color: PbColors.coral, fontSize: 12.5)),
              ),
            Expanded(
              child: items.isEmpty
                  ? const Center(
                      child: Padding(
                        padding: EdgeInsets.all(32),
                        child: Text(
                          '跟我说要做什么，比如「让 Mac 上的 Claude 把 backup 项目的测试跑一遍」。我会派给合适的电脑，做完告诉你。',
                          textAlign: TextAlign.center,
                          style: TextStyle(
                              color: PbColors.text3,
                              fontSize: 13.5,
                              height: 1.5),
                        ),
                      ),
                    )
                  : ListView(
                      reverse: true,
                      padding: const EdgeInsets.symmetric(vertical: 8),
                      children: items.reversed.toList(),
                    ),
            ),
            _InputBar(controller: _input, onSend: () => _send()),
          ],
        ),
      ),
    );
  }
}

class _Banner extends StatelessWidget {
  const _Banner(this.text);
  final String text;

  @override
  Widget build(BuildContext context) => Container(
        width: double.infinity,
        margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: PbColors.amberTint,
          borderRadius: BorderRadius.circular(PbRadii.row),
          border: Border.all(color: PbColors.amberTintBorder),
        ),
        child: Text(text,
            style: const TextStyle(
                color: PbColors.text, fontSize: 13, height: 1.4)),
      );
}

class _Bubble extends StatelessWidget {
  const _Bubble({
    super.key,
    required this.text,
    required this.mine,
    this.error = false,
    this.pending = false,
    this.failed = false,
    this.onRetry,
  });

  final String text;
  final bool mine;
  final bool error;
  final bool pending;
  final bool failed;
  final VoidCallback? onRetry;

  @override
  Widget build(BuildContext context) {
    final bg = mine
        ? PbColors.amberTint
        : error
            ? const Color(0x22FF8B73)
            : PbColors.surface;
    return Align(
      alignment: mine ? Alignment.centerRight : Alignment.centerLeft,
      child: ConstrainedBox(
        constraints:
            BoxConstraints(maxWidth: MediaQuery.of(context).size.width * 0.82),
        child: Container(
          margin: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
          padding: const EdgeInsets.fromLTRB(14, 10, 14, 10),
          decoration: BoxDecoration(
            color: bg,
            borderRadius: BorderRadius.circular(14),
            border: Border.all(
                color: mine ? PbColors.amberTintBorder : PbColors.hairline),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              SelectableText(text,
                  style: TextStyle(
                      color: error ? PbColors.coral : PbColors.text,
                      fontSize: 15,
                      height: 1.45)),
              if (pending)
                const Padding(
                  padding: EdgeInsets.only(top: 4),
                  child: Text('正在发送…',
                      style: TextStyle(color: PbColors.text3, fontSize: 11.5)),
                ),
              if (failed)
                TextButton(
                  onPressed: onRetry,
                  style: TextButton.styleFrom(
                      padding: EdgeInsets.zero,
                      minimumSize: const Size(0, 28),
                      foregroundColor: PbColors.coral),
                  child: const Text('没发出去，点这里重发'),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

class _TaskCard extends StatelessWidget {
  const _TaskCard({
    super.key,
    required this.task,
    required this.answering,
    required this.onOpen,
    required this.onAnswer,
  });

  final DispatchTask task;
  final Set<String> answering;
  final VoidCallback onOpen;
  final void Function(AgentPending p, bool allow) onAnswer;

  @override
  Widget build(BuildContext context) {
    final t = task;
    final color = t.waiting
        ? PbColors.amber
        : t.busy
            ? PbColors.cyan
            : t.status == 'error'
                ? PbColors.coral
                : PbColors.green;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
      child: Material(
        color: PbColors.surface2,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(PbRadii.row),
          side: BorderSide(
              color: t.waiting ? PbColors.amberTintBorder : PbColors.hairline),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onOpen,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(Icons.terminal_rounded, size: 16, color: color),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text('任务 #${t.id}  ${t.title}',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                              color: PbColors.text,
                              fontSize: 14.5,
                              fontWeight: FontWeight.w600)),
                    ),
                    Text(t.statusLabel,
                        style: TextStyle(color: color, fontSize: 12.5)),
                  ],
                ),
                const SizedBox(height: 4),
                Text('${t.hostName} · Claude Code · ${t.projectName}',
                    style:
                        const TextStyle(color: PbColors.text3, fontSize: 12.5)),
                if (t.error.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(t.error,
                        style: const TextStyle(
                            color: PbColors.coral, fontSize: 12.5)),
                  ),
                for (final p in t.pending)
                  Padding(
                    padding: const EdgeInsets.only(top: 8),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                            p.isQuestion
                                ? '它在问：${p.summary}'
                                : '它想：${p.summary.isEmpty ? p.tool : p.summary}',
                            style: const TextStyle(
                                color: PbColors.text,
                                fontSize: 13.5,
                                height: 1.4)),
                        if (!p.isQuestion)
                          Row(
                            children: [
                              TextButton(
                                key: ValueKey('dispatch-deny-${p.requestId}'),
                                onPressed: answering.contains(p.requestId)
                                    ? null
                                    : () => onAnswer(p, false),
                                style: TextButton.styleFrom(
                                    foregroundColor: PbColors.text2),
                                child: const Text('不允许'),
                              ),
                              const SizedBox(width: 8),
                              FilledButton(
                                key: ValueKey('dispatch-allow-${p.requestId}'),
                                onPressed: answering.contains(p.requestId)
                                    ? null
                                    : () => onAnswer(p, true),
                                child: const Text('允许'),
                              ),
                            ],
                          )
                        else
                          const Text('点开任务回答，或者直接跟我说。',
                              style: TextStyle(
                                  color: PbColors.text3, fontSize: 12)),
                      ],
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _InputBar extends StatelessWidget {
  const _InputBar({required this.controller, required this.onSend});

  final TextEditingController controller;
  final VoidCallback onSend;

  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
        decoration: const BoxDecoration(
          color: PbColors.sidebar,
          border: Border(top: BorderSide(color: PbColors.hairline)),
        ),
        child: Row(
          children: [
            Expanded(
              child: TextField(
                key: const ValueKey('dispatch-input'),
                controller: controller,
                minLines: 1,
                maxLines: 5,
                textInputAction: TextInputAction.send,
                onSubmitted: (_) => onSend(),
                decoration: const InputDecoration(
                  hintText: '要做什么？',
                  isDense: true,
                  border: InputBorder.none,
                ),
              ),
            ),
            IconButton(
              key: const ValueKey('dispatch-send'),
              onPressed: onSend,
              icon: const Icon(Icons.send_rounded, color: PbColors.amber),
              tooltip: '发送',
            ),
          ],
        ),
      );
}

/// The entry at the top of 「电脑上的 AI 对话」.
class DispatchEntry extends StatelessWidget {
  const DispatchEntry({super.key, this.store, this.longPoll = true});

  final DispatchStore? store;
  final bool longPoll;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(bottom: 10),
        child: Material(
          color: PbColors.surface,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(PbRadii.row),
            side: const BorderSide(color: PbColors.amberTintBorder),
          ),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            key: const ValueKey('dispatch-entry'),
            onTap: () => Navigator.of(context).push(MaterialPageRoute(
                builder: (_) =>
                    DispatchScreen(store: store, longPoll: longPoll))),
            child: const Padding(
              padding: EdgeInsets.fromLTRB(14, 12, 10, 12),
              child: Row(
                children: [
                  Icon(Icons.assistant_rounded,
                      color: PbColors.amber, size: 22),
                  SizedBox(width: 10),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text('调度助手',
                            style: TextStyle(
                                color: PbColors.text,
                                fontSize: 15,
                                fontWeight: FontWeight.w600)),
                        SizedBox(height: 2),
                        Text('说一句话，派给各台电脑上的 Claude，做完告诉你',
                            style: TextStyle(
                                color: PbColors.text3, fontSize: 12.5)),
                      ],
                    ),
                  ),
                  Icon(Icons.chevron_right_rounded, color: PbColors.text3),
                ],
              ),
            ),
          ),
        ),
      );
}
