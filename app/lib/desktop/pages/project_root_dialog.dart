import 'package:flutter/material.dart';
import 'package:intl/intl.dart';

import '../../documents/document_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../reveal.dart';

/// 整理项目根目录: what lies loose in the projects root — empty 新对话
/// folders, folders that are not in the 项目名册, files dropped there.
/// Only an empty 新对话 folder can be removed, and only when the owner says
/// so; a loose document can be copied into 文档区.
class ProjectRootDialog extends StatefulWidget {
  final ApiService api;
  const ProjectRootDialog({super.key, required this.api});

  @override
  State<ProjectRootDialog> createState() => _ProjectRootDialogState();
}

class _ProjectRootDialogState extends State<ProjectRootDialog> {
  ({String root, List<ProjectRootItem> items})? _review;
  String? _error;
  final Set<String> _busy = {};

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final r = await widget.api.projectRootReview();
      if (mounted) setState(() => _review = r);
    } on DocsException catch (e) {
      if (mounted) setState(() => _error = e.message);
    }
  }

  Future<void> _act(ProjectRootItem it, Future<void> Function() f) async {
    setState(() => _busy.add(it.name));
    try {
      await f();
      await _load();
    } on DocsException catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('${it.name}：${e.message}')));
      }
    }
    if (mounted) setState(() => _busy.remove(it.name));
  }

  Future<void> _removeEmpty(List<ProjectRootItem> empty) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删掉 ${empty.length} 个空的新对话文件夹？'),
        content: Text('${empty.map((e) => e.name).join('\n')}\n\n'
            '它们里面什么都没有。对应的项目会从「项目」列表里归档（可以恢复）；对话记录不受影响。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('删掉')),
        ],
      ),
    );
    if (ok != true) return;
    for (final it in empty) {
      await _act(it, () => widget.api.removeEmptyChatFolder(it.name));
    }
  }

  @override
  Widget build(BuildContext context) {
    final r = _review;
    final empty = [
      for (final i in r?.items ?? const <ProjectRootItem>[])
        if (i.kind == 'empty_chat') i
    ];
    final fmt = DateFormat('yyyy-MM-dd');
    return Dialog(
      backgroundColor: PbColors.surface,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 720, maxHeight: 680),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(children: [
                const Expanded(
                  child: Text('整理项目根目录',
                      style: TextStyle(
                          color: PbColors.text,
                          fontSize: 18,
                          fontWeight: FontWeight.w700)),
                ),
                IconButton(
                    icon: const Icon(Icons.close_rounded),
                    onPressed: () => Navigator.pop(context)),
              ]),
              if (r != null && r.root.isNotEmpty)
                SelectableText(r.root,
                    style: const TextStyle(
                        color: PbColors.text3,
                        fontSize: 12,
                        fontFamily: PbFonts.mono,
                        fontFamilyFallback: PbFonts.monoFallback)),
              const SizedBox(height: 6),
              const Text(
                '只列出来，不会自己删。能删的只有空的新对话文件夹；散放的文档可以复制一份到文档区（项目归档/根目录），原文件不动；其他的自己看着处理。',
                style: TextStyle(
                    color: PbColors.text2, fontSize: 12.5, height: 1.5),
              ),
              const SizedBox(height: 12),
              Expanded(child: _body(r, empty, fmt)),
            ],
          ),
        ),
      ),
    );
  }

  Widget _body(({String root, List<ProjectRootItem> items})? r,
      List<ProjectRootItem> empty, DateFormat fmt) {
    if (_error != null) {
      return Center(
          child: Text(_error!, style: const TextStyle(color: PbColors.text2)));
    }
    if (r == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (r.items.isEmpty) {
      return const Center(
          child:
              Text('根目录很整齐，没有要整理的', style: TextStyle(color: PbColors.text2)));
    }
    final groups = <String, List<ProjectRootItem>>{};
    for (final i in r.items) {
      groups.putIfAbsent(i.kind, () => []).add(i);
    }
    String title(String kind) => switch (kind) {
          'empty_chat' => '空的新对话文件夹',
          'chat_no_files' => '新对话文件夹：对话过，但没有留下文件（只有 rwc 的检查点）',
          'unlisted' => '不在项目名册里的文件夹',
          'loose_file' => '直接放在根目录的文件',
          _ => kind,
        };
    return ListView(children: [
      for (final kind in [
        'empty_chat',
        'chat_no_files',
        'unlisted',
        'loose_file'
      ])
        if (groups[kind] != null) ...[
          Row(children: [
            Expanded(
              child: Text('${title(kind)}（${groups[kind]!.length}）',
                  style: const TextStyle(
                      color: PbColors.text3,
                      fontSize: 12,
                      fontWeight: FontWeight.w600)),
            ),
            if (kind == 'empty_chat')
              FilledButton(
                onPressed: _busy.isNotEmpty ? null : () => _removeEmpty(empty),
                child: Text('全部删掉（${empty.length}）'),
              ),
          ]),
          const SizedBox(height: 4),
          for (final it in groups[kind]!)
            ListTile(
              dense: true,
              title: Text(it.name,
                  style: const TextStyle(color: PbColors.text, fontSize: 13.5)),
              subtitle: Text(
                  [
                    if (it.size > 0) formatDocSize(it.size),
                    if (it.modified != null) fmt.format(it.modified!),
                    if (it.archived) '已在文档区',
                  ].join(' · '),
                  style: const TextStyle(color: PbColors.text3, fontSize: 12)),
              trailing: _busy.contains(it.name)
                  ? const SizedBox(
                      width: 18,
                      height: 18,
                      child: CircularProgressIndicator(strokeWidth: 2))
                  : Row(mainAxisSize: MainAxisSize.min, children: [
                      if (it.document && !it.archived)
                        OutlinedButton(
                          onPressed: () => _act(
                              it, () => widget.api.archiveRootFile(it.name)),
                          child: const Text('存进文档区'),
                        ),
                      IconButton(
                        tooltip: revealLabel(),
                        icon: const Icon(Icons.folder_open_rounded, size: 18),
                        onPressed: () => revealInFileManager(it.path),
                      ),
                    ]),
            ),
          const SizedBox(height: 12),
        ],
    ]);
  }
}
