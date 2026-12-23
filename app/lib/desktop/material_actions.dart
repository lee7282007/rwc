import 'dart:io';

import 'package:flutter/material.dart';

import '../documents/document_models.dart' show DocsException;
import '../materials/material_models.dart';
import '../services/api_service.dart';
import 'reveal.dart';

void materialToast(BuildContext context, String msg) =>
    ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(msg), duration: const Duration(seconds: 3)));

/// Shows [item]'s own file in Finder, or opens it in the program the
/// computer opens its kind with.
Future<void> openMaterialFile(
  BuildContext context,
  ApiService api,
  MaterialItem item, {
  bool reveal = false,
}) async {
  try {
    final path = (await api.material(item.id)).path;
    if (path.isEmpty || !File(path).existsSync()) {
      if (context.mounted) materialToast(context, '找不到原文件');
      return;
    }
    await (reveal ? revealInFileManager(path) : openFolder(path));
  } on DocsException catch (e) {
    if (context.mounted) materialToast(context, e.message);
  }
}

/// Asks for a new place or name and moves [item] there. Returns it as it is
/// now, or null when nothing changed.
Future<MaterialItem?> moveMaterialAsking(
  BuildContext context,
  ApiService api,
  MaterialItem item,
  List<String> folders,
) async {
  final to = await askMaterialPlace(context,
      title: '改名或移动', folder: item.folder, name: item.name, folders: folders);
  if (to == null || (to.folder == item.folder && to.name == item.name)) {
    return null;
  }
  try {
    return await api.moveMaterial(item.id, folder: to.folder, name: to.name);
  } on DocsException catch (e) {
    if (context.mounted) materialToast(context, e.message);
    return null;
  }
}

/// Moves [item] to the trash once the user agrees. True when it is gone.
Future<bool> deleteMaterialAsking(
    BuildContext context, ApiService api, MaterialItem item) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text('删除「${item.name}」？'),
      content: const Text('先放进回收站，30 天后清掉。'),
      actions: [
        TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消')),
        FilledButton(
            onPressed: () => Navigator.pop(ctx, true), child: const Text('删除')),
      ],
    ),
  );
  if (ok != true) return false;
  try {
    await api.deleteMaterial(item.id);
    return true;
  } on DocsException catch (e) {
    if (context.mounted) materialToast(context, e.message);
    return false;
  }
}

/// Asks for a folder and a name in it. [folders] are offered while typing;
/// a folder that is not there yet is made by the node.
Future<({String folder, String name})?> askMaterialPlace(
  BuildContext context, {
  required String title,
  required String folder,
  required String name,
  required List<String> folders,
  String nameLabel = '文件名',
}) =>
    showDialog(
      context: context,
      builder: (_) => _PlaceDialog(title, folder, name, folders, nameLabel),
    );

class _PlaceDialog extends StatefulWidget {
  final String title, folder, name, nameLabel;
  final List<String> folders;
  const _PlaceDialog(
      this.title, this.folder, this.name, this.folders, this.nameLabel);

  @override
  State<_PlaceDialog> createState() => _PlaceDialogState();
}

class _PlaceDialogState extends State<_PlaceDialog> {
  late final _name = TextEditingController(text: widget.name);
  late String _folder = widget.folder;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  void _save() {
    final name = _name.text.trim();
    if (name.isEmpty) return;
    Navigator.pop(context, (folder: _folder.trim(), name: name));
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
        title: Text(widget.title),
        content: SizedBox(
          width: 420,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Autocomplete<String>(
                initialValue: TextEditingValue(text: widget.folder),
                optionsBuilder: (v) => widget.folders
                    .where((f) => f != v.text && f.contains(v.text.trim())),
                onSelected: (f) => _folder = f,
                fieldViewBuilder: (_, controller, focus, submit) => TextField(
                  key: const ValueKey('material-folder'),
                  controller: controller,
                  focusNode: focus,
                  onChanged: (v) => _folder = v,
                  onSubmitted: (_) => submit(),
                  decoration: const InputDecoration(
                    labelText: '放在哪个文件夹',
                    hintText: '例如 惯导/参考视频，空着就是最外层',
                  ),
                ),
              ),
              const SizedBox(height: 12),
              TextField(
                key: const ValueKey('material-name'),
                controller: _name,
                autofocus: true,
                onSubmitted: (_) => _save(),
                decoration: InputDecoration(labelText: widget.nameLabel),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context), child: const Text('取消')),
          FilledButton(onPressed: _save, child: const Text('保存')),
        ],
      );
}
