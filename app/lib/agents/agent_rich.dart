import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:url_launcher/url_launcher.dart';

import '../theme/pb_theme.dart';
import 'agent_models.dart';

// How a conversation draws what the AI writes and does beyond plain text:
// its Markdown, a file change as a diff, and its task list — close to how
// Claude Code shows them on the computer.

// --- Markdown -------------------------------------------------------------

/// The AI's text drawn as Markdown: tables, code with its colours and a
/// copy button, links that open. Selectable where the page puts a
/// SelectionArea around it. While it is still being written the new text
/// fades in, so the chunks the node sends read as a stream.
class AgentMarkdown extends StatelessWidget {
  const AgentMarkdown(this.text,
      {super.key, this.streaming = false, this.quiet = false, this.onLinkTap});
  final String text;
  final bool streaming;

  /// Sees a tapped link first; true when it took it (e.g. a Wiki page's
  /// [[link]]), else the link opens as usual.
  final bool Function(String url)? onLinkTap;

  /// What was said on the way inside a work block: a step quieter than an answer.
  final bool quiet;

  /// Whether answers are drawn at a phone's reading size, as the ChatGPT
  /// app does: bigger text and headings, more room. Off on a computer.
  static bool get phone =>
      defaultTargetPlatform == TargetPlatform.iOS ||
      defaultTargetPlatform == TargetPlatform.android;

  static const base =
      TextStyle(color: PbColors.text, fontSize: 15, height: 1.65);
  static const phoneBase =
      TextStyle(color: PbColors.text, fontSize: 17, height: 1.7);
  static const quietBase =
      TextStyle(color: PbColors.text2, fontSize: 13.5, height: 1.55);

  // An answer is laid out like a document, as the ChatGPT app lays it out:
  // headings well above the text with room over them, a blank line's gap
  // between blocks, lists and quotes in the text's own colour (a quote is
  // set off by a grey bar alone), code in a rounded card with its language
  // and a copy button on top.
  static const _sheet = GptMarkdownStyleSheet(
    blockSpacing: 14,
    heading: HeadingStyle(
      padding: EdgeInsets.only(top: 12, bottom: 2),
      showDivider: false,
      dividerColor: PbColors.hairline,
      dividerThickness: 1,
      dividerPadding: EdgeInsets.only(top: 6),
    ),
    list: ListStyle(
      bulletColor: PbColors.text,
      bulletSize: 5,
      markerTextStyle: TextStyle(color: PbColors.text),
      gapAfterMarker: 10,
    ),
    link: LinkStyle(
        color: PbColors.cyan,
        hoverColor: PbColors.cyan,
        decoration: TextDecoration.underline),
    inlineCode: InlineCodeStyle(
      fontFamily: PbFonts.mono,
      fontFamilyFallback: PbFonts.monoFallback,
      fontSizeFactor: 0.92,
      color: PbColors.cyan,
      backgroundColor: PbColors.surface2,
      borderRadius: Radius.circular(4),
    ),
    codeBlock: CodeBlockStyle(
      backgroundColor: PbColors.surface,
      borderColor: PbColors.hairline,
      borderWidth: 1,
      borderRadius: Radius.circular(16),
      padding: EdgeInsets.fromLTRB(16, 4, 16, 16),
      headerPadding: EdgeInsets.fromLTRB(16, 10, 8, 0),
      fontFamily: PbFonts.mono,
      fontSize: 13.5,
      textColor: PbColors.text,
      showLanguageLabel: true,
      showCopyButton: true,
      languageStyle: TextStyle(
          color: PbColors.text2, fontSize: 13, fontWeight: FontWeight.w600),
      copyLabel: '复制',
      copiedLabel: '已复制',
      highlightWhileStreaming: false,
    ),
    table: TableStyle(
      borderColor: PbColors.border,
      headerBackground: PbColors.surface2,
      headerTextStyle: TextStyle(fontWeight: FontWeight.w600),
      cellPadding: EdgeInsets.symmetric(horizontal: 10, vertical: 6),
    ),
    blockQuote: BlockQuoteStyle(
      barColor: PbColors.border,
      barWidth: 4,
      barRadius: Radius.circular(2),
      padding: EdgeInsets.fromLTRB(16, 2, 0, 2),
      textStyle: TextStyle(color: PbColors.text),
    ),
    hr: HrStyle(color: PbColors.border, thickness: 1),
  );

  @override
  Widget build(BuildContext context) {
    if (text.trim().isEmpty) {
      return streaming
          ? Text('▍', style: quiet ? quietBase : base)
          : const SizedBox();
    }
    final style = quiet
        ? quietBase
        : phone
            ? phoneBase
            : base;
    // Headings in steps well above the text, in its colour. gpt_markdown
    // reads them from its own theme, not from Theme.textTheme. Inside a
    // work block (quiet) they stay a step smaller; on a phone they grow
    // with its bigger text.
    final k = quiet
        ? 0.9
        : phone
            ? 1.1
            : 1.0;
    TextStyle h(double size) => style.copyWith(
        fontSize: size * k,
        fontWeight: FontWeight.w700,
        height: 1.35,
        color: quiet ? PbColors.text2 : PbColors.text);
    return GptMarkdownTheme(
      gptThemeData: GptMarkdownThemeData(
        brightness: Brightness.dark,
        h1: h(21),
        h2: h(18.5),
        h3: h(16.5),
        h4: h(15.5),
        h5: h(15),
        h6: h(15),
        autoAddDividerLineAfterH1: !quiet,
        linkColor: PbColors.cyan,
        linkHoverColor: PbColors.cyan,
      ),
      child: GptMarkdown(
        agentLabelCodeFences(text),
        style: style,
        styleSheet: _sheet,
        html: false,
        animation:
            streaming ? GptMarkdownAnimation.fade : GptMarkdownAnimation.none,
        isStreaming: streaming,
        charactersPerSecond: 600,
        onLinkTap: (url, _) {
          if (onLinkTap?.call(url) == true) return;
          openAgentLink(context, url);
        },
      ),
    );
  }
}

/// Opens a link the AI wrote; when that fails, copies it.
Future<void> openAgentLink(BuildContext context, String url) async {
  final uri = Uri.tryParse(url);
  var opened = false;
  if (uri != null && uri.hasScheme) {
    try {
      opened = await launchUrl(uri, mode: LaunchMode.externalApplication);
    } catch (_) {}
  }
  if (opened) return;
  await Clipboard.setData(ClipboardData(text: url));
  if (context.mounted) {
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(const SnackBar(content: Text('链接已复制')));
  }
}

// --- A file change as a diff ------------------------------------------------

enum DiffOp { same, removed, added }

class DiffLine {
  final DiffOp op;
  final String text;
  const DiffLine(this.op, this.text);
}

/// The line diff from [before] to [after] (longest common subsequence).
/// Very long texts fall back to everything removed, then everything added.
List<DiffLine> lineDiff(String before, String after) {
  final a = before.isEmpty ? <String>[] : before.split('\n');
  final b = after.isEmpty ? <String>[] : after.split('\n');
  if (a.length * b.length > 250000) {
    return [
      for (final l in a) DiffLine(DiffOp.removed, l),
      for (final l in b) DiffLine(DiffOp.added, l),
    ];
  }
  final n = a.length, m = b.length;
  final lcs = List.generate(n + 1, (_) => List<int>.filled(m + 1, 0));
  for (var i = n - 1; i >= 0; i--) {
    for (var j = m - 1; j >= 0; j--) {
      lcs[i][j] = a[i] == b[j]
          ? lcs[i + 1][j + 1] + 1
          : (lcs[i + 1][j] >= lcs[i][j + 1] ? lcs[i + 1][j] : lcs[i][j + 1]);
    }
  }
  final out = <DiffLine>[];
  var i = 0, j = 0;
  while (i < n && j < m) {
    if (a[i] == b[j]) {
      out.add(DiffLine(DiffOp.same, a[i]));
      i++;
      j++;
    } else if (lcs[i + 1][j] >= lcs[i][j + 1]) {
      out.add(DiffLine(DiffOp.removed, a[i++]));
    } else {
      out.add(DiffLine(DiffOp.added, b[j++]));
    }
  }
  while (i < n) {
    out.add(DiffLine(DiffOp.removed, a[i++]));
  }
  while (j < m) {
    out.add(DiffLine(DiffOp.added, b[j++]));
  }
  return out;
}

/// The changes a file tool makes, from its input: Edit, MultiEdit, Write.
/// Null for any other tool.
List<List<DiffLine>>? fileChanges(String tool, Map<String, dynamic> input) {
  String s(Map m, String k) => m[k]?.toString() ?? '';
  switch (tool) {
    case 'Edit':
      return [lineDiff(s(input, 'old_string'), s(input, 'new_string'))];
    case 'MultiEdit':
      return [
        for (final e in (input['edits'] as List<dynamic>? ?? const []))
          if (e is Map) lineDiff(s(e, 'old_string'), s(e, 'new_string'))
      ];
    case 'Write':
      return [lineDiff('', s(input, 'content'))];
  }
  return null;
}

/// Lines added and removed across [changes].
({int added, int removed}) diffCounts(List<List<DiffLine>> changes) {
  var added = 0, removed = 0;
  for (final c in changes) {
    for (final l in c) {
      if (l.op == DiffOp.added) added++;
      if (l.op == DiffOp.removed) removed++;
    }
  }
  return (added: added, removed: removed);
}

/// A file a tool changes: its name, how many lines go in and out, and the
/// diff of each change.
class FileChangeView extends StatelessWidget {
  const FileChangeView(
      {super.key, required this.path, required this.changes, this.title});
  final String path;
  final List<List<DiffLine>> changes;

  /// Shown for the file instead of its name.
  final String? title;

  @override
  Widget build(BuildContext context) {
    final n = diffCounts(changes);
    final name = path.split(RegExp(r'[\\/]')).where((p) => p.isNotEmpty);
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 8),
      decoration: BoxDecoration(
        color: PbColors.bg,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (path.isNotEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(10, 7, 10, 2),
              child: Row(children: [
                Flexible(
                  child: Text(title ?? (name.isEmpty ? path : name.last),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          color: PbColors.text2,
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          fontFamily: PbFonts.mono,
                          fontFamilyFallback: PbFonts.monoFallback)),
                ),
                const SizedBox(width: 8),
                if (n.added > 0)
                  Text('+${n.added}',
                      style:
                          const TextStyle(color: PbColors.green, fontSize: 12)),
                if (n.added > 0 && n.removed > 0) const SizedBox(width: 6),
                if (n.removed > 0)
                  Text('−${n.removed}',
                      style:
                          const TextStyle(color: PbColors.coral, fontSize: 12)),
              ]),
            ),
          for (final c in changes) DiffView(c, framed: false),
        ],
      ),
    );
  }
}

/// Red and green lines with their line numbers, like a diff on the
/// computer. A long one shows its start, and the rest on a tap.
class DiffView extends StatefulWidget {
  const DiffView(this.lines,
      {super.key, this.maxLines = 400, this.folded = 20, this.framed = true});
  final List<DiffLine> lines;

  /// Never more than this many, however far it is opened.
  final int maxLines;

  /// How many lines show before it is opened.
  final int folded;

  /// Drawn in its own box; off inside a [FileChangeView].
  final bool framed;

  @override
  State<DiffView> createState() => _DiffViewState();
}

class _DiffViewState extends State<DiffView> {
  bool _all = false;

  static const _mono = TextStyle(
      fontFamily: PbFonts.mono,
      fontFamilyFallback: PbFonts.monoFallback,
      fontSize: 12,
      height: 1.45);

  @override
  Widget build(BuildContext context) {
    final lines = widget.lines;
    final cap = _all ? widget.maxLines : widget.folded;
    final shown = lines.length > cap ? lines.sublist(0, cap) : lines;
    // Old and new line numbers, as a diff on the computer counts them.
    final numbers = <String>[];
    var a = 0, b = 0;
    for (final l in shown) {
      switch (l.op) {
        case DiffOp.same:
          a++;
          b++;
          numbers.add('$b');
        case DiffOp.removed:
          a++;
          numbers.add('$a');
        case DiffOp.added:
          b++;
          numbers.add('$b');
      }
    }
    final gutter = 10.0 + 7.5 * '${a > b ? a : b}'.length;
    final hidden = lines.length - shown.length;
    return Container(
      width: double.infinity,
      margin: widget.framed ? const EdgeInsets.only(top: 8) : EdgeInsets.zero,
      padding: const EdgeInsets.symmetric(vertical: 6),
      decoration: widget.framed
          ? BoxDecoration(
              color: PbColors.bg, borderRadius: BorderRadius.circular(8))
          : null,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                for (var i = 0; i < shown.length; i++)
                  Container(
                    color: switch (shown[i].op) {
                      DiffOp.removed => const Color(0x33FF8B73),
                      DiffOp.added => const Color(0x337FD8A6),
                      DiffOp.same => null,
                    },
                    padding: const EdgeInsets.only(right: 10),
                    child: Row(children: [
                      SizedBox(
                        width: gutter,
                        child: Text(numbers[i],
                            textAlign: TextAlign.right,
                            style: _mono.copyWith(
                                color: PbColors.text3.withValues(alpha: 0.6))),
                      ),
                      const SizedBox(width: 8),
                      Text(
                          '${switch (shown[i].op) {
                            DiffOp.removed => '-',
                            DiffOp.added => '+',
                            DiffOp.same => ' ',
                          }} ${shown[i].text}',
                          style: _mono.copyWith(
                              color: switch (shown[i].op) {
                            DiffOp.removed => PbColors.coral,
                            DiffOp.added => PbColors.green,
                            DiffOp.same => PbColors.text3,
                          })),
                    ]),
                  ),
              ],
            ),
          ),
          if (hidden > 0)
            InkWell(
              onTap: _all || lines.length <= widget.folded
                  ? null
                  : () => setState(() => _all = true),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 4, 10, 0),
                child: Text(_all ? '……还有 $hidden 行' : '展开其余 $hidden 行',
                    style: TextStyle(
                        color: _all ? PbColors.text3 : PbColors.cyan,
                        fontSize: 12)),
              ),
            ),
        ],
      ),
    );
  }
}

// --- The task list ----------------------------------------------------------

class AgentTodo {
  final String content;
  final String activeForm;

  /// pending, in_progress or completed.
  final String status;
  const AgentTodo(this.content, this.activeForm, this.status);
}

/// The tasks a TodoWrite call sets.
List<AgentTodo> todosOf(Map<String, dynamic> input) => [
      for (final t in (input['todos'] as List<dynamic>? ?? const []))
        if (t is Map)
          AgentTodo(t['content']?.toString() ?? '',
              t['activeForm']?.toString() ?? '', t['status']?.toString() ?? '')
    ];

/// The task list as a checklist: done struck through, the current one
/// highlighted.
class TodoListView extends StatelessWidget {
  const TodoListView(this.todos, {super.key});
  final List<AgentTodo> todos;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(top: 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            for (final t in todos)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Icon(
                          switch (t.status) {
                            'completed' => Icons.check_box,
                            'in_progress' => Icons.play_arrow_rounded,
                            _ => Icons.check_box_outline_blank,
                          },
                          size: 16,
                          color: switch (t.status) {
                            'completed' => PbColors.green,
                            'in_progress' => PbColors.amber,
                            _ => PbColors.text3,
                          }),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                            t.status == 'in_progress' && t.activeForm.isNotEmpty
                                ? t.activeForm
                                : t.content,
                            style: TextStyle(
                                fontSize: 13,
                                height: 1.4,
                                color: t.status == 'completed'
                                    ? PbColors.text3
                                    : PbColors.text,
                                fontWeight: t.status == 'in_progress'
                                    ? FontWeight.w600
                                    : FontWeight.w400,
                                decoration: t.status == 'completed'
                                    ? TextDecoration.lineThrough
                                    : null)),
                      ),
                    ]),
              ),
          ],
        ),
      );
}

// --- Thinking ---------------------------------------------------------------

/// The model's thinking: one quiet line, the whole of it on a tap.
class ThinkingView extends StatefulWidget {
  const ThinkingView(this.text, {super.key, this.streaming = false});
  final String text;

  /// Still being written: shown open, as it comes.
  final bool streaming;

  @override
  State<ThinkingView> createState() => _ThinkingViewState();
}

class _ThinkingViewState extends State<ThinkingView> {
  bool _open = false;

  @override
  Widget build(BuildContext context) {
    final text = widget.text.trim();
    if (text.isEmpty) {
      // The model thought but did not share what: say only that.
      return const Padding(
        padding: EdgeInsets.only(bottom: 12),
        child: Row(children: [
          Text('✻', style: TextStyle(color: PbColors.text3, fontSize: 13)),
          SizedBox(width: 8),
          Text('思考了（内容未公开）',
              style: TextStyle(color: PbColors.text3, fontSize: 13)),
        ]),
      );
    }
    final open = _open || widget.streaming;
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          InkWell(
            borderRadius: BorderRadius.circular(6),
            onTap:
                widget.streaming ? null : () => setState(() => _open = !_open),
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: Row(children: [
                Text('✻',
                    style: TextStyle(
                        color:
                            widget.streaming ? PbColors.amber : PbColors.text3,
                        fontSize: 13)),
                const SizedBox(width: 8),
                Text(widget.streaming ? '思考中…' : '思考过程',
                    style: const TextStyle(
                        color: PbColors.text2,
                        fontSize: 13,
                        fontWeight: FontWeight.w500)),
                const SizedBox(width: 8),
                if (!open)
                  Expanded(
                    child: Text(text.split('\n').first,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text3,
                            fontSize: 13,
                            fontStyle: FontStyle.italic)),
                  )
                else
                  const Spacer(),
                if (!widget.streaming)
                  Icon(open ? Icons.expand_less : Icons.expand_more,
                      size: 16, color: PbColors.text3),
              ]),
            ),
          ),
          if (open)
            Container(
              margin: const EdgeInsets.only(left: 5, top: 4),
              padding: const EdgeInsets.only(left: 14),
              decoration: const BoxDecoration(
                  border: Border(
                      left: BorderSide(color: PbColors.hairline, width: 2))),
              child: Text(text,
                  style: const TextStyle(
                      color: PbColors.text3,
                      fontSize: 13,
                      height: 1.55,
                      fontStyle: FontStyle.italic)),
            ),
        ],
      ),
    );
  }
}

/// On a computer, Enter sends and Shift+Enter starts a new line, as in
/// Claude Code's desktop app. Enter that an input method is still using to
/// pick characters stays with it. Esc stops the turn under way, and ↑ in an
/// empty box (or one still holding a message brought back) brings back the
/// one sent before.
class EnterToSend extends StatelessWidget {
  const EnterToSend(
      {super.key,
      required this.controller,
      required this.onSend,
      this.onEscape,
      this.history = const [],
      required this.child});

  final TextEditingController controller;
  final VoidCallback onSend;

  /// Esc, when there is something to stop.
  final VoidCallback? onEscape;

  /// What was sent before, oldest first.
  final List<String> history;
  final Widget child;

  static bool get enabled => switch (defaultTargetPlatform) {
        TargetPlatform.macOS ||
        TargetPlatform.windows ||
        TargetPlatform.linux =>
          true,
        _ => false,
      };

  /// The message ↑ brings back after [current], or null when there is none.
  static String? previous(List<String> history, String current) {
    if (history.isEmpty) return null;
    if (current.isEmpty) return history.last;
    final at = history.lastIndexOf(current);
    if (at <= 0) return null;
    return history[at - 1];
  }

  @override
  Widget build(BuildContext context) {
    if (!enabled) return child;
    return Focus(
      canRequestFocus: false,
      skipTraversal: true,
      onKeyEvent: (_, e) {
        if (e is! KeyDownEvent) return KeyEventResult.ignored;
        final composing = controller.value.composing;
        if (composing.isValid && !composing.isCollapsed) {
          return KeyEventResult.ignored;
        }
        final key = e.logicalKey;
        if (key == LogicalKeyboardKey.escape && onEscape != null) {
          onEscape!();
          return KeyEventResult.handled;
        }
        if (key == LogicalKeyboardKey.arrowUp &&
            !HardwareKeyboard.instance.isShiftPressed) {
          final text = controller.text;
          if (text.isEmpty || history.contains(text)) {
            final prev = previous(history, text);
            if (prev != null) {
              controller.value = TextEditingValue(
                  text: prev,
                  selection: TextSelection.collapsed(offset: prev.length));
              return KeyEventResult.handled;
            }
          }
          return KeyEventResult.ignored;
        }
        if ((key != LogicalKeyboardKey.enter &&
                key != LogicalKeyboardKey.numpadEnter) ||
            HardwareKeyboard.instance.isShiftPressed) {
          return KeyEventResult.ignored;
        }
        onSend();
        return KeyEventResult.handled;
      },
      child: child,
    );
  }
}

IconData agentModeIcon(String mode) => switch (mode) {
      'auto' => Icons.auto_awesome_outlined,
      'default' => Icons.back_hand_outlined,
      'acceptEdits' => Icons.edit_note,
      'plan' => Icons.map_outlined,
      'bypassPermissions' => Icons.warning_amber_rounded,
      _ => Icons.tune,
    };

/// The permission mode under the input box, and the menu to change it.
/// The models a conversation can run on: '' is Claude Code's default.
const agentModels = [
  '',
  'claude-opus-5-5',
  'claude-sonnet-5-5',
  'claude-fable-5-2',
  'claude-haiku-5-5',
];

/// How hard the model thinks: Claude Code's --effort. A conversation with
/// none picked ('') thinks at medium, as the Claude app defaults to.
const agentEfforts = ['low', 'medium', 'high', 'xhigh', 'max'];

/// The effort a conversation thinks at: [e], or medium when none is picked.
String agentEffectiveEffort(String e) => e.isEmpty ? 'medium' : e;

String agentEffortLabel(String e) => switch (e) {
      '' => 'Medium',
      'low' => 'Low',
      'medium' => 'Medium',
      'high' => 'High',
      'xhigh' => 'Extra',
      'max' => 'Max',
      _ => e,
    };

String agentEffortHint(String e) => switch (e) {
      'low' => '最快，想得最少',
      'medium' => '推荐：快慢和质量的平衡',
      'high' => '想得更周全，慢一些',
      'xhigh' => '更深入，更耗额度',
      'max' => '最深入，额度消耗 3.5 倍以上',
      _ => '',
    };

String agentModelLabel(String m) {
  switch (m.toLowerCase()) {
    case '':
      return '默认模型';
    case 'opus':
      return 'Opus';
    case 'sonnet':
      return 'Sonnet';
    case 'haiku':
      return 'Haiku';
  }
  // A full model id, as Claude Code reports it: claude-opus-5-5 → Opus 5.5.
  final id = RegExp(
          r'^claude-(opus|sonnet|haiku|fable)-(\d+)(?:-(\d{1,2}))?(?:-|\[|$)')
      .firstMatch(m.toLowerCase());
  if (id == null) return m;
  final name = id[1]![0].toUpperCase() + id[1]!.substring(1);
  return id[3] == null ? '$name ${id[2]}' : '$name ${id[2]}.${id[3]}';
}

String agentModelHint(String m) {
  final l = m.toLowerCase();
  if (l.isEmpty) return '跟这台电脑上 Claude Code 的设置';
  if (l.contains('opus')) return '最强，最耗额度';
  if (l.contains('sonnet')) return '快，日常够用';
  if (l.contains('fable')) return '需要额外的用量额度';
  if (l.contains('haiku')) return '最快最省，适合简单的事';
  return '';
}

/// One choice of an [AgentPickChip].
class AgentPickOption {
  final String value;
  final String label;
  final String hint;
  final bool enabled;
  const AgentPickOption(this.value, this.label,
      {this.hint = '', this.enabled = true});
}

/// A chip under the message box that opens a menu: the model, the host.
class AgentPickChip extends StatelessWidget {
  const AgentPickChip({
    super.key,
    required this.icon,
    required this.label,
    required this.tooltip,
    required this.value,
    required this.options,
    this.onChanged,
  });
  final IconData icon;
  final String label;
  final String tooltip;
  final String value;
  final List<AgentPickOption> options;
  final ValueChanged<String>? onChanged;

  @override
  Widget build(BuildContext context) => PopupMenuButton<String>(
        tooltip: tooltip,
        enabled: onChanged != null,
        color: PbColors.surface2,
        position: PopupMenuPosition.over,
        onSelected: (v) {
          if (v != value) onChanged?.call(v);
        },
        itemBuilder: (_) => [
          for (final o in options)
            PopupMenuItem(
              key: ValueKey('pick-${o.value}'),
              value: o.value,
              enabled: o.enabled,
              child: SizedBox(
                width: 260,
                child: Row(children: [
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(o.label,
                            style: TextStyle(
                                color:
                                    o.enabled ? PbColors.text : PbColors.text3,
                                fontSize: 14)),
                        if (o.hint.isNotEmpty)
                          Text(o.hint,
                              style: const TextStyle(
                                  color: PbColors.text3, fontSize: 12)),
                      ],
                    ),
                  ),
                  if (o.value == value)
                    const Icon(Icons.check, size: 18, color: PbColors.amber),
                ]),
              ),
            ),
        ],
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(8),
            border: Border.all(color: PbColors.hairline),
          ),
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            Icon(icon, size: 15, color: PbColors.text2),
            const SizedBox(width: 6),
            Flexible(
              child: Text(label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style:
                      const TextStyle(color: PbColors.text2, fontSize: 12.5)),
            ),
            const Icon(Icons.arrow_drop_down, size: 18, color: PbColors.text3),
          ]),
        ),
      );
}

/// The model chip, for a conversation or a new one, as in the Claude
/// desktop app: the models, then how hard it thinks.
Widget agentModelChip(
  String model,
  ValueChanged<String>? onModel, {
  String effort = '',
  ValueChanged<String>? onEffort,
}) {
  PopupMenuItem<String> item(
          String value, String label, String hint, bool on) =>
      PopupMenuItem<String>(
        key: ValueKey('pick-$value'),
        value: value,
        child: SizedBox(
          width: 260,
          child: Row(children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(label,
                      style:
                          const TextStyle(color: PbColors.text, fontSize: 14)),
                  if (hint.isNotEmpty)
                    Text(hint,
                        style: const TextStyle(
                            color: PbColors.text3, fontSize: 12)),
                ],
              ),
            ),
            if (on) const Icon(Icons.check, size: 18, color: PbColors.amber),
          ]),
        ),
      );
  final current = agentEffectiveEffort(effort);
  final label = '${agentModelLabel(model)} · ${agentEffortLabel(current)}';
  return PopupMenuButton<String>(
    key: const ValueKey('agent-model'),
    tooltip: '模型和思考强度',
    enabled: onModel != null,
    color: PbColors.surface2,
    position: PopupMenuPosition.over,
    onSelected: (v) {
      if (v.startsWith('m:') && v.substring(2) != model) {
        onModel?.call(v.substring(2));
      } else if (v.startsWith('e:') && v.substring(2) != current) {
        onEffort?.call(v.substring(2));
      }
    },
    itemBuilder: (_) => [
      for (final m in {...agentModels, model})
        item('m:$m', agentModelLabel(m), agentModelHint(m), m == model),
      if (onEffort != null) ...[
        const PopupMenuDivider(),
        const PopupMenuItem<String>(
          enabled: false,
          height: 28,
          child: Text('思考强度',
              style: TextStyle(color: PbColors.text3, fontSize: 12)),
        ),
        for (final e in agentEfforts)
          item('e:$e', agentEffortLabel(e), agentEffortHint(e), e == current),
      ],
    ],
    child: Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        const Icon(Icons.auto_awesome_outlined,
            size: 15, color: PbColors.text2),
        const SizedBox(width: 6),
        Flexible(
          child: Text(label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(color: PbColors.text2, fontSize: 12.5)),
        ),
        const Icon(Icons.arrow_drop_down, size: 18, color: PbColors.text3),
      ]),
    ),
  );
}

class AgentModeChip extends StatelessWidget {
  const AgentModeChip({super.key, required this.mode, this.onChanged});
  final String mode;
  final ValueChanged<String>? onChanged;

  @override
  Widget build(BuildContext context) {
    final risky = mode == 'bypassPermissions';
    return PopupMenuButton<String>(
      key: const ValueKey('agent-mode'),
      tooltip: '权限模式',
      enabled: onChanged != null,
      color: PbColors.surface2,
      position: PopupMenuPosition.over,
      onSelected: (m) {
        if (m != mode) onChanged?.call(m);
      },
      itemBuilder: (_) => [
        for (final m in agentModes)
          PopupMenuItem(
            value: m,
            child: SizedBox(
              width: 280,
              child: Row(children: [
                Icon(agentModeIcon(m), size: 18, color: PbColors.text2),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(agentModeLabel(m),
                          style: const TextStyle(
                              color: PbColors.text, fontSize: 14)),
                      Text(agentModeHint(m),
                          style: const TextStyle(
                              color: PbColors.text3, fontSize: 12)),
                    ],
                  ),
                ),
                if (m == mode)
                  const Icon(Icons.check, size: 18, color: PbColors.amber),
              ]),
            ),
          ),
      ],
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(8),
          border: Border.all(color: PbColors.hairline),
        ),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          Icon(agentModeIcon(mode),
              size: 15, color: risky ? PbColors.coral : PbColors.text2),
          const SizedBox(width: 6),
          Flexible(
            child: Text(agentModeLabel(mode),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                    color: risky ? PbColors.coral : PbColors.text2,
                    fontSize: 12.5)),
          ),
          const Icon(Icons.arrow_drop_down, size: 18, color: PbColors.text3),
        ]),
      ),
    );
  }
}

/// How a code block's language is named on its card, as ChatGPT names it:
/// 「Bash」, 「Python」, 「Plain text」 for none. The highlighter looks the
/// name up in lower case, so these keep their highlighting.
const _codeNames = {
  '': 'Plain text',
  'text': 'Plain text',
  'txt': 'Plain text',
  'plain': 'Plain text',
  'plaintext': 'Plain text',
  'bash': 'Bash',
  'sh': 'Bash',
  'shell': 'Bash',
  'zsh': 'Bash',
  'console': 'Bash',
  'python': 'Python',
  'py': 'Python',
  'json': 'JSON',
  'yaml': 'YAML',
  'yml': 'YAML',
  'go': 'Go',
  'dart': 'Dart',
  'javascript': 'JavaScript',
  'js': 'JavaScript',
  'typescript': 'TypeScript',
  'ts': 'TypeScript',
  'html': 'HTML',
  'css': 'CSS',
  'sql': 'SQL',
  'xml': 'XML',
  'toml': 'TOML',
  'markdown': 'Markdown',
  'md': 'Markdown',
  'diff': 'Diff',
  'swift': 'Swift',
  'kotlin': 'Kotlin',
  'java': 'Java',
  'rust': 'Rust',
  'ruby': 'Ruby',
  'powershell': 'PowerShell',
  'ps1': 'PowerShell',
};

/// [md] with each code block's opening fence naming its language for the
/// card; closing fences and the code are left as they are.
String agentLabelCodeFences(String md) {
  if (!md.contains('```') && !md.contains('~~~')) return md;
  final fence = RegExp(r'^(\s*)(`{3,}|~{3,})(.*)$');
  String? open; // the fence of the block we are in
  final out = <String>[];
  for (final line in md.split('\n')) {
    final m = fence.firstMatch(line);
    if (m == null) {
      out.add(line);
      continue;
    }
    final marks = m[2]!;
    final rest = m[3]!.trim();
    if (open == null) {
      if (marks.startsWith('`') && rest.contains('`')) {
        out.add(line); // inline code that starts a line, not a fence
        continue;
      }
      open = marks;
      final tag = rest.split(RegExp(r'\s')).first;
      final name = _codeNames[tag.toLowerCase()] ??
          (tag.isEmpty
              ? 'Plain text'
              : tag[0].toUpperCase() + tag.substring(1));
      out.add('${m[1]}$marks$name');
    } else {
      if (marks[0] == open[0] && marks.length >= open.length && rest.isEmpty) {
        open = null;
      }
      out.add(line);
    }
  }
  return out.join('\n');
}
