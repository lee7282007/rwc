import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../theme/pb_theme.dart';
import 'agent_client.dart';
import 'agent_changes.dart';
import 'agent_commands.dart';
import 'agent_dictate.dart';
import 'agent_mention.dart';
import 'agent_files.dart';
import 'agent_models.dart';
import 'agent_rewind.dart';
import 'agent_rich.dart';
import 'agent_tools.dart';

/// One conversation with the AI on a computer, laid out like Claude Code's
/// desktop app: its messages as they stream, its thinking, the commands it
/// ran, what it asks of the owner, and the box to say more with the mode
/// under it.
class AgentThreadScreen extends StatefulWidget {
  const AgentThreadScreen({
    super.key,
    required this.store,
    required this.threadId,
    this.initial,
    this.hostName = '',
    this.longPoll = true,
    this.onClose,
    this.onMoved,
    this.toggle,
    this.hostChoices = const [],
  });

  final AgentsStore store;
  final String threadId;
  final AgentThread? initial;

  /// The computer the conversation runs on, as the list showed it.
  final String hostName;

  /// Off in tests: fetch once, and again after each action. Clocks that
  /// tick on their own (the time a turn has taken) stay still too.
  final bool longPoll;

  /// Set when the screen sits inside a page rather than on its own route:
  /// the back button calls it instead of popping.
  final VoidCallback? onClose;

  /// Called when the conversation moves on to another host while it is
  /// open (its Claude quota ran out here): that host's name and the
  /// conversation it goes on as there.
  final void Function(String host, String thread)? onMoved;

  /// The hosts it could be moved to, for the host chip; none hides it.
  final List<AgentPickOption> hostChoices;

  /// A button before the back button, where the page put its list away:
  /// it brings the list back.
  final Widget? toggle;

  @override
  State<AgentThreadScreen> createState() => _AgentThreadScreenState();
}

class _AgentThreadScreenState extends State<AgentThreadScreen>
    with WidgetsBindingObserver {
  AgentThread? _thread;
  final List<AgentEvent> _events = [];
  AgentPartial _partial = const AgentPartial(v: -1);
  int _after = 0;
  String? _problem;

  /// Fetches failed in a row: how long to wait before the next.
  int _failures = 0;

  /// Messages written but not yet taken by the host, oldest first. They go
  /// one at a time, so they arrive in the order they were written.
  final _outbox = <({String text, List<AgentAttachment> files})>[];
  bool _disposed = false;
  int _generation = 0;

  /// Set after the first fetch: a move seen then is history, not news.
  bool _loaded = false;
  final _input = TextEditingController();
  final _files = AgentAttachments();
  final _scroll = ScrollController();
  bool _stickToBottom = true;

  /// Something new came in while the owner was reading further up.
  bool _unseen = false;
  Timer? _draftTimer;

  String get _draftKey => 'agent-draft:${widget.threadId}';

  @override
  void initState() {
    super.initState();
    _thread = widget.initial;
    WidgetsBinding.instance.addObserver(this);
    _scroll.addListener(() {
      if (!_scroll.hasClients) return;
      // The list runs from the bottom up (reverse), so the newest is at
      // offset 0.
      final stick = _scroll.offset < 80;
      if (stick != _stickToBottom) {
        setState(() {
          _stickToBottom = stick;
          if (stick) _unseen = false;
        });
      }
    });
    _input.addListener(_saveDraftSoon);
    unawaited(_loadDraft());
    unawaited(_start());
  }

  Future<void> _start() async {
    await _fetch(wait: 0);
    if (widget.longPoll) unawaited(_poll(++_generation));
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && widget.longPoll) {
      // Back from the background: iOS has likely cut the connections, so
      // start on fresh ones rather than wait out a dead one.
      _resetConnections();
      _failures = 0;
      unawaited(_poll(++_generation));
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _draftTimer?.cancel();
    WidgetsBinding.instance.removeObserver(this);
    _input.dispose();
    _files.dispose();
    _scroll.dispose();
    super.dispose();
  }

  // What the owner was writing stays with the conversation, on this device,
  // until it is sent.
  Future<void> _loadDraft() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final draft = prefs.getString(_draftKey);
      if (draft != null && !_disposed && _input.text.isEmpty) {
        _input.text = draft;
      }
    } catch (_) {}
  }

  void _saveDraftSoon() {
    _draftTimer?.cancel();
    _draftTimer = Timer(const Duration(milliseconds: 600), () async {
      final text = _input.text;
      try {
        final prefs = await SharedPreferences.getInstance();
        if (text.trim().isEmpty) {
          await prefs.remove(_draftKey);
        } else {
          await prefs.setString(_draftKey, text);
        }
      } catch (_) {}
    });
  }

  Future<bool> _fetch({required int wait}) async {
    try {
      final v = await widget.store
          .view(widget.threadId, after: _after, pv: _partial.v, wait: wait);
      if (_disposed) return false;
      ({String host, String thread})? moved;
      setState(() {
        _thread = v.thread;
        var changed = v.partial.v != _partial.v;
        for (final e in v.events) {
          if (e.seq > _after) {
            _events.add(e);
            _after = e.seq;
            changed = true;
            if (e.data['moved_to'] case final Map to when _loaded) {
              moved = (host: '${to['host']}', thread: '${to['thread']}');
            }
          }
        }
        if (changed && !_stickToBottom && _loaded) _unseen = true;
        _partial = v.partial;
        _problem = null;
        _failures = 0;
        _loaded = true;
      });
      _followBottom();
      if (moved case final m?) widget.onMoved?.call(m.host, m.thread);
      return true;
    } catch (e) {
      if (_disposed) return false;
      setState(() {
        _failures++;
        // One failure is usually a connection the phone dropped: it is
        // retried at once on a fresh one, without a banner.
        if (!widget.longPoll || _failures > 1) _problem = agentsErrorText(e);
      });
      return false;
    }
  }

  void _resetConnections() {
    if (widget.store case final AgentsConnections c) c.resetConnections();
  }

  Future<void> _poll(int gen) async {
    while (!_disposed && gen == _generation) {
      final ok = await _fetch(wait: 25);
      if (ok || _disposed || gen != _generation) continue;
      _resetConnections();
      if (_failures == 1) continue; // straight away, on a fresh connection
      // Back off while the computer cannot be reached: 1, 2, 4, 8, then 15 s.
      final secs = const [1, 2, 4, 8, 15][math.min(_failures, 6) - 2];
      await Future<void>.delayed(Duration(seconds: secs));
    }
  }

  void _retryNow() {
    _resetConnections();
    _failures = 0;
    if (widget.longPoll) {
      unawaited(_poll(++_generation));
    } else {
      unawaited(_fetch(wait: 0));
    }
  }

  /// The list is anchored at its bottom (reverse), so what is new shows
  /// without a jump; only a list nudged off the very bottom is put back.
  void _followBottom() {
    if (!_stickToBottom) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scroll.hasClients && _scroll.offset != 0) _scroll.jumpTo(0);
    });
  }

  void _toBottom() {
    setState(() {
      _stickToBottom = true;
      _unseen = false;
    });
    if (!_scroll.hasClients) return;
    _scroll.animateTo(0,
        duration: const Duration(milliseconds: 250), curve: Curves.easeOut);
  }

  Future<bool> _act(Future<AgentThread> Function() action) async {
    try {
      final t = await action();
      if (_disposed) return true;
      setState(() => _thread = t);
      if (!widget.longPoll) await _fetch(wait: 0);
      return true;
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
      return false;
    }
  }

  Future<void> _send() async {
    final text = _input.text.trim();
    final files = _files.files;
    if (text.isEmpty && files.isEmpty) return;
    final idle = _outbox.isEmpty;
    setState(() {
      _outbox.add((text: text, files: files));
      _stickToBottom = true;
    });
    // The box is free for the next one while this one is on its way.
    _input.clear();
    _files.clear();
    if (idle) await _deliver();
  }

  Future<void> _deliver() async {
    while (_outbox.isNotEmpty) {
      final m = _outbox.first;
      final ok = await _act(
          () => widget.store.send(widget.threadId, m.text, files: m.files));
      if (!ok) return _giveBack();
      if (_disposed) {
        _outbox.removeAt(0);
      } else {
        setState(() => _outbox.removeAt(0));
      }
    }
  }

  /// What did not get through goes back into the box, ahead of what has
  /// been written since; nothing after a failure is sent past it.
  Future<void> _giveBack() async {
    final texts = [
      for (final m in _outbox) m.text,
      if (!_disposed) _input.text,
    ].where((t) => t.isNotEmpty).join('\n');
    final files = [for (final m in _outbox) ...m.files];
    _outbox.clear();
    if (_disposed) {
      // The page is gone: the words wait as its draft.
      try {
        final prefs = await SharedPreferences.getInstance();
        if (texts.isNotEmpty) await prefs.setString(_draftKey, texts);
      } catch (_) {}
      return;
    }
    setState(() => _input.text = texts);
    final why = _files.add(files);
    if (why != null) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(why)));
    }
  }

  Future<void> _setMode(String mode) async {
    await _act(() => widget.store.setMode(widget.threadId, mode));
  }

  /// The plan is approved: it goes ahead, in the mode the owner picked.
  Future<void> _startFromPlan(AgentPending p, String mode) async {
    final ok = await _act(() => widget.store
        .respond(widget.threadId, p.requestId, allow: true, message: ''));
    if (ok) await _setMode(mode);
  }

  /// Moves the conversation to [host]: it goes on there with its history;
  /// the notice it leaves here takes the page there (onMoved).
  Future<void> _moveTo(String host) async {
    final t = _thread;
    if (t == null) return;
    void say(String s) =>
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(s)));
    if (t.busy || t.waiting) {
      say('这一轮还没做完：等它做完，或先打断，再换电脑');
      return;
    }
    final short = host.split('.').first;
    final ok = await showDialog<bool>(
          context: context,
          builder: (context) => AlertDialog(
            backgroundColor: PbColors.surface,
            content: Text('把这个对话转到 $short 接着做？\n会带上完整的对话记录，在那台电脑的项目文件夹里继续。',
                style: const TextStyle(color: PbColors.text, height: 1.5)),
            actions: [
              TextButton(
                  onPressed: () => Navigator.pop(context, false),
                  child: const Text('取消')),
              TextButton(
                  key: const ValueKey('agent-move-confirm'),
                  onPressed: () => Navigator.pop(context, true),
                  child: const Text('转过去')),
            ],
          ),
        ) ??
        false;
    if (!ok || !mounted) return;
    try {
      await widget.store.moveTo(widget.threadId, host);
      if (mounted) say('正在转到 $short…');
    } on AgentsException catch (e) {
      if (mounted) say(e.message);
    }
  }

  Future<void> _rename() async {
    final name = await askAgentThreadName(context, _thread?.title ?? '');
    if (name == null) return;
    await _act(() => widget.store.rename(widget.threadId, name));
  }

  /// 从这里改: back to the checkpoint before [item], as the owner chooses.
  Future<void> _rewind(AgentUserItem item) async {
    final t = _thread;
    if (t == null || item.rewindTo == null) return;
    if (t.busy || t.waiting) {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('先停止这个对话，再从这里改')));
      return;
    }
    final AgentCheckpointDiff diff;
    try {
      diff = await widget.store.checkpointDiff(widget.threadId, item.rewindTo!,
          againstCurrent: true);
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
      return;
    }
    if (!mounted) return;
    final choice = await showAgentRewindChooser(context, diff);
    if (choice == null) return;
    final files = choice != AgentRewindChoice.conversation;
    final conversation = choice != AgentRewindChoice.files;
    final ok = await _act(() => widget.store.rewind(
        widget.threadId, item.rewindTo!,
        files: files, conversation: conversation));
    if (ok && conversation && mounted) {
      _input.text = item.text;
    }
  }

  Future<void> _undoRewind(int seq) async {
    await _act(() => widget.store.undoRewind(widget.threadId, seq));
  }

  @override
  Widget build(BuildContext context) {
    final t = _thread;
    final items = groupAgentWork(agentItems(_events, _partial));
    final busy = t?.busy == true;
    final working = busy && (t?.pending.isEmpty ?? true);
    final started = agentTurnStartedAt(_events);
    // The turn under way's work, with at most its answer coming after it:
    // it stays open until the turn ends.
    var liveAt = -1;
    if (busy) {
      for (var i = items.length - 1; i >= 0; i--) {
        if (items[i] is AgentWorkItem) liveAt = i;
        final it = items[i];
        if (it is! AgentTextItem &&
            !(it is AgentToolItem && it.tool == 'TodoWrite')) {
          break;
        }
      }
    }
    // The line at the bottom keeps the time while it works; the tool calls'
    // lines only fold them, as the Claude app does.
    final showWorking = working;
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        backgroundColor: PbColors.bg,
        foregroundColor: PbColors.text,
        titleSpacing: 0,
        automaticallyImplyLeading: widget.onClose == null,
        leadingWidth: widget.toggle == null ? null : 96,
        leading: widget.onClose == null
            ? widget.toggle
            : Row(
                mainAxisAlignment: MainAxisAlignment.end,
                children: [
                  if (widget.toggle case final toggle?) toggle,
                  IconButton(
                      tooltip: '回到项目',
                      icon: const Icon(Icons.arrow_back),
                      onPressed: widget.onClose),
                ],
              ),
        title: Padding(
          // Off the window's edge when there is no button after it.
          padding: const EdgeInsets.only(right: 12),
          child: InkWell(
            key: const ValueKey('agent-rename'),
            onTap: t == null ? null : _rename,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Flexible(
                      child: Text(t?.title.isNotEmpty == true ? t!.title : '对话',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontSize: 16)),
                    ),
                    if (t != null) ...[
                      const SizedBox(width: 4),
                      const Icon(Icons.edit_outlined,
                          size: 14, color: PbColors.text3),
                    ],
                  ],
                ),
                if (t != null)
                  Text(
                      [
                        if (widget.hostName.isNotEmpty) widget.hostName,
                        t.projectName,
                        agentStatusLabel(t.status),
                      ].join(' · '),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style:
                          const TextStyle(fontSize: 12, color: PbColors.text3)),
              ],
            ),
          ),
        ),
        actions: [
          if (t?.live == true)
            IconButton(
              tooltip: '停下这台电脑上的进程',
              icon: const Icon(Icons.power_settings_new_rounded),
              onPressed: () => _act(() => widget.store.stop(widget.threadId)),
            ),
        ],
      ),
      body: SafeArea(
        child: Column(
          children: [
            if (_problem case final p?)
              _ConnectionBanner(
                text: p,
                retrying: widget.longPoll,
                onRetry: _retryNow,
              ),
            Expanded(
              child: Stack(
                children: [
                  SelectionArea(
                    child: ListView.builder(
                      controller: _scroll,
                      // From the bottom up, as a chat is: it opens on the
                      // newest, and what comes in or loads later (pictures,
                      // long blocks) grows upwards instead of making it jump
                      // down to the end again and again.
                      reverse: true,
                      // Scrolling the conversation puts the keyboard away,
                      // so more of it shows.
                      keyboardDismissBehavior:
                          ScrollViewKeyboardDismissBehavior.onDrag,
                      padding: const EdgeInsets.fromLTRB(20, 12, 20, 16),
                      itemCount: items.length + (showWorking ? 1 : 0),
                      itemBuilder: (_, r) {
                        final i = items.length + (showWorking ? 1 : 0) - 1 - r;
                        return _Column(
                            child: i < items.length
                                ? AgentItemView(
                                    item: items[i],
                                    live: i == liveAt,
                                    startedAt: i == liveAt ? started : null,
                                    ticking: widget.longPoll,
                                    load: (name) => widget.store
                                        .file(widget.threadId, name),
                                    onRewind: _rewind,
                                    onUndoRewind: _undoRewind,
                                    loadTurnDiff: (cp) => widget.store
                                        .checkpointDiff(widget.threadId, cp))
                                : _WorkingLine(
                                    label: _workingLabel(items),
                                    startedAt: started,
                                    ticking: widget.longPoll,
                                  ));
                      },
                    ),
                  ),
                  if (!_stickToBottom)
                    Positioned(
                      left: 0,
                      right: 0,
                      bottom: 10,
                      child: Center(
                        child:
                            _ToBottomButton(unseen: _unseen, onTap: _toBottom),
                      ),
                    ),
                ],
              ),
            ),
            if (t != null)
              for (final p in t.pending)
                _Column(
                  child: _PendingCard(
                    key: ValueKey('pending-${p.requestId}'),
                    pending: p,
                    autofocus: _input.text.isEmpty,
                    onAnswer: (allow, message) => _act(() => widget.store
                        .respond(widget.threadId, p.requestId,
                            allow: allow, message: message)),
                    onAlways: () => _act(() => widget.store.respond(
                        widget.threadId, p.requestId,
                        allow: true, always: true)),
                    onPlan: (mode) => _startFromPlan(p, mode),
                  ),
                ),
            if (_outbox.isNotEmpty)
              _Column(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(20, 4, 20, 0),
                  child: Align(
                    alignment: Alignment.centerRight,
                    child: Text('正在发送 ${_outbox.length} 条…',
                        style: const TextStyle(
                            color: PbColors.text3, fontSize: 12.5)),
                  ),
                ),
              ),
            _Column(
              child: AgentComposer(
                controller: _input,
                files: _files,
                sending: false,
                busy: busy || t?.waiting == true,
                mode: t?.mode,
                onMode: t == null ? null : _setMode,
                chips: [
                  if (t != null)
                    agentModelChip(
                      t.model,
                      (m) =>
                          _act(() => widget.store.setModel(widget.threadId, m)),
                      effort: t.effort,
                      onEffort: (e) => _act(
                          () => widget.store.setEffort(widget.threadId, e)),
                    ),
                  if (t != null &&
                      widget.hostChoices.isNotEmpty &&
                      widget.hostName.isNotEmpty)
                    AgentPickChip(
                      key: const ValueKey('agent-host'),
                      icon: Icons.computer_outlined,
                      label: widget.hostName.split('.').first,
                      tooltip: '在哪台电脑上运行',
                      value: widget.hostName,
                      options: widget.hostChoices,
                      onChanged: _moveTo,
                    ),
                ],
                onSend: _send,
                history: agentSentTexts(_events),
                loadCommands: () => widget.store.commands(widget.threadId),
                loadPaths: (q) => widget.store.paths(widget.threadId, q),
                onInterrupt: () =>
                    _act(() => widget.store.interrupt(widget.threadId)),
              ),
            ),
          ],
        ),
      ),
    );
  }

  /// What the line at the bottom says the AI is doing.
  static String _workingLabel(List<AgentItem> items) {
    if (items.isEmpty) return '思考中…';
    // What the work is at: its latest step.
    if (items.last case AgentWorkItem(:final steps) when steps.isNotEmpty) {
      return _workingLabel(steps);
    }
    return switch (items.last) {
      AgentThinkingItem(streaming: true) => '在想…',
      AgentTextItem(streaming: true) => '在写…',
      AgentToolItem(output: null, children: [..., final c])
          when c.output == null =>
        '子任务在${agentToolLabel(c.tool)}…',
      AgentToolItem(output: null, :final tool) => '在${agentToolLabel(tool)}…',
      AgentWorkItem(running: true) => '在做…',
      _ => '思考中…',
    };
  }
}

/// One row of a conversation: a message, a tool call, a note.
class AgentItemView extends StatelessWidget {
  const AgentItemView(
      {super.key,
      required this.item,
      this.load,
      this.live = false,
      this.startedAt,
      this.ticking = false,
      this.onRewind,
      this.onUndoRewind,
      this.loadTurnDiff});
  final AgentItem item;

  /// The work of the turn under way: kept open (see [AgentWorkView.live]).
  final bool live;

  /// When the turn under way started, for its live work block.
  final DateTime? startedAt;

  /// Counts the live work block's seconds.
  final bool ticking;

  /// Reads a file sent in the conversation, to show its pictures.
  final AgentFileLoader? load;

  /// 从这里改 on a message; null where it is not offered.
  final void Function(AgentUserItem)? onRewind;

  /// Takes back the rewind at seq.
  final void Function(int seq)? onUndoRewind;

  /// What a turn's checkpoint changed.
  final Future<AgentCheckpointDiff> Function(int cp)? loadTurnDiff;

  @override
  Widget build(BuildContext context) {
    return switch (item) {
      final AgentUserItem user => _UserMessage(
          item: user,
          load: load,
          onRewind: user.rewindTo != null && onRewind != null
              ? () => onRewind!(user)
              : null),
      AgentTextItem(:final text, :final streaming) => Padding(
          padding: const EdgeInsets.only(bottom: 12),
          child: AgentMarkdown(text, streaming: streaming),
        ),
      AgentThinkingItem(:final text, :final streaming) =>
        ThinkingView(text, streaming: streaming),
      final AgentWorkItem work => AgentWorkView(
          work: work, live: live, startedAt: startedAt, ticking: ticking),
      final AgentToolItem tool => AgentToolView(tool: tool),
      final AgentRewindItem r => AgentRewindRow(
          item: r,
          build: (h) => AgentItemView(item: h, load: load),
          onUndo: onUndoRewind == null ? null : () => onUndoRewind!(r.seq)),
      AgentNoteItem(
        turnEnd: true,
        :final text,
        :final problem,
        :final reply,
        :final changes,
        :final checkpoint
      ) =>
        _TurnEnd(
            text: text,
            problem: problem,
            reply: reply,
            changes: changes,
            checkpoint: checkpoint,
            loadDiff: loadTurnDiff),
      // A note sits on the left, as Claude's do; only the owner's own
      // messages are on the right.
      AgentNoteItem(:final text, :final problem) => Container(
          key: const ValueKey('agent-note'),
          width: double.infinity,
          padding: const EdgeInsets.only(bottom: 10),
          child: Text(text,
              textAlign: TextAlign.start,
              style: TextStyle(
                  color: problem ? PbColors.coral : PbColors.text3,
                  fontSize: 12.5,
                  height: 1.4)),
        ),
    };
  }
}

/// What the owner said, on the right; 从这里改 under it on a computer when
/// the pointer is over it, or on a long press on a phone.
/// The owner's bubble on a phone: a blue tint on the dark ground, and its
/// text a light blue, as ChatGPT's light blue bubble reads in dark mode.
const _userBubblePhone = Color(0xFF1C2E4D);
const _userTextPhone = Color(0xFFD6E4FF);

class _UserMessage extends StatefulWidget {
  const _UserMessage({required this.item, this.load, this.onRewind});
  final AgentUserItem item;
  final AgentFileLoader? load;
  final VoidCallback? onRewind;

  @override
  State<_UserMessage> createState() => _UserMessageState();
}

class _UserMessageState extends State<_UserMessage> {
  bool _hover = false;
  bool _full = false;

  /// Long enough to fold: eight lines or more, or over 600 characters.
  static bool _long(String text) =>
      '\n'.allMatches(text).length >= 8 || text.length > 600;

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: widget.item.text));
    if (mounted) {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          const SnackBar(content: Text('已复制'), duration: Duration(seconds: 1)));
    }
  }

  /// A phone's long press: copy, and 从这里改 where it is offered.
  Future<void> _menu() async {
    final rewind = widget.onRewind;
    final pick = await showModalBottomSheet<String>(
      context: context,
      backgroundColor: PbColors.surface,
      builder: (c) => SafeArea(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          ListTile(
            leading: const Icon(Icons.copy_rounded, color: PbColors.text2),
            title: const Text('复制', style: TextStyle(color: PbColors.text)),
            onTap: () => Navigator.pop(c, 'copy'),
          ),
          if (rewind != null)
            ListTile(
              leading: const Icon(Icons.edit_outlined, color: PbColors.text2),
              title: const Text('从这里改', style: TextStyle(color: PbColors.text)),
              onTap: () => Navigator.pop(c, 'rewind'),
            ),
        ]),
      ),
    );
    if (pick == 'copy') {
      await _copy();
    } else if (pick == 'rewind') {
      rewind?.call();
    }
  }

  @override
  Widget build(BuildContext context) {
    final item = widget.item;
    final text = item.text;
    final files = item.files;
    final rewind = widget.onRewind;
    final long = _long(text);
    // On a phone, as the ChatGPT app has it: a round, blue-tinted bubble in
    // the answers' reading size.
    final phone = AgentRewindButton.onPhone;
    Widget bubble = Container(
      padding: phone
          ? const EdgeInsets.symmetric(horizontal: 16, vertical: 11)
          : const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
      decoration: BoxDecoration(
          color: phone ? _userBubblePhone : PbColors.surface2,
          borderRadius: BorderRadius.circular(phone ? 22 : 14)),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(text,
              maxLines: long && !_full ? 8 : null,
              overflow: long && !_full ? TextOverflow.fade : null,
              style: TextStyle(
                  color: phone ? _userTextPhone : PbColors.text,
                  fontSize: phone ? 16.5 : 14.5,
                  height: 1.5)),
          if (long)
            GestureDetector(
              key: ValueKey('agent-message-more-${item.seq}'),
              onTap: () => setState(() => _full = !_full),
              child: Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(_full ? '收起' : '展开全文',
                    style:
                        const TextStyle(color: PbColors.cyan, fontSize: 12.5)),
              ),
            ),
        ],
      ),
    );
    // On a phone a long press on the bubble offers copy and 从这里改,
    // instead of selecting its text.
    if (text.isNotEmpty && AgentRewindButton.onPhone) {
      bubble = GestureDetector(onLongPress: _menu, child: bubble);
    }
    return MouseRegion(
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: Align(
        alignment: Alignment.centerRight,
        child: Padding(
          padding: EdgeInsets.only(
              left: 64, top: 6, bottom: text.isNotEmpty ? 0 : 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              if (files.isNotEmpty)
                AgentSentFiles(files: files, load: widget.load),
              if (files.isNotEmpty && text.isNotEmpty)
                const SizedBox(height: 6),
              if (text.isNotEmpty) bubble,
              if (text.isNotEmpty)
                _MessageActions(
                    seq: item.seq,
                    visible: _hover,
                    onCopy: _copy,
                    onRewind: rewind),
            ],
          ),
        ),
      ),
    );
  }
}

/// Under a message on a computer: copy and 从这里改, shown while the
/// pointer is over it. A phone keeps the gap; it has the long press.
class _MessageActions extends StatelessWidget {
  const _MessageActions(
      {required this.seq,
      required this.visible,
      required this.onCopy,
      this.onRewind});
  final int seq;
  final bool visible;
  final VoidCallback onCopy;
  final VoidCallback? onRewind;

  @override
  Widget build(BuildContext context) {
    if (AgentRewindButton.onPhone) return const SizedBox(height: 16);
    return AnimatedOpacity(
      opacity: visible ? 1 : 0,
      duration: const Duration(milliseconds: 120),
      child: IgnorePointer(
        ignoring: !visible,
        child: ExcludeFocus(
          excluding: !visible,
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            SizedBox(
              width: 20,
              height: 20,
              child: IconButton(
                key: ValueKey('agent-copy-message-$seq'),
                tooltip: '复制',
                padding: EdgeInsets.zero,
                iconSize: 13,
                color: PbColors.text3,
                icon: const Icon(Icons.copy_rounded),
                onPressed: onCopy,
              ),
            ),
            if (onRewind != null) ...[
              const SizedBox(width: 4),
              AgentRewindButton(
                  key: ValueKey('agent-rewind-$seq'),
                  visible: true,
                  onPressed: onRewind!),
            ],
          ]),
        ),
      ),
    );
  }
}

/// The end of a turn, under its answer: a button to copy the answer, how
/// long the turn took, and what files it changed.
class _TurnEnd extends StatelessWidget {
  const _TurnEnd(
      {required this.text,
      required this.problem,
      required this.reply,
      this.changes = const [],
      this.checkpoint,
      this.loadDiff});
  final String text;
  final bool problem;
  final String reply;
  final List<AgentToolItem> changes;
  final AgentCheckpointMark? checkpoint;
  final Future<AgentCheckpointDiff> Function(int cp)? loadDiff;

  @override
  Widget build(BuildContext context) {
    // A thumb on a phone needs bigger targets than a pointer, as the ChatGPT
    // app has them under an answer.
    final phone = AgentRewindButton.onPhone;
    final box = phone ? 40.0 : 28.0;
    final hasReply = reply.trim().isNotEmpty;
    Widget action(String key, String tip, IconData icon, VoidCallback onTap) =>
        SizedBox(
          width: box,
          height: box,
          child: IconButton(
            key: ValueKey(key),
            tooltip: tip,
            padding: EdgeInsets.zero,
            iconSize: phone ? 20 : 15,
            color: phone ? PbColors.text2 : PbColors.text3,
            icon: Icon(icon),
            onPressed: onTap,
          ),
        );
    return Padding(
      padding: EdgeInsets.only(bottom: phone ? 22 : 18),
      child: Row(children: [
        if (hasReply)
          action('agent-copy-reply', '复制回复', Icons.copy_rounded, () async {
            await Clipboard.setData(ClipboardData(text: reply));
            if (context.mounted) {
              ScaffoldMessenger.maybeOf(context)?.showSnackBar(const SnackBar(
                  content: Text('已复制'), duration: Duration(seconds: 1)));
            }
          }),
        // 选择文字: the answer as plain text on a page of its own, to pick
        // out a part of it.
        if (hasReply && phone)
          action(
              'agent-select-reply',
              '选择文字',
              Icons.text_fields_rounded,
              () => Navigator.of(context).push(MaterialPageRoute(
                  builder: (_) => AgentSelectTextScreen(text: reply)))),
        if (hasReply) const SizedBox(width: 4),
        Flexible(
          child: Text(text,
              style: TextStyle(
                  color: problem ? PbColors.coral : PbColors.text3,
                  fontSize: problem ? 12.5 : 11.5)),
        ),
        if (checkpoint != null &&
            loadDiff != null &&
            checkpoint!.files > 0) ...[
          const SizedBox(width: 8),
          AgentCheckpointChanges(mark: checkpoint!, load: loadDiff!),
        ] else if (changes.isNotEmpty) ...[
          const SizedBox(width: 8),
          AgentTurnChanges(tools: changes),
        ],
      ]),
    );
  }
}

/// 选择文字: an answer as plain text, free to select a part of and copy, as
/// the ChatGPT app's 选择文本. 全部复制 in the bar takes all of it.
class AgentSelectTextScreen extends StatelessWidget {
  const AgentSelectTextScreen({super.key, required this.text});
  final String text;

  @override
  Widget build(BuildContext context) => Scaffold(
        backgroundColor: PbColors.bg,
        appBar: AppBar(
          title: const Text('选择文字'),
          actions: [
            TextButton(
              key: const ValueKey('agent-select-copy-all'),
              onPressed: () async {
                await Clipboard.setData(ClipboardData(text: text));
                if (context.mounted) {
                  ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                      const SnackBar(
                          content: Text('已复制全部'),
                          duration: Duration(seconds: 1)));
                }
              },
              child: const Text('全部复制'),
            ),
          ],
        ),
        body: SafeArea(
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 32),
            child: SelectableText(
              text,
              key: const ValueKey('agent-select-text'),
              style: const TextStyle(
                  color: PbColors.text, fontSize: 17, height: 1.7),
            ),
          ),
        ),
      );
}

/// The AI at work: what it is at, how long the turn has taken, and how to
/// stop it — "✻ 在写… 12 秒 · Esc 打断", as Claude Code says it.
class _WorkingLine extends StatefulWidget {
  const _WorkingLine(
      {required this.label, required this.startedAt, required this.ticking});
  final String label;
  final DateTime? startedAt;
  final bool ticking;

  @override
  State<_WorkingLine> createState() => _WorkingLineState();
}

class _WorkingLineState extends State<_WorkingLine> {
  Timer? _tick;

  @override
  void initState() {
    super.initState();
    if (widget.ticking) {
      _tick = Timer.periodic(const Duration(seconds: 1), (_) {
        if (mounted) setState(() {});
      });
    }
  }

  @override
  void dispose() {
    _tick?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final parts = [
      if (widget.startedAt case final at?)
        agentElapsed(DateTime.now().difference(at)),
      if (EnterToSend.enabled) 'Esc 打断',
    ];
    return Padding(
      padding: const EdgeInsets.only(top: 2, bottom: 12),
      child: Row(children: [
        const Text('✻', style: TextStyle(color: PbColors.amber, fontSize: 13)),
        const SizedBox(width: 8),
        Text(widget.label,
            style: const TextStyle(color: PbColors.amber, fontSize: 13)),
        if (parts.isNotEmpty) ...[
          const SizedBox(width: 8),
          Text(parts.join(' · '),
              style: const TextStyle(color: PbColors.text3, fontSize: 12)),
        ],
      ]),
    );
  }
}

/// Back down to what is being written, when the owner scrolled up.
class _ToBottomButton extends StatelessWidget {
  const _ToBottomButton({required this.unseen, required this.onTap});
  final bool unseen;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) => Material(
        key: const ValueKey('agent-to-bottom'),
        color: PbColors.surface2,
        shape: const StadiumBorder(side: BorderSide(color: PbColors.border)),
        elevation: 2,
        child: InkWell(
          customBorder: const StadiumBorder(),
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Icon(Icons.arrow_downward_rounded,
                  size: 15, color: unseen ? PbColors.amber : PbColors.text2),
              const SizedBox(width: 6),
              Text(unseen ? '有新内容' : '回到底部',
                  style: TextStyle(
                      color: unseen ? PbColors.amber : PbColors.text2,
                      fontSize: 12.5)),
            ]),
          ),
        ),
      );
}

/// The computer could not be reached: what went wrong, that it is being
/// tried again, and a button to try now.
class _ConnectionBanner extends StatelessWidget {
  const _ConnectionBanner(
      {required this.text, required this.retrying, required this.onRetry});
  final String text;
  final bool retrying;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) => Container(
        width: double.infinity,
        color: PbColors.surface2,
        padding: const EdgeInsets.fromLTRB(14, 2, 6, 2),
        child: Row(children: [
          const Icon(Icons.cloud_off_rounded, size: 15, color: PbColors.coral),
          const SizedBox(width: 8),
          Expanded(
            child: Text(retrying ? '$text，正在重连…' : text,
                style: const TextStyle(color: PbColors.coral, fontSize: 12.5)),
          ),
          TextButton(
            key: const ValueKey('agent-retry'),
            onPressed: onRetry,
            child: const Text('立即重试', style: TextStyle(fontSize: 12.5)),
          ),
        ]),
      );
}

/// What the AI waits on: allow or refuse a step, answer its questions, or
/// approve its plan. On a computer Enter allows and Esc refuses.
class _PendingCard extends StatefulWidget {
  const _PendingCard({
    super.key,
    required this.pending,
    required this.onAnswer,
    required this.onPlan,
    this.onAlways,
    this.autofocus = false,
  });

  final AgentPending pending;
  final Future<void> Function(bool allow, String message) onAnswer;

  /// Allows it and the same again for the rest of the conversation.
  final Future<void> Function()? onAlways;

  /// The plan is approved, to go ahead in this mode.
  final Future<void> Function(String mode) onPlan;

  /// Takes the keyboard when it shows (the box below was empty).
  final bool autofocus;

  @override
  State<_PendingCard> createState() => _PendingCardState();
}

class _PendingCardState extends State<_PendingCard> {
  final _answer = TextEditingController();
  final _reason = TextEditingController();
  late final List<AgentQuestion> _questions = widget.pending.questions;
  late final List<Set<String>> _picked = [
    for (final _ in _questions) <String>{}
  ];
  late final List<TextEditingController> _written = [
    for (final _ in _questions) TextEditingController()
  ];
  bool _busy = false;

  /// Writing what it should do instead of the step refused.
  bool _explaining = false;

  @override
  void dispose() {
    _answer.dispose();
    _reason.dispose();
    for (final c in _written) {
      c.dispose();
    }
    super.dispose();
  }

  Future<void> _run(Future<void> Function() action) async {
    if (_busy) return;
    setState(() => _busy = true);
    HapticFeedback.selectionClick();
    await action();
    if (mounted) setState(() => _busy = false);
  }

  Future<void> _go(bool allow, String message) =>
      _run(() => widget.onAnswer(allow, message));

  KeyEventResult _key(FocusNode _, KeyEvent e) {
    final p = widget.pending;
    if (e is! KeyDownEvent || p.isQuestion || p.isPlan || _busy) {
      return KeyEventResult.ignored;
    }
    if (e.logicalKey == LogicalKeyboardKey.enter ||
        e.logicalKey == LogicalKeyboardKey.numpadEnter) {
      _go(true, '');
      return KeyEventResult.handled;
    }
    if (e.logicalKey == LogicalKeyboardKey.escape) {
      _go(false, '');
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  @override
  Widget build(BuildContext context) {
    final p = widget.pending;
    final Widget body;
    final String title;
    if (p.isPlan) {
      title = '计划写好了，开始做吗？';
      body = _plan(p);
    } else if (p.isQuestion) {
      title = '它问你';
      body = _questionsView(p);
    } else {
      title = '它要${_verb(p.tool)}，允许吗？';
      body = _toolView(p);
    }
    return Focus(
      autofocus:
          widget.autofocus && EnterToSend.enabled && !p.isQuestion && !p.isPlan,
      onKeyEvent: _key,
      child: Container(
        margin: const EdgeInsets.fromLTRB(12, 0, 12, 8),
        padding: const EdgeInsets.fromLTRB(14, 12, 14, 10),
        decoration: BoxDecoration(
          color: PbColors.surface,
          borderRadius: BorderRadius.circular(PbRadii.row),
          border: Border.all(color: PbColors.amberTintBorder),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(title,
                style: const TextStyle(
                    color: PbColors.amber,
                    fontSize: 13,
                    fontWeight: FontWeight.w600)),
            const SizedBox(height: 6),
            body,
          ],
        ),
      ),
    );
  }

  Widget _toolView(AgentPending p) {
    final description = p.input['description']?.toString() ?? '';
    final changes =
        p.input['_truncated'] == true ? null : fileChanges(p.tool, p.input);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (description.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(bottom: 4),
            child: Text(description,
                style: const TextStyle(color: PbColors.text2, fontSize: 13)),
          ),
        SelectableText(p.summary.isEmpty ? p.tool : p.summary,
            maxLines: 8,
            style: const TextStyle(
                color: PbColors.text,
                fontSize: 14,
                height: 1.4,
                fontFamily: PbFonts.mono,
                fontFamilyFallback: PbFonts.monoFallback)),
        if (changes != null && changes.isNotEmpty)
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 280),
            child: SingleChildScrollView(
              child: FileChangeView(path: '', changes: changes),
            ),
          ),
        if (_explaining) ...[
          const SizedBox(height: 8),
          TextField(
            key: const ValueKey('agent-deny-reason'),
            controller: _reason,
            autofocus: true,
            minLines: 1,
            maxLines: 4,
            style: const TextStyle(color: PbColors.text, fontSize: 14),
            decoration: const InputDecoration(
                hintText: '告诉它该怎么做',
                hintStyle: TextStyle(color: PbColors.text3)),
            onSubmitted: (_) => _go(false, _reason.text.trim()),
          ),
        ],
        const SizedBox(height: 10),
        if (p.always.isNotEmpty && !_explaining && widget.onAlways != null)
          Align(
            alignment: Alignment.centerRight,
            child: TextButton.icon(
              key: const ValueKey('agent-allow-always'),
              onPressed: _busy ? null : () => _run(widget.onAlways!),
              icon: const Icon(Icons.done_all_rounded, size: 16),
              label:
                  Text(p.always, maxLines: 2, overflow: TextOverflow.ellipsis),
            ),
          ),
        Row(
          children: [
            if (EnterToSend.enabled && !_explaining)
              const Expanded(
                child: Text('回车允许 · Esc 拒绝',
                    style: TextStyle(color: PbColors.text3, fontSize: 12)),
              )
            else
              const Spacer(),
            if (_explaining)
              TextButton(
                key: const ValueKey('agent-deny-explained'),
                onPressed: _busy ? null : () => _go(false, _reason.text.trim()),
                style: TextButton.styleFrom(foregroundColor: PbColors.coral),
                child: const Text('拒绝并告诉它'),
              )
            else ...[
              TextButton(
                key: const ValueKey('agent-explain'),
                onPressed:
                    _busy ? null : () => setState(() => _explaining = true),
                child: const Text('告诉它怎么做'),
              ),
              TextButton(
                key: const ValueKey('agent-deny'),
                onPressed: _busy ? null : () => _go(false, ''),
                style: TextButton.styleFrom(foregroundColor: PbColors.coral),
                child: const Text('拒绝'),
              ),
            ],
            const SizedBox(width: 8),
            FilledButton(
              key: const ValueKey('agent-allow'),
              onPressed: _busy ? null : () => _go(true, ''),
              style: FilledButton.styleFrom(
                  backgroundColor: PbColors.amber,
                  foregroundColor: PbColors.onAmber),
              child: const Text('允许'),
            ),
          ],
        ),
      ],
    );
  }

  Widget _plan(AgentPending p) {
    final plan = p.input['plan']?.toString() ?? p.summary;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ConstrainedBox(
          constraints: const BoxConstraints(maxHeight: 320),
          child: SingleChildScrollView(child: AgentMarkdown(plan)),
        ),
        const SizedBox(height: 10),
        Wrap(
          alignment: WrapAlignment.end,
          spacing: 8,
          runSpacing: 6,
          children: [
            TextButton(
              key: const ValueKey('agent-plan-keep'),
              onPressed: _busy ? null : () => _go(false, '用户想继续规划，先不要动手。'),
              child: const Text('继续规划'),
            ),
            OutlinedButton(
              key: const ValueKey('agent-plan-default'),
              onPressed:
                  _busy ? null : () => _run(() => widget.onPlan('default')),
              child: const Text('开始做（逐项批准）'),
            ),
            FilledButton(
              key: const ValueKey('agent-plan-accept'),
              onPressed:
                  _busy ? null : () => _run(() => widget.onPlan('acceptEdits')),
              style: FilledButton.styleFrom(
                  backgroundColor: PbColors.amber,
                  foregroundColor: PbColors.onAmber),
              child: const Text('开始做（自动接受编辑）'),
            ),
          ],
        ),
      ],
    );
  }

  Widget _questionsView(AgentPending p) {
    if (_questions.isEmpty) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SelectableText(p.summary.isEmpty ? p.tool : p.summary,
              style: const TextStyle(
                  color: PbColors.text, fontSize: 14, height: 1.4)),
          _freeAnswer(),
        ],
      );
    }
    // One question with one answer to pick: a tap answers it.
    final quick = _questions.length == 1 && !_questions.first.multiSelect;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        for (var i = 0; i < _questions.length; i++) ...[
          if (i > 0) const SizedBox(height: 12),
          Text(_questions[i].question,
              style: const TextStyle(
                  color: PbColors.text, fontSize: 14, height: 1.4)),
          if (_questions[i].multiSelect)
            const Text('可以选多个',
                style: TextStyle(color: PbColors.text3, fontSize: 12)),
          const SizedBox(height: 6),
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: [
              for (final o in _questions[i].options)
                Tooltip(
                  message: o.description,
                  child: quick
                      ? ActionChip(
                          label: Text(o.label),
                          onPressed: _busy ? null : () => _go(false, o.label),
                        )
                      : FilterChip(
                          label: Text(o.label),
                          selected: _picked[i].contains(o.label),
                          onSelected: _busy
                              ? null
                              : (on) => setState(() {
                                    if (!_questions[i].multiSelect) {
                                      _picked[i].clear();
                                    }
                                    if (on) {
                                      _picked[i].add(o.label);
                                    } else {
                                      _picked[i].remove(o.label);
                                    }
                                  }),
                        ),
                ),
            ],
          ),
          if (!quick)
            TextField(
              controller: _written[i],
              style: const TextStyle(color: PbColors.text, fontSize: 14),
              decoration: const InputDecoration(
                  hintText: '或者自己写',
                  hintStyle: TextStyle(color: PbColors.text3)),
            ),
        ],
        if (quick)
          _freeAnswer()
        else
          Align(
            alignment: Alignment.centerRight,
            child: TextButton(
              key: const ValueKey('agent-answer'),
              onPressed: _busy
                  ? null
                  : () => _go(
                      false,
                      agentAnswerText(_questions, _picked,
                          [for (final c in _written) c.text])),
              child: const Text('回答'),
            ),
          ),
      ],
    );
  }

  Widget _freeAnswer() => Row(
        children: [
          Expanded(
            child: TextField(
              controller: _answer,
              style: const TextStyle(color: PbColors.text),
              decoration: const InputDecoration(
                  hintText: '写下你的回答',
                  hintStyle: TextStyle(color: PbColors.text3)),
              onSubmitted: (_) => _go(false, _answer.text.trim()),
            ),
          ),
          TextButton(
            key: const ValueKey('agent-answer'),
            onPressed: _busy ? null : () => _go(false, _answer.text.trim()),
            child: const Text('回答'),
          ),
        ],
      );

  static String _verb(String tool) => switch (tool) {
        'Bash' => '运行命令',
        'Write' => '写文件',
        'Edit' || 'MultiEdit' || 'NotebookEdit' => '改文件',
        'WebFetch' => '打开网页',
        'WebSearch' => '上网搜索',
        _ => '用 ${agentToolLabel(tool)}',
      };
}

/// A row of the conversation takes the whole width, however short what is
/// in it: the AI's words start at the left, the owner's end at the right,
/// and nothing sits in the middle.
class _Column extends StatelessWidget {
  const _Column({required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context) => SizedBox(
        width: double.infinity,
        child: Align(alignment: Alignment.centerLeft, child: child),
      );
}

/// The box at the bottom of a conversation, as in the Claude Code desktop
/// app: the text, the permission mode, send and interrupt. On a computer
/// Enter sends, Shift+Enter starts a new line, Esc interrupts and ↑ brings
/// back what was sent before.
/// A finger held on the box and pulled down puts the keyboard away, so the
/// conversation gets the screen back. It reads the raw pointer, so the
/// field's own dragging (moving the cursor, selecting, scrolling a long
/// message) still works; [distance] down, mostly straight, is a pull.
class SwipeDownHidesKeyboard extends StatefulWidget {
  const SwipeDownHidesKeyboard(
      {super.key, required this.child, this.distance = 30});
  final Widget child;
  final double distance;

  @override
  State<SwipeDownHidesKeyboard> createState() => _SwipeDownHidesKeyboardState();
}

class _SwipeDownHidesKeyboardState extends State<SwipeDownHidesKeyboard> {
  Offset? _start;

  void _move(PointerMoveEvent e) {
    final start = _start;
    if (start == null) return;
    final d = e.position - start;
    if (d.dy >= widget.distance && d.dy > d.dx.abs() * 1.5) {
      _start = null; // once per pull
      FocusManager.instance.primaryFocus?.unfocus();
    }
  }

  @override
  Widget build(BuildContext context) => Listener(
        onPointerDown: (e) => _start = e.position,
        onPointerMove: _move,
        onPointerUp: (_) => _start = null,
        onPointerCancel: (_) => _start = null,
        child: widget.child,
      );
}

class AgentComposer extends StatelessWidget {
  const AgentComposer({
    super.key,
    required this.controller,
    this.files,
    required this.sending,
    required this.busy,
    required this.mode,
    required this.onMode,
    required this.onSend,
    required this.onInterrupt,
    this.history = const [],
    this.loadCommands,
    this.loadPaths,
    this.hint,
    this.autofocus = false,
    this.transcribe,
    this.chips = const [],
  });

  /// More choices beside the mode: the model, the host.
  final List<Widget> chips;

  final TextEditingController controller;

  /// The files to go with the message; null where none can be sent.
  final AgentAttachments? files;
  final bool sending;
  final bool busy;
  final String? mode;
  final ValueChanged<String>? onMode;
  final VoidCallback onSend;
  final VoidCallback onInterrupt;

  /// What was sent in this conversation, oldest first.
  final List<String> history;

  /// Fetches the slash commands typing / offers; null offers none.
  final Future<List<AgentCommand>> Function()? loadCommands;

  /// Fetches the project's files typing @ offers; null offers none.
  final Future<List<String>> Function(String query)? loadPaths;
  final String? hint;
  final bool autofocus;

  /// Turns speech into text for the microphone button; null is
  /// [AgentDictation.transcriber], which a computer has none of.
  final AgentTranscriber? transcribe;

  @override
  Widget build(BuildContext context) {
    return SwipeDownHidesKeyboard(child: _box(context));
  }

  Widget _box(BuildContext context) {
    final dictate = transcribe ?? AgentDictation.transcriber;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 14),
      child: Container(
        padding: const EdgeInsets.fromLTRB(16, 12, 10, 8),
        decoration: BoxDecoration(
          color: PbColors.surface,
          borderRadius: BorderRadius.circular(18),
          border: Border.all(color: PbColors.hairline),
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (files != null) AgentAttachmentStrip(files: files!),
            EnterToSend(
              controller: controller,
              onSend: onSend,
              onEscape: busy ? onInterrupt : null,
              history: history,
              child: AgentSlashMenu(
                controller: controller,
                load: loadCommands,
                child: AgentMentionMenu(
                  controller: controller,
                  load: loadPaths,
                  child: AgentPasteFiles(
                    files: files,
                    child: TextField(
                      key: const ValueKey('agent-input'),
                      controller: controller,
                      autofocus: autofocus,
                      minLines: 1,
                      maxLines: 10,
                      style: const TextStyle(
                          color: PbColors.text, fontSize: 15, height: 1.45),
                      decoration: InputDecoration(
                        isCollapsed: true,
                        hintText:
                            busy ? 'Claude 在做，这条会排在后面…' : hint ?? '回复 Claude…',
                        hintStyle: const TextStyle(color: PbColors.text3),
                        // The box around is the field: none of the theme's
                        // fill and outline inside it.
                        filled: false,
                        border: InputBorder.none,
                        enabledBorder: InputBorder.none,
                        focusedBorder: InputBorder.none,
                      ),
                    ),
                  ),
                ),
              ),
            ),
            const SizedBox(height: 10),
            Row(
              children: [
                if (files != null) ...[
                  _AttachButton(files: files!),
                  const SizedBox(width: 6),
                ],
                if (mode != null || chips.isNotEmpty)
                  Flexible(
                    child: Align(
                      alignment: Alignment.centerLeft,
                      child: Wrap(
                        spacing: 6,
                        runSpacing: 6,
                        children: [
                          if (mode != null)
                            AgentModeChip(mode: mode!, onChanged: onMode),
                          ...chips,
                        ],
                      ),
                    ),
                  )
                else
                  const Spacer(),
                const SizedBox(width: 8),
                if (dictate != null) ...[
                  AgentDictateButton(
                      controller: controller, transcribe: dictate),
                  const SizedBox(width: 8),
                ],
                if (busy) ...[
                  _RoundButton(
                    key: const ValueKey('agent-interrupt'),
                    tooltip: EnterToSend.enabled ? '打断这一轮（Esc）' : '打断这一轮',
                    icon: Icons.stop_rounded,
                    color: PbColors.surface2,
                    iconColor: PbColors.text,
                    onTap: onInterrupt,
                  ),
                  const SizedBox(width: 8),
                ],
                // Dim until there is something to send.
                ListenableBuilder(
                  listenable:
                      Listenable.merge([controller, if (files != null) files!]),
                  builder: (_, __) {
                    final empty = controller.text.trim().isEmpty &&
                        (files?.files.isEmpty ?? true);
                    return _RoundButton(
                      key: const ValueKey('agent-send'),
                      tooltip: EnterToSend.enabled ? '发送（回车）' : '发送',
                      icon: Icons.arrow_upward_rounded,
                      color: empty ? PbColors.surface2 : PbColors.amber,
                      iconColor: empty ? PbColors.text3 : PbColors.onAmber,
                      working: sending,
                      onTap: sending ? null : onSend,
                    );
                  },
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// Adds pictures or files to the message.
class _AttachButton extends StatelessWidget {
  const _AttachButton({required this.files});
  final AgentAttachments files;

  @override
  Widget build(BuildContext context) => _RoundButton(
        key: const ValueKey('agent-attach'),
        tooltip: EnterToSend.enabled ? '添加图片或文件（也可以直接粘贴）' : '添加图片或文件',
        icon: Icons.add_rounded,
        color: PbColors.surface2,
        iconColor: PbColors.text,
        onTap: () async {
          final picked = await pickAgentFiles(context);
          final why = files.add(picked);
          if (why != null && context.mounted) {
            ScaffoldMessenger.of(context)
                .showSnackBar(SnackBar(content: Text(why)));
          }
        },
      );
}

class _RoundButton extends StatelessWidget {
  const _RoundButton({
    super.key,
    required this.tooltip,
    required this.icon,
    required this.color,
    required this.iconColor,
    required this.onTap,
    this.working = false,
  });

  final String tooltip;
  final IconData icon;
  final Color color;
  final Color iconColor;
  final VoidCallback? onTap;
  final bool working;

  @override
  Widget build(BuildContext context) => Tooltip(
        message: tooltip,
        child: Material(
          color: color,
          shape: const CircleBorder(),
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: onTap,
            child: SizedBox(
              width: 32,
              height: 32,
              child: working
                  ? Padding(
                      padding: const EdgeInsets.all(8),
                      child: CircularProgressIndicator(
                          strokeWidth: 2, color: iconColor))
                  : Icon(icon, size: 18, color: iconColor),
            ),
          ),
        ),
      );
}

/// Asks the owner for a conversation's new name; null when they cancel or
/// leave it unchanged.
Future<String?> askAgentThreadName(BuildContext context, String current) =>
    showDialog<String>(
      context: context,
      builder: (_) => _RenameDialog(current: current),
    );

class _RenameDialog extends StatefulWidget {
  const _RenameDialog({required this.current});
  final String current;

  @override
  State<_RenameDialog> createState() => _RenameDialogState();
}

class _RenameDialogState extends State<_RenameDialog> {
  late final _ctl = TextEditingController(text: widget.current)
    ..selection =
        TextSelection(baseOffset: 0, extentOffset: widget.current.length);

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  void _done() {
    final name = _ctl.text.trim();
    Navigator.pop(
        context, name.isEmpty || name == widget.current ? null : name);
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
        backgroundColor: PbColors.surface,
        title: const Text('改名', style: TextStyle(color: PbColors.text)),
        content: TextField(
          key: const ValueKey('agent-rename-input'),
          controller: _ctl,
          autofocus: true,
          maxLength: 60,
          style: const TextStyle(color: PbColors.text),
          decoration: const InputDecoration(hintText: '给这个对话起个名字'),
          onSubmitted: (_) => _done(),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context), child: const Text('取消')),
          TextButton(
              key: const ValueKey('agent-rename-save'),
              onPressed: _done,
              child: const Text('保存')),
        ],
      );
}
