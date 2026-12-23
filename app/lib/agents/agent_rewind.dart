import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'agent_models.dart';

/// What 从这里改 takes back.
enum AgentRewindChoice { files, conversation, both }

/// Asks what to take back to checkpoint [diff].cp: a dialog on a wide
/// window, a sheet from the bottom on a phone.
Future<AgentRewindChoice?> showAgentRewindChooser(
    BuildContext context, AgentCheckpointDiff diff) {
  final wide = MediaQuery.sizeOf(context).width >= 700;
  final body = AgentRewindChooser(
      diff: diff, onChoose: (c) => Navigator.of(context).pop(c));
  if (wide) {
    return showDialog<AgentRewindChoice>(
      context: context,
      builder: (_) => Dialog(
        backgroundColor: PbColors.surface,
        child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 460), child: body),
      ),
    );
  }
  return showModalBottomSheet<AgentRewindChoice>(
    context: context,
    isScrollControlled: true,
    backgroundColor: PbColors.surface,
    shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(top: Radius.circular(16))),
    builder: (_) => SafeArea(child: body),
  );
}

/// The chooser: what goes back, then the three ways to go back.
class AgentRewindChooser extends StatelessWidget {
  const AgentRewindChooser(
      {super.key, required this.diff, required this.onChoose});
  final AgentCheckpointDiff diff;
  final ValueChanged<AgentRewindChoice> onChoose;

  @override
  Widget build(BuildContext context) {
    final foreign = diff.foreign.toSet();
    final own = diff.files.where((f) => !foreign.contains(f.path)).toList();
    final others = diff.files.where((f) => foreign.contains(f.path)).toList();
    return Padding(
      padding: const EdgeInsets.fromLTRB(20, 18, 20, 14),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          const Text('从这里改',
              style: TextStyle(
                  color: PbColors.text,
                  fontSize: 16,
                  fontWeight: FontWeight.w600)),
          const SizedBox(height: 4),
          const Text('退回到这条消息发出之前',
              style: TextStyle(color: PbColors.text3, fontSize: 12.5)),
          const SizedBox(height: 12),
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 260),
            child: ListView(shrinkWrap: true, children: [
              if (diff.files.isEmpty)
                const Text('这之后没有改过文件',
                    style: TextStyle(color: PbColors.text2, fontSize: 13)),
              for (final f in own) _FileRow(f),
              if (others.isNotEmpty) ...[
                const SizedBox(height: 10),
                const Text('这些不是这个对话改的，也会被退回',
                    style: TextStyle(color: PbColors.coral, fontSize: 12)),
                for (final f in others) _FileRow(f),
              ],
            ]),
          ),
          if (diff.legacy) ...[
            const SizedBox(height: 10),
            const Text('这条消息之前的对话没有检查点，只能退文件',
                style: TextStyle(color: PbColors.text2, fontSize: 12)),
          ],
          const SizedBox(height: 16),
          Row(children: [
            TextButton(
              onPressed: () => Navigator.of(context).pop(),
              child: const Text('取消'),
            ),
            const Spacer(),
            TextButton(
              onPressed: diff.files.isEmpty
                  ? null
                  : () => onChoose(AgentRewindChoice.files),
              child: const Text('只退文件'),
            ),
            TextButton(
              onPressed: diff.legacy
                  ? null
                  : () => onChoose(AgentRewindChoice.conversation),
              child: const Text('只退对话'),
            ),
            const SizedBox(width: 4),
            FilledButton(
              onPressed:
                  diff.legacy ? null : () => onChoose(AgentRewindChoice.both),
              child: const Text('两个都退'),
            ),
          ]),
        ],
      ),
    );
  }
}

class _FileRow extends StatelessWidget {
  const _FileRow(this.f);
  final AgentFileDiff f;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 3),
        child: Row(children: [
          Expanded(
            child: Text(f.path,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(color: PbColors.text, fontSize: 13)),
          ),
          if (f.added > 0)
            Text('+${f.added}',
                style: const TextStyle(color: PbColors.green, fontSize: 12)),
          if (f.added > 0 && f.removed > 0) const SizedBox(width: 5),
          if (f.removed > 0)
            Text('−${f.removed}',
                style: const TextStyle(color: PbColors.coral, fontSize: 12)),
        ]),
      );
}

/// The pencil under a message, as T3 Code has it: on a computer it shows
/// while the pointer is over the message; on a phone the message is long
/// pressed instead and nothing is drawn.
class AgentRewindButton extends StatelessWidget {
  const AgentRewindButton(
      {super.key, required this.visible, required this.onPressed});
  final bool visible;
  final VoidCallback onPressed;

  static bool get onPhone =>
      defaultTargetPlatform == TargetPlatform.iOS ||
      defaultTargetPlatform == TargetPlatform.android;

  @override
  Widget build(BuildContext context) {
    // Keeps the gap under the bubble the same either way: 16 on a phone,
    // 20 where the pencil lives.
    if (onPhone) return const SizedBox(height: 16);
    return AnimatedOpacity(
      opacity: visible ? 1 : 0,
      duration: const Duration(milliseconds: 120),
      child: IgnorePointer(
        ignoring: !visible,
        child: ExcludeFocus(
          excluding: !visible,
          child: SizedBox(
            width: 20,
            height: 20,
            child: IconButton(
              tooltip: '从这里改',
              padding: EdgeInsets.zero,
              iconSize: 14,
              color: PbColors.text3,
              icon: const Icon(Icons.edit_outlined),
              onPressed: onPressed,
            ),
          ),
        ),
      ),
    );
  }
}

/// A rewind on the timeline: "已退回的 2 轮 · 撤销", which opens onto
/// what it left out; or "文件已退回 · 撤销" for the files alone.
class AgentRewindRow extends StatefulWidget {
  const AgentRewindRow(
      {super.key, required this.item, required this.build, this.onUndo});
  final AgentRewindItem item;

  /// Draws one of the turns it left out.
  final Widget Function(AgentItem) build;
  final VoidCallback? onUndo;

  @override
  State<AgentRewindRow> createState() => _AgentRewindRowState();
}

class _AgentRewindRowState extends State<AgentRewindRow> {
  bool _open = false;

  @override
  Widget build(BuildContext context) {
    final it = widget.item;
    final label = it.conversation ? '已退回的 ${it.turns} 轮' : '文件已退回';
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        Row(mainAxisAlignment: MainAxisAlignment.center, children: [
          InkWell(
            onTap:
                it.hidden.isEmpty ? null : () => setState(() => _open = !_open),
            borderRadius: BorderRadius.circular(6),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
              child: Row(mainAxisSize: MainAxisSize.min, children: [
                if (it.hidden.isNotEmpty)
                  Icon(_open ? Icons.expand_less : Icons.expand_more,
                      size: 14, color: PbColors.text3),
                Text(label,
                    style:
                        const TextStyle(color: PbColors.text3, fontSize: 12.5)),
              ]),
            ),
          ),
          if (it.canUndo && widget.onUndo != null) ...[
            const Text(' · ',
                style: TextStyle(color: PbColors.text3, fontSize: 12.5)),
            InkWell(
              onTap: widget.onUndo,
              borderRadius: BorderRadius.circular(6),
              child: const Padding(
                padding: EdgeInsets.symmetric(horizontal: 4, vertical: 4),
                child: Text('撤销',
                    style: TextStyle(color: PbColors.text2, fontSize: 12.5)),
              ),
            ),
          ],
        ]),
        if (_open)
          Opacity(
            opacity: 0.55,
            child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [for (final h in it.hidden) widget.build(h)]),
          ),
      ]),
    );
  }
}
