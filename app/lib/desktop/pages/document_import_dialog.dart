import 'package:flutter/material.dart';
import 'package:intl/intl.dart';

import '../../documents/document_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import 'documents_page.dart' show DocIcon, DocumentDetailDialog;

/// The documents lying in the project folders on this computer (Word,
/// Excel, PDF, slides…), each copied into 文档区 under `项目归档/<project>` on
/// request. The project's own files stay where they are; nothing is moved
/// or deleted.
///
/// With [project] it is that project's 「这个项目的文档」: what is already in
/// 文档区 from it, and its files that are not yet. Without, it is the
/// one-off import list across every project.
class DocumentImportDialog extends StatefulWidget {
  final ApiService api;
  final String? project;

  const DocumentImportDialog({super.key, required this.api, this.project});

  @override
  State<DocumentImportDialog> createState() => _DocumentImportDialogState();
}

class _DocumentImportDialogState extends State<DocumentImportDialog> {
  List<DocCandidate>? _items;
  List<Doc> _archived = const [];
  bool _truncated = false;
  String? _error;
  final Set<String> _busy = {};
  bool _hideDone = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final c = await widget.api.importCandidates();
      var items = c.items;
      var archived = const <Doc>[];
      if (widget.project != null) {
        items = [
          for (final i in items)
            if (i.project == widget.project) i
        ];
        archived = (await widget.api
                .listDocuments(project: widget.project!, limit: 500))
            .docs;
      }
      if (!mounted) return;
      setState(() {
        _items = items;
        _archived = archived;
        _truncated = c.truncated;
      });
    } on DocsException catch (e) {
      if (mounted) setState(() => _error = e.message);
    }
  }

  Future<void> _archive(List<DocCandidate> items) async {
    final messenger = ScaffoldMessenger.of(context);
    var done = 0;
    for (final c in items) {
      setState(() => _busy.add(c.path));
      try {
        await widget.api.archiveToDocuments(c.path,
            source:
                widget.project == null ? docSourceImport : docSourceProject);
        c.archived = true;
        done++;
      } on DocsException catch (e) {
        messenger.showSnackBar(
            SnackBar(content: Text('${c.name} 没归档：${e.message}')));
      }
      if (mounted) setState(() => _busy.remove(c.path));
    }
    if (done > 0) {
      messenger.showSnackBar(SnackBar(content: Text('已归档 $done 份到文档区')));
    }
    if (widget.project != null) _load();
  }

  @override
  Widget build(BuildContext context) {
    final items = _items;
    final shown = items == null
        ? const <DocCandidate>[]
        : [
            for (final i in items)
              if (!_hideDone || !i.archived) i
          ];
    final todo = [
      for (final i in items ?? const <DocCandidate>[])
        if (!i.archived) i
    ];
    final fmt = DateFormat('yyyy-MM-dd');
    return Dialog(
      backgroundColor: PbColors.surface,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 760, maxHeight: 720),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(children: [
                Expanded(
                  child: Text(
                      widget.project == null
                          ? '从项目导入文档'
                          : '项目「${widget.project}」的文档',
                      style: const TextStyle(
                          color: PbColors.text,
                          fontSize: 18,
                          fontWeight: FontWeight.w700)),
                ),
                IconButton(
                    icon: const Icon(Icons.close_rounded),
                    onPressed: () => Navigator.pop(context)),
              ]),
              const SizedBox(height: 6),
              const Text(
                '复制一份到文档区的「项目归档」下，项目里的原文件不动。以后项目里的文件改了，再归档一次就存成新版本。',
                style: TextStyle(
                    color: PbColors.text2, fontSize: 12.5, height: 1.5),
              ),
              const SizedBox(height: 14),
              if (_error != null)
                Expanded(
                    child: Center(
                        child: Text(_error!,
                            style: const TextStyle(color: PbColors.text2))))
              else if (items == null)
                const Expanded(
                    child: Center(
                        child: CircularProgressIndicator(strokeWidth: 2.5)))
              else
                Expanded(
                  child: ListView(
                    children: [
                      if (widget.project != null) ...[
                        _label('已在文档区（${_archived.length}）'),
                        if (_archived.isEmpty)
                          const Padding(
                            padding: EdgeInsets.fromLTRB(4, 0, 4, 8),
                            child: Text('还没有',
                                style: TextStyle(
                                    color: PbColors.text3, fontSize: 12.5)),
                          ),
                        for (final d in _archived)
                          ListTile(
                            dense: true,
                            leading: DocIcon(ext: d.ext, size: 30),
                            title: Text(d.name,
                                style: const TextStyle(
                                    color: PbColors.text, fontSize: 13.5)),
                            subtitle: Text(
                                '${d.folder} · ${formatDocSize(d.size)}${d.rev > 1 ? ' · 第 ${d.rev} 版' : ''}',
                                style: const TextStyle(
                                    color: PbColors.text3, fontSize: 12)),
                            onTap: () => showDialog<void>(
                                context: context,
                                builder: (_) => DocumentDetailDialog(
                                    api: widget.api, id: d.id)),
                          ),
                        const SizedBox(height: 12),
                      ],
                      Row(children: [
                        Expanded(
                            child: _label(widget.project == null
                                ? '项目文件夹里的文档（${items.length}${_truncated ? '+' : ''}，未归档 ${todo.length}）'
                                : '项目文件夹里的文档（未归档 ${todo.length}）')),
                        TextButton(
                          onPressed: () =>
                              setState(() => _hideDone = !_hideDone),
                          child: Text(_hideDone ? '显示已归档的' : '只看未归档的'),
                        ),
                        FilledButton(
                          onPressed: todo.isEmpty || _busy.isNotEmpty
                              ? null
                              : () => _archive(todo),
                          child: Text('全部归档（${todo.length}）'),
                        ),
                      ]),
                      if (shown.isEmpty)
                        const Padding(
                          padding: EdgeInsets.all(16),
                          child: Text('没有要归档的文档',
                              style: TextStyle(color: PbColors.text3)),
                        ),
                      for (final c in shown)
                        ListTile(
                          dense: true,
                          leading: DocIcon(
                              ext: c.name.contains('.')
                                  ? c.name.split('.').last.toLowerCase()
                                  : '',
                              size: 30),
                          title: Text(c.name,
                              style: const TextStyle(
                                  color: PbColors.text, fontSize: 13.5)),
                          subtitle: Text(
                              '${widget.project == null ? '${c.project} · ' : ''}${c.rel} · ${formatDocSize(c.size)}'
                              '${c.modified == null ? '' : ' · ${fmt.format(c.modified!)}'}',
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(
                                  color: PbColors.text3, fontSize: 12)),
                          trailing: _busy.contains(c.path)
                              ? const SizedBox(
                                  width: 18,
                                  height: 18,
                                  child:
                                      CircularProgressIndicator(strokeWidth: 2))
                              : c.archived
                                  ? TextButton(
                                      onPressed: () => _archive([c]),
                                      child: const Text('再归档一次'))
                                  : OutlinedButton(
                                      onPressed: () => _archive([c]),
                                      child: const Text('归档到文档')),
                        ),
                    ],
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _label(String text) => Padding(
        padding: const EdgeInsets.fromLTRB(4, 4, 4, 6),
        child: Text(text,
            style: const TextStyle(
                color: PbColors.text3,
                fontSize: 12,
                fontWeight: FontWeight.w600)),
      );
}
