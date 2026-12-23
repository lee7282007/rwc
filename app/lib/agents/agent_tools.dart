import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'agent_models.dart';
import 'agent_rich.dart';

// The tools the AI uses, drawn the way Claude Code's desktop app draws
// them: one quiet line each, with the tool's own picture of what it did
// (a command and its output, a file's diff), and runs of them folded into
// one line that says what they came to.

IconData agentToolIcon(String tool) => switch (tool) {
      'Bash' ||
      'BashOutput' ||
      'KillShell' ||
      'KillBash' =>
        Icons.terminal_rounded,
      'Read' || 'NotebookRead' => Icons.description_outlined,
      'Edit' || 'MultiEdit' || 'NotebookEdit' => Icons.edit_outlined,
      'Write' => Icons.note_add_outlined,
      'Grep' || 'Glob' || 'LS' => Icons.search_rounded,
      'WebFetch' => Icons.public_rounded,
      'WebSearch' => Icons.travel_explore_rounded,
      'Task' || 'Agent' => Icons.account_tree_outlined,
      'TodoWrite' => Icons.checklist_rounded,
      _ when tool.startsWith('mcp__') => Icons.extension_outlined,
      _ => Icons.build_outlined,
    };

/// The tool's name as the owner reads it. An MCP tool goes by its own name
/// and its server's: mcp__rwc__list_memos → rwc · list_memos.
String agentToolLabel(String tool) {
  if (tool.startsWith('mcp__')) {
    final parts = tool.substring(5).split('__');
    return parts.length >= 2
        ? '${parts[0]} · ${parts.sublist(1).join('_')}'
        : tool;
  }
  return switch (tool) {
    'Bash' => '运行',
    'BashOutput' => '查看输出',
    'KillShell' || 'KillBash' => '停止命令',
    'Read' || 'NotebookRead' => '读取',
    'Edit' || 'MultiEdit' || 'NotebookEdit' => '修改',
    'Write' => '写入',
    'Grep' => '搜索',
    'Glob' => '找文件',
    'LS' => '列目录',
    'WebFetch' => '打开网页',
    'WebSearch' => '搜索网页',
    'Task' || 'Agent' => '子任务',
    'TodoWrite' => '任务清单',
    _ => tool,
  };
}

const _monoStyle = TextStyle(
    fontFamily: PbFonts.mono,
    fontFamilyFallback: PbFonts.monoFallback,
    fontSize: 12,
    height: 1.45);

/// One tool call: its line, and what it did beneath.
class AgentToolView extends StatefulWidget {
  const AgentToolView(
      {super.key, required this.tool, this.compact = false, this.live = true});
  final AgentToolItem tool;

  /// False where the turn has ended: a call left without a result is not
  /// running.
  final bool live;

  /// A row in a work block: one line until tapped, with a spinner while it
  /// runs and a cross when it failed.
  final bool compact;

  @override
  State<AgentToolView> createState() => _AgentToolViewState();
}

class _AgentToolViewState extends State<AgentToolView> {
  bool _open = false;

  @override
  Widget build(BuildContext context) {
    final t = widget.tool;
    final compact = widget.compact;
    final running = t.output == null;
    final stalled = running && compact && !widget.live;
    final truncated = t.input['_truncated'] == true;
    final changes = truncated ? null : fileChanges(t.tool, t.input);
    final todos = t.tool == 'TodoWrite' && !truncated ? todosOf(t.input) : null;
    // A file change and the task list show themselves; a tap shows the raw
    // arguments instead. Anything else opens on a tap.
    final rich = (changes != null && changes.isNotEmpty) ||
        (todos != null && todos.isNotEmpty);
    final bash = t.tool == 'Bash' && !truncated;
    final output = t.output ?? '';
    return Padding(
      padding: EdgeInsets.only(bottom: compact ? 0 : 6),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          InkWell(
            borderRadius: BorderRadius.circular(8),
            onTap: () => setState(() => _open = !_open),
            child: Padding(
              padding: EdgeInsets.symmetric(
                  horizontal: 2, vertical: compact ? 3 : 4),
              child: Row(
                children: [
                  Icon(agentToolIcon(t.tool),
                      size: compact ? 14 : 15,
                      color: running && !stalled
                          ? PbColors.amber
                          : (t.isError ? PbColors.coral : PbColors.text3)),
                  const SizedBox(width: 8),
                  // An MCP tool's name runs long: it gives way to the
                  // summary on a phone.
                  ConstrainedBox(
                    constraints: const BoxConstraints(maxWidth: 150),
                    child: Text(agentToolLabel(t.tool),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text2,
                            fontSize: 13,
                            fontWeight: FontWeight.w600)),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(t.summary,
                        maxLines: _open ? 6 : 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text3,
                            fontSize: 12.5,
                            fontFamily: PbFonts.mono,
                            fontFamilyFallback: PbFonts.monoFallback)),
                  ),
                  if (compact) ...[
                    if (stalled)
                      const Icon(Icons.more_horiz_rounded,
                          size: 14, color: PbColors.text3)
                    else if (running)
                      const SizedBox(
                          width: 10,
                          height: 10,
                          child: CircularProgressIndicator(
                              strokeWidth: 1.5, color: PbColors.amber))
                    else if (t.isError)
                      const Icon(Icons.close_rounded,
                          size: 14, color: PbColors.coral),
                    const SizedBox(width: 4),
                  ] else if (running)
                    const Text('进行中',
                        style: TextStyle(color: PbColors.amber, fontSize: 12))
                  else if (t.isError)
                    const Text('出错',
                        style: TextStyle(color: PbColors.coral, fontSize: 12)),
                  Icon(_open ? Icons.expand_less : Icons.expand_more,
                      size: 18, color: PbColors.text3),
                ],
              ),
            ),
          ),
          if (t.children.isNotEmpty)
            SubagentView(
                key: ValueKey('subagent-${t.id}'),
                tools: t.children,
                running: running,
                open: _open),
          if (rich && (compact ? _open : !_open)) ...[
            if (changes != null)
              FileChangeView(
                  path: t.input['file_path']?.toString() ?? '',
                  changes: changes),
            if (todos != null) TodoListView(todos),
            if (t.isError && output.isNotEmpty) ToolOutputView(output),
          ] else if (bash &&
              (_open || (!compact && t.isError && output.isNotEmpty)))
            TerminalView(
                command: t.input['command']?.toString() ?? t.summary,
                output: output,
                error: t.isError)
          else if (_open) ...[
            if (!truncated && t.input.isNotEmpty)
              ToolOutputView(
                  const JsonEncoder.withIndent('  ').convert(t.input)),
            if (output.isNotEmpty) ToolOutputView(output, error: t.isError),
          ],
          if (truncated && _open)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text('参数太长，没有保存（${t.input['_size']} 字节）',
                  style: const TextStyle(color: PbColors.text3, fontSize: 12)),
            ),
        ],
      ),
    );
  }
}

/// What a subagent is doing, under its Task line: what it is on now and how
/// many steps it has taken, and each step once the Task is opened.
class SubagentView extends StatelessWidget {
  const SubagentView(
      {super.key,
      required this.tools,
      required this.running,
      required this.open});
  final List<AgentToolItem> tools;
  final bool running;
  final bool open;

  @override
  Widget build(BuildContext context) {
    final last = tools.last;
    final now = running && last.output == null
        ? '正在${agentToolLabel(last.tool)}'
            '${last.summary.isEmpty ? '' : ' ${_short(last.summary)}'}'
        : '';
    final line = [
      running ? '已经用了 ${tools.length} 次工具' : agentWorkSummary(tools),
      if (now.isNotEmpty) now,
    ].join(' · ');
    return Container(
      margin: const EdgeInsets.only(left: 7, top: 2),
      padding: const EdgeInsets.only(left: 12),
      decoration: const BoxDecoration(
          border: Border(left: BorderSide(color: PbColors.hairline, width: 2))),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 3),
            child: Text(line,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                    color: running ? PbColors.amber : PbColors.text3,
                    fontSize: 12)),
          ),
          if (open)
            for (final c in tools)
              AgentToolView(key: ValueKey('tool-${c.id}'), tool: c),
        ],
      ),
    );
  }

  /// The end of a path, the start of anything else.
  static String _short(String s) {
    final one = s.split('\n').first;
    if (one.startsWith('/') || one.contains('\\')) {
      return one.split(RegExp(r'[\\/]')).last;
    }
    return one.length > 40 ? '${one.substring(0, 40)}…' : one;
  }
}

/// A command and what it printed, as in a terminal. A long output shows
/// its last lines, and all of it on a tap.
class TerminalView extends StatefulWidget {
  const TerminalView(
      {super.key,
      required this.command,
      required this.output,
      this.error = false,
      this.tail = 8});
  final String command;
  final String output;
  final bool error;
  final int tail;

  @override
  State<TerminalView> createState() => _TerminalViewState();
}

class _TerminalViewState extends State<TerminalView> {
  bool _all = false;

  @override
  Widget build(BuildContext context) {
    final lines = widget.output.trimRight().split('\n');
    final hidden = _all ? 0 : (lines.length - widget.tail).clamp(0, 1 << 30);
    final shown = hidden > 0 ? lines.sublist(hidden) : lines;
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 4, bottom: 4),
      padding: const EdgeInsets.fromLTRB(10, 8, 10, 8),
      decoration: BoxDecoration(
        color: PbColors.bg,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(
            color: widget.error ? PbColors.coralBorder : PbColors.hairline),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text('\$ ${widget.command}',
              style: _monoStyle.copyWith(color: PbColors.text)),
          if (hidden > 0)
            InkWell(
              onTap: () => setState(() => _all = true),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 4),
                child: Text('…前面还有 $hidden 行，点开看全部',
                    style: const TextStyle(color: PbColors.cyan, fontSize: 12)),
              ),
            ),
          if (widget.output.trim().isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(shown.join('\n'),
                  style: _monoStyle.copyWith(
                      color: widget.error ? PbColors.coral : PbColors.text2)),
            ),
        ],
      ),
    );
  }
}

/// A tool's arguments or output in monospace, its start shown and the rest
/// on a tap when it is long.
class ToolOutputView extends StatefulWidget {
  const ToolOutputView(this.text,
      {super.key, this.error = false, this.note = false, this.head = 30});
  final String text;
  final bool error;
  final bool note;
  final int head;

  @override
  State<ToolOutputView> createState() => _ToolOutputViewState();
}

class _ToolOutputViewState extends State<ToolOutputView> {
  bool _all = false;

  @override
  Widget build(BuildContext context) {
    if (widget.note) {
      return Padding(
        padding: const EdgeInsets.only(top: 4),
        child: Text(widget.text,
            style: const TextStyle(color: PbColors.text3, fontSize: 12)),
      );
    }
    final lines = widget.text.split('\n');
    final more = _all ? 0 : lines.length - widget.head;
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 6),
      padding: const EdgeInsets.all(8),
      decoration: BoxDecoration(
          color: PbColors.bg, borderRadius: BorderRadius.circular(8)),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(more > 0 ? lines.take(widget.head).join('\n') : widget.text,
              style: _monoStyle.copyWith(
                  color: widget.error ? PbColors.coral : PbColors.text2)),
          if (more > 0)
            InkWell(
              onTap: () => setState(() => _all = true),
              child: Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text('展开其余 $more 行',
                    style: const TextStyle(color: PbColors.cyan, fontSize: 12)),
              ),
            ),
        ],
      ),
    );
  }
}

/// How many of its latest steps the turn under way shows.
const agentLiveSteps = 3;

/// The most an opened work block grows to before it scrolls: 18 rows.
const _maxWorkHeight = 18 * 26.0;

/// The AI's work between a message and its answer, as T3 Code's work log
/// draws it: one line saying how long it took and what it came to, opening
/// onto one row per step. The turn under way shows its latest steps under
/// a ticking line, and folds when the turn ends.
class AgentWorkView extends StatefulWidget {
  const AgentWorkView(
      {super.key,
      required this.work,
      this.live = false,
      this.startedAt,
      this.ticking = false});
  final AgentWorkItem work;

  /// The work of the turn under way.
  final bool live;

  /// When the turn under way started: what 工作中 counts from.
  final DateTime? startedAt;

  /// Counts the seconds while live (off where the screen is not polling).
  final bool ticking;

  @override
  State<AgentWorkView> createState() => _AgentWorkViewState();
}

class _AgentWorkViewState extends State<AgentWorkView> {
  /// Opened (or folded) by hand; false until the owner taps the line.
  bool _open = false;
  Timer? _tick;

  bool get _live => widget.live;

  @override
  void initState() {
    super.initState();
    _syncTick();
  }

  @override
  void didUpdateWidget(AgentWorkView old) {
    super.didUpdateWidget(old);
    _syncTick();
  }

  void _syncTick() {
    final want = _live && widget.ticking && widget.startedAt != null;
    if (want && _tick == null) {
      _tick = Timer.periodic(const Duration(seconds: 1), (_) {
        if (mounted) setState(() {});
      });
    } else if (!want) {
      _tick?.cancel();
      _tick = null;
    }
  }

  @override
  void dispose() {
    _tick?.cancel();
    super.dispose();
  }

  String _title() {
    final w = widget.work;
    final parts = <String>[];
    if (_live && w.running) parts.add('正在运行');
    if (w.summary.isNotEmpty) parts.add(w.summary);
    return parts.join(' · ');
  }

  @override
  Widget build(BuildContext context) {
    final w = widget.work;
    final live = _live;
    final errors = w.errors;
    // Folded until opened, live or not: the calls stay out of the text.
    final shown = _open ? w.steps : const <AgentItem>[];
    final rows = Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        for (final (i, s) in shown.indexed)
          _WorkStep(key: ValueKey('agent-step-$i'), step: s, live: live),
      ],
    );
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          InkWell(
            key: const ValueKey('agent-work'),
            borderRadius: BorderRadius.circular(8),
            onTap: () => setState(() => _open = !_open),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 2, vertical: 4),
              child: Row(children: [
                Icon(Icons.layers_outlined,
                    size: 15, color: live ? PbColors.amber : PbColors.text3),
                const SizedBox(width: 8),
                Flexible(
                  child: Text(_title(),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          color: PbColors.text2,
                          fontSize: 13,
                          fontWeight: FontWeight.w500)),
                ),
                if (errors > 0) ...[
                  const SizedBox(width: 8),
                  Text('$errors 处出错',
                      style:
                          const TextStyle(color: PbColors.coral, fontSize: 12)),
                ],
                if (live && EnterToSend.enabled) ...[
                  const SizedBox(width: 8),
                  const Text('Esc 打断',
                      style: TextStyle(color: PbColors.text3, fontSize: 12)),
                ],
                const SizedBox(width: 4),
                Icon(_open ? Icons.expand_less : Icons.expand_more,
                    size: 18, color: PbColors.text3),
              ]),
            ),
          ),
          if (shown.isNotEmpty)
            Container(
              margin: const EdgeInsets.only(left: 7, top: 2),
              padding: const EdgeInsets.only(left: 12),
              decoration: const BoxDecoration(
                  border: Border(
                      left: BorderSide(color: PbColors.hairline, width: 2))),
              child: _open
                  ? ConstrainedBox(
                      constraints:
                          const BoxConstraints(maxHeight: _maxWorkHeight),
                      child: SingleChildScrollView(primary: false, child: rows),
                    )
                  : rows,
            ),
        ],
      ),
    );
  }
}

/// One step in a work block: a thought, a tool call, or what was said on
/// the way.
class _WorkStep extends StatelessWidget {
  const _WorkStep({super.key, required this.step, required this.live});
  final AgentItem step;
  final bool live;

  @override
  Widget build(BuildContext context) => switch (step) {
        final AgentToolItem t =>
          AgentToolView(tool: t, compact: true, live: live),
        final AgentThinkingItem t => _ThoughtStep(t),
        AgentTextItem(:final text, :final streaming) => Padding(
            padding: const EdgeInsets.symmetric(vertical: 4),
            child: AgentMarkdown(text, streaming: streaming, quiet: true),
          ),
        _ => const SizedBox.shrink(),
      };
}

/// A thought: its first line, all of it on a tap.
class _ThoughtStep extends StatefulWidget {
  const _ThoughtStep(this.item);
  final AgentThinkingItem item;

  @override
  State<_ThoughtStep> createState() => _ThoughtStepState();
}

class _ThoughtStepState extends State<_ThoughtStep> {
  bool _open = false;

  @override
  Widget build(BuildContext context) {
    final text = widget.item.text.trim();
    final streaming = widget.item.streaming;
    final first = text.isEmpty ? '（内容未公开）' : text.split('\n').first;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        InkWell(
          borderRadius: BorderRadius.circular(6),
          onTap: text.isEmpty ? null : () => setState(() => _open = !_open),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 2, vertical: 3),
            child: Row(children: [
              Text('✻',
                  style: TextStyle(
                      color: streaming ? PbColors.amber : PbColors.text3,
                      fontSize: 13)),
              const SizedBox(width: 8),
              const Text('思考',
                  style: TextStyle(
                      color: PbColors.text2,
                      fontSize: 12.5,
                      fontWeight: FontWeight.w600)),
              const SizedBox(width: 8),
              if (!_open)
                Expanded(
                  child: Text(first,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          color: PbColors.text3, fontSize: 12.5)),
                ),
            ]),
          ),
        ),
        if (_open)
          Padding(
            padding: const EdgeInsets.only(left: 22, top: 2, bottom: 6),
            child: Text(text,
                style: const TextStyle(
                    color: PbColors.text3, fontSize: 13, height: 1.55)),
          ),
      ],
    );
  }
}
