import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../theme/pb_theme.dart';
import 'agent_models.dart';

/// The slash-command menu over the box, as in Claude Code: typing / lists
/// its commands and skills, narrowing as more is typed. A tap, Tab or Enter
/// puts the command in the box; ↑ ↓ move through the list and Esc closes it.
class AgentSlashMenu extends StatefulWidget {
  const AgentSlashMenu(
      {super.key,
      required this.controller,
      required this.load,
      required this.child});

  final TextEditingController controller;

  /// Fetches the commands; asked the first time / is typed.
  final Future<List<AgentCommand>> Function()? load;
  final Widget child;

  @override
  State<AgentSlashMenu> createState() => _AgentSlashMenuState();
}

class _AgentSlashMenuState extends State<AgentSlashMenu> {
  List<AgentCommand>? _all;
  bool _loading = false;
  int _sel = 0;
  String? _closedAt;
  String _last = '';

  @override
  void initState() {
    super.initState();
    widget.controller.addListener(_changed);
  }

  @override
  void didUpdateWidget(AgentSlashMenu old) {
    super.didUpdateWidget(old);
    if (old.controller != widget.controller) {
      old.controller.removeListener(_changed);
      widget.controller.addListener(_changed);
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_changed);
    super.dispose();
  }

  /// What follows the /, while the box holds only a command being typed.
  String? get _query {
    final t = widget.controller.text;
    if (!t.startsWith('/') || t.contains(RegExp(r'\s'))) return null;
    return t.substring(1);
  }

  List<AgentCommand> get _matches {
    final q = _query;
    final all = _all;
    if (q == null || all == null || _closedAt == widget.controller.text) {
      return const [];
    }
    return matchAgentCommands(all, q);
  }

  void _changed() {
    final text = widget.controller.text;
    if (text == _last) return;
    _last = text;
    if (_query != null &&
        widget.load != null &&
        !_loading &&
        (_all == null || (_all!.isEmpty && text == '/'))) {
      _fetch();
    }
    setState(() => _sel = 0);
  }

  Future<void> _fetch() async {
    _loading = true;
    try {
      final all = await widget.load!();
      if (mounted) setState(() => _all = all);
    } catch (_) {
      if (mounted) setState(() => _all = const []);
    } finally {
      _loading = false;
    }
  }

  void _pick(AgentCommand c) {
    final text = '/${c.name} ';
    widget.controller.value = TextEditingValue(
        text: text, selection: TextSelection.collapsed(offset: text.length));
  }

  KeyEventResult _key(FocusNode _, KeyEvent e) {
    if (e is! KeyDownEvent && e is! KeyRepeatEvent) {
      return KeyEventResult.ignored;
    }
    final m = _matches;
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
            !HardwareKeyboard.instance.isShiftPressed &&
            // Typed out in full: Enter sends it as it is.
            m[sel].name != _query)) {
      _pick(m[sel]);
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  @override
  Widget build(BuildContext context) {
    final m = _matches;
    final sel = m.isEmpty ? 0 : _sel.clamp(0, m.length - 1);
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (m.isNotEmpty)
          Container(
            key: const ValueKey('agent-slash-menu'),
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
                  _CommandRow(
                    key: ValueKey('slash-${m[i].name}'),
                    command: m[i],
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

class _CommandRow extends StatelessWidget {
  const _CommandRow(
      {super.key,
      required this.command,
      required this.selected,
      required this.onTap});
  final AgentCommand command;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = command;
    return InkWell(
      onTap: onTap,
      child: Container(
        color: selected ? PbColors.surface2 : null,
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.baseline,
          textBaseline: TextBaseline.alphabetic,
          children: [
            Flexible(
              flex: 2,
              child: Text.rich(
                TextSpan(children: [
                  TextSpan(
                      text: '/${c.name}',
                      style: const TextStyle(
                          color: PbColors.text, fontWeight: FontWeight.w600)),
                  if (c.argumentHint.isNotEmpty)
                    TextSpan(
                        text: ' ${c.argumentHint}',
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
            if (c.description.isNotEmpty) ...[
              const SizedBox(width: 10),
              Expanded(
                flex: 3,
                child: Text(c.description,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style:
                        const TextStyle(color: PbColors.text3, fontSize: 12.5)),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
