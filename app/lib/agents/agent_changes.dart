import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'agent_client.dart';
import 'agent_models.dart';
import 'agent_rich.dart';

/// What a turn changed, file by file, as T3 Code's diff panel shows it: a
/// line under the turn's end — "改了 3 个文件 +12 −4" — that opens every
/// change of the turn, gathered by file.

/// One file a turn changed.
class AgentFileEdits {
  /// As the tool named it; [label] is it shortened for the panel.
  final String path;
  String label;

  /// Each change, in the order made.
  final List<List<DiffLine>> changes;

  /// Its first change wrote the whole file.
  final bool written;
  AgentFileEdits(this.path, this.changes, {this.written = false})
      : label = path;
}

/// [tools]' changes gathered by file, in the order the files were first
/// changed, each labelled by its path below the folder they share.
List<AgentFileEdits> agentTurnEdits(List<AgentToolItem> tools) {
  final byPath = <String, AgentFileEdits>{};
  for (final t in tools) {
    final changes = fileChanges(t.tool, t.input);
    if (changes == null) continue;
    final path = t.input['file_path']?.toString() ?? t.summary;
    byPath
        .putIfAbsent(
            path, () => AgentFileEdits(path, [], written: t.tool == 'Write'))
        .changes
        .addAll(changes);
  }
  final files = byPath.values.toList();
  final common = _commonFolder([for (final f in files) f.path]);
  for (final f in files) {
    f.label = f.path.substring(common.length);
  }
  return files;
}

/// The folder all [paths] are in, ending in its separator; '' when none,
/// and a single file keeps its own folder.
String _commonFolder(List<String> paths) {
  if (paths.isEmpty) return '';
  var prefix = paths.first;
  for (final p in paths.skip(1)) {
    var i = 0;
    while (i < prefix.length && i < p.length && prefix[i] == p[i]) {
      i++;
    }
    prefix = prefix.substring(0, i);
  }
  final cut = prefix.lastIndexOf(RegExp(r'[\\/]'));
  return cut < 0 ? '' : prefix.substring(0, cut + 1);
}

/// Lines added and removed over all of [files].
({int added, int removed}) agentEditCounts(List<AgentFileEdits> files) {
  var added = 0, removed = 0;
  for (final f in files) {
    final n = diffCounts(f.changes);
    added += n.added;
    removed += n.removed;
  }
  return (added: added, removed: removed);
}

/// "改了 3 个文件 +12 −4" under a turn; a tap opens its changes.
class AgentTurnChanges extends StatelessWidget {
  const AgentTurnChanges({super.key, required this.tools});
  final List<AgentToolItem> tools;

  @override
  Widget build(BuildContext context) {
    final files = agentTurnEdits(tools);
    if (files.isEmpty) return const SizedBox.shrink();
    final n = agentEditCounts(files);
    return InkWell(
      key: const ValueKey('agent-turn-changes'),
      borderRadius: BorderRadius.circular(6),
      onTap: () => showAgentTurnChanges(context, files),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          const Icon(Icons.difference_outlined,
              size: 14, color: PbColors.text3),
          const SizedBox(width: 4),
          Text('改了 ${files.length} 个文件',
              style: const TextStyle(color: PbColors.text2, fontSize: 12)),
          const SizedBox(width: 6),
          _Counts(n.added, n.removed),
        ]),
      ),
    );
  }
}

/// "3 个文件 +12 −4" under a turn, from its checkpoint: every file the turn
/// changed, by any tool. A tap fetches and opens the changes.
class AgentCheckpointChanges extends StatelessWidget {
  const AgentCheckpointChanges(
      {super.key, required this.mark, required this.load});
  final AgentCheckpointMark mark;
  final Future<AgentCheckpointDiff> Function(int cp) load;

  @override
  Widget build(BuildContext context) {
    if (mark.files == 0) return const SizedBox.shrink();
    return InkWell(
      key: ValueKey('agent-checkpoint-${mark.cp}'),
      borderRadius: BorderRadius.circular(6),
      onTap: () async {
        final AgentCheckpointDiff d;
        try {
          d = await load(mark.cp);
        } catch (e) {
          if (context.mounted) {
            ScaffoldMessenger.of(context)
                .showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
          }
          return;
        }
        if (context.mounted) {
          await showAgentTurnChanges(context, agentCheckpointEdits(d));
        }
      },
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          Text('${mark.files} 个文件',
              style: const TextStyle(color: PbColors.text2, fontSize: 12)),
          const SizedBox(width: 6),
          _Counts(mark.added, mark.removed),
        ]),
      ),
    );
  }
}

class _Counts extends StatelessWidget {
  const _Counts(this.added, this.removed);
  final int added, removed;

  @override
  Widget build(BuildContext context) =>
      Row(mainAxisSize: MainAxisSize.min, children: [
        if (added > 0)
          Text('+$added',
              style: const TextStyle(color: PbColors.green, fontSize: 12)),
        if (added > 0 && removed > 0) const SizedBox(width: 5),
        if (removed > 0)
          Text('−$removed',
              style: const TextStyle(color: PbColors.coral, fontSize: 12)),
      ]);
}

/// Opens a turn's changes: a panel on the right on a wide window, a sheet
/// from the bottom on a phone.
Future<void> showAgentTurnChanges(
    BuildContext context, List<AgentFileEdits> files) {
  final wide = MediaQuery.sizeOf(context).width >= 900;
  if (wide) {
    return showGeneralDialog(
      context: context,
      barrierDismissible: true,
      barrierLabel: '关闭',
      barrierColor: Colors.black26,
      transitionDuration: const Duration(milliseconds: 180),
      pageBuilder: (context, _, __) => Align(
        alignment: Alignment.centerRight,
        child: Material(
          color: PbColors.surface,
          child: SizedBox(
            width: 620,
            height: double.infinity,
            child: SafeArea(child: AgentChangesPanel(files: files)),
          ),
        ),
      ),
      transitionBuilder: (context, a, _, child) => SlideTransition(
        position: Tween(begin: const Offset(1, 0), end: Offset.zero)
            .animate(CurvedAnimation(parent: a, curve: Curves.easeOut)),
        child: child,
      ),
    );
  }
  return showModalBottomSheet(
    context: context,
    isScrollControlled: true,
    backgroundColor: PbColors.surface,
    shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(top: Radius.circular(16))),
    builder: (context) => DraggableScrollableSheet(
      expand: false,
      initialChildSize: 0.85,
      maxChildSize: 0.95,
      builder: (context, scroll) =>
          AgentChangesPanel(files: files, scroll: scroll),
    ),
  );
}

/// Every change of a turn, by file: the list of files on top, then each
/// file's diff.
class AgentChangesPanel extends StatelessWidget {
  const AgentChangesPanel({super.key, required this.files, this.scroll});
  final List<AgentFileEdits> files;
  final ScrollController? scroll;

  @override
  Widget build(BuildContext context) {
    final n = agentEditCounts(files);
    return Column(
      key: const ValueKey('agent-changes-panel'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 6, 8),
          child: Row(children: [
            Text('这一轮改了 ${files.length} 个文件',
                style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 15,
                    fontWeight: FontWeight.w600)),
            const SizedBox(width: 8),
            _Counts(n.added, n.removed),
            const Spacer(),
            IconButton(
              tooltip: '关闭',
              icon: const Icon(Icons.close_rounded, size: 20),
              color: PbColors.text3,
              onPressed: () => Navigator.of(context).maybePop(),
            ),
          ]),
        ),
        const Divider(height: 1, color: PbColors.hairline),
        Expanded(
          child: ListView(
            controller: scroll,
            padding: const EdgeInsets.fromLTRB(12, 8, 12, 24),
            children: [
              for (final f in files)
                FileChangeView(
                    key: ValueKey('agent-change-${f.path}'),
                    path: f.path,
                    title: f.written ? '${f.label}（新写）' : f.label,
                    changes: f.changes),
            ],
          ),
        ),
      ],
    );
  }
}

/// A unified diff (git diff) as its hunks, each a run of lines.
List<List<DiffLine>> parseUnifiedPatch(String patch) {
  final hunks = <List<DiffLine>>[];
  List<DiffLine>? cur;
  for (final line in patch.split('\n')) {
    if (line.startsWith('@@')) {
      cur = [];
      hunks.add(cur);
      continue;
    }
    if (cur == null || line.startsWith('\\')) continue;
    if (line.startsWith('+')) {
      cur.add(DiffLine(DiffOp.added, line.substring(1)));
    } else if (line.startsWith('-')) {
      cur.add(DiffLine(DiffOp.removed, line.substring(1)));
    } else if (line.startsWith(' ')) {
      cur.add(DiffLine(DiffOp.same, line.substring(1)));
    }
  }
  return hunks;
}

/// A checkpoint's changes as the changes panel's files.
List<AgentFileEdits> agentCheckpointEdits(AgentCheckpointDiff d) => [
      for (final f in d.files)
        AgentFileEdits(
            f.path, f.binary || f.cut ? [] : parseUnifiedPatch(f.patch),
            written: f.status == 'added')
          ..label = f.binary
              ? '${f.path}（二进制文件）'
              : f.cut
                  ? '${f.path}（改动太大，没有显示）'
                  : f.path,
    ];
