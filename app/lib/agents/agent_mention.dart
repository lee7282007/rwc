import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../theme/pb_theme.dart';

/// The @ being typed at the cursor: where it is, and what follows it. Null
/// when the cursor is not in one; an @ inside a word (an email) is not one.
({int at, String query})? agentMentionAt(TextEditingValue v) {
  final c = v.selection.isCollapsed ? v.selection.baseOffset : -1;
  if (c < 1 || c > v.text.length) return null;
  final before = v.text.substring(0, c);
  final at = before.lastIndexOf('@');
  if (at < 0) return null;
  final query = before.substring(at + 1);
  if (query.contains(RegExp(r'\s'))) return null;
  if (at > 0 && !RegExp(r'\s').hasMatch(before[at - 1])) return null;
  return (at: at, query: query);
}

/// @ in the box, as in Claude Code: the files and folders of the project,
/// narrowing as more is typed. A tap, Tab or Enter puts @path in the
/// message, which Claude reads; a folder is filled in for more to be typed
/// after it. Up and down move through the list and Esc closes it.
class AgentMentionMenu extends StatefulWidget {
  const AgentMentionMenu(
      {super.key,
      required this.controller,
      required this.load,
      required this.child});

  final TextEditingController controller;

  /// Fetches the paths that go with what follows the @; null offers none.
  final Future<List<String>> Function(String query)? load;
  final Widget child;

  @override
  State<AgentMentionMenu> createState() => _AgentMentionMenuState();
}

class _AgentMentionMenuState extends State<AgentMentionMenu> {
  /// The paths found, and the query they are for.
  List<String> _paths = const [];
  String? _for;
  int _sel = 0;
  String? _closedAt;
  Timer? _wait;
  int _asked = 0;

  @override
  void initState() {
    super.initState();
    widget.controller.addListener(_changed);
  }

  @override
  void didUpdateWidget(AgentMentionMenu old) {
    super.didUpdateWidget(old);
    if (old.controller != widget.controller) {
      old.controller.removeListener(_changed);
      widget.controller.addListener(_changed);
    }
  }

  @override
  void dispose() {
    _wait?.cancel();
    widget.controller.removeListener(_changed);
    super.dispose();
  }

  List<String> get _shown {
    if (widget.load == null ||
        _for == null ||
        _closedAt == widget.controller.text ||
        agentMentionAt(widget.controller.value) == null) {
      return const [];
    }
    return _paths;
  }

  void _changed() {
    final m = agentMentionAt(widget.controller.value);
    if (m == null || widget.load == null) {
      _wait?.cancel();
      if (_for != null) setState(() => _for = null);
      return;
    }
    if (m.query == _for) return;
    _wait?.cancel();
    // A short pause, so typing a name does not ask at every letter.
    _wait = Timer(
        Duration(milliseconds: _for == null ? 0 : 120), () => _fetch(m.query));
  }

  Future<void> _fetch(String query) async {
    final n = ++_asked;
    List<String> paths;
    try {
      paths = await widget.load!(query);
    } catch (_) {
      paths = const [];
    }
    if (!mounted || n != _asked) return;
    setState(() {
      _paths = paths;
      _for = query;
      _sel = 0;
    });
  }

  void _pick(String path) {
    final v = widget.controller.value;
    final m = agentMentionAt(v);
    if (m == null) return;
    final end = m.at + 1 + m.query.length;
    final insert = path.endsWith('/') ? '@$path' : '@$path ';
    final text = v.text.replaceRange(m.at, end, insert);
    widget.controller.value = TextEditingValue(
        text: text,
        selection: TextSelection.collapsed(offset: m.at + insert.length));
  }

  KeyEventResult _key(FocusNode _, KeyEvent e) {
    if (e is! KeyDownEvent && e is! KeyRepeatEvent) {
      return KeyEventResult.ignored;
    }
    final m = _shown;
    if (m.isEmpty) return KeyEventResult.ignored;
    final key = e.logicalKey;
    final sel = _sel.clamp(0, m.length - 1);
    if (key == LogicalKeyboardKey.arrowDown) {
      setState(() => _sel = (sel + 1) % m.length);
      return KeyEventResult.handled;
    }
    if (key == LogicalKeyboardKey.arrowUp) {
      setState(() => _sel = (sel - 1 + m.length) % m.length);
      return KeyEventResult.handled;
    }
    if (key == LogicalKeyboardKey.escape) {
      setState(() => _closedAt = widget.controller.text);
      return KeyEventResult.handled;
    }
    if (key == LogicalKeyboardKey.tab ||
        ((key == LogicalKeyboardKey.enter ||
                key == LogicalKeyboardKey.numpadEnter) &&
            !HardwareKeyboard.instance.isShiftPressed)) {
      _pick(m[sel]);
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  @override
  Widget build(BuildContext context) {
    final m = _shown;
    final sel = m.isEmpty ? 0 : _sel.clamp(0, m.length - 1);
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (m.isNotEmpty)
          Container(
            key: const ValueKey('agent-mention-menu'),
            constraints: const BoxConstraints(maxHeight: 280),
            margin: const EdgeInsets.only(bottom: 8),
            decoration: BoxDecoration(
              color: PbColors.bg,
              borderRadius: BorderRadius.circular(10),
              border: Border.all(color: PbColors.hairline),
            ),
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.symmetric(vertical: 4),
              children: [
                for (var i = 0; i < m.length; i++)
                  _PathRow(
                    key: ValueKey('mention-${m[i]}'),
                    path: m[i],
                    selected: i == sel,
                    onTap: () => _pick(m[i]),
                  ),
              ],
            ),
          ),
        Focus(
          canRequestFocus: false,
          skipTraversal: true,
          onKeyEvent: _key,
          child: widget.child,
        ),
      ],
    );
  }
}

class _PathRow extends StatelessWidget {
  const _PathRow(
      {super.key,
      required this.path,
      required this.selected,
      required this.onTap});
  final String path;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final folder = path.endsWith('/');
    final bare = folder ? path.substring(0, path.length - 1) : path;
    final cut = bare.lastIndexOf('/');
    final name = bare.substring(cut + 1) + (folder ? '/' : '');
    final dir = cut < 0 ? '' : bare.substring(0, cut + 1);
    return InkWell(
      onTap: onTap,
      child: Container(
        color: selected ? PbColors.surface2 : null,
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
        child: Row(children: [
          Icon(folder ? Icons.folder_outlined : Icons.description_outlined,
              size: 15, color: PbColors.text3),
          const SizedBox(width: 8),
          Expanded(
            child: Text.rich(
              TextSpan(children: [
                TextSpan(
                    text: name,
                    style: const TextStyle(
                        color: PbColors.text, fontWeight: FontWeight.w600)),
                if (dir.isNotEmpty)
                  TextSpan(
                      text: '  $dir',
                      style: const TextStyle(color: PbColors.text3)),
              ]),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                  fontSize: 13,
                  fontFamily: PbFonts.mono,
                  fontFamilyFallback: PbFonts.monoFallback),
            ),
          ),
        ]),
      ),
    );
  }
}
