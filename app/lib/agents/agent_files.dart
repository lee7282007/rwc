import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:pasteboard/pasteboard.dart';

import '../theme/pb_theme.dart';
import 'agent_models.dart';

/// Files sent with a message, as in Claude Code's desktop app: picked,
/// or pasted into the box; pictures are shown to the model as pictures.

/// One file waiting to go with the next message.
class AgentAttachment {
  final String name;
  final Uint8List bytes;
  const AgentAttachment(this.name, this.bytes);

  bool get isPicture => agentIsPicture(name);
}

bool agentIsPicture(String name) {
  final dot = name.lastIndexOf('.');
  if (dot < 0) return false;
  return const {'png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'heic'}
      .contains(name.substring(dot + 1).toLowerCase());
}

/// What the node takes with one message (agents.maxFiles, maxFilesSize).
const agentMaxFiles = 20;
const agentMaxFilesBytes = 30 << 20;

/// The files waiting to go with the next message, for the box to show.
class AgentAttachments extends ChangeNotifier {
  final List<AgentAttachment> _files = [];

  List<AgentAttachment> get files => List.unmodifiable(_files);
  bool get isEmpty => _files.isEmpty;
  int get bytes => _files.fold(0, (n, f) => n + f.bytes.length);

  /// Adds files; the reason when some did not fit, else null.
  String? add(Iterable<AgentAttachment> files) {
    String? why;
    for (final f in files) {
      if (f.bytes.isEmpty) continue;
      if (_files.length >= agentMaxFiles) {
        why = '一条消息最多带 $agentMaxFiles 个文件';
        break;
      }
      if (bytes + f.bytes.length > agentMaxFilesBytes) {
        why = '一条消息带的文件加起来最多 ${agentMaxFilesBytes >> 20} MB';
        continue;
      }
      _files.add(f);
    }
    notifyListeners();
    return why;
  }

  void removeAt(int i) {
    _files.removeAt(i);
    notifyListeners();
  }

  void clear() {
    if (_files.isEmpty) return;
    _files.clear();
    notifyListeners();
  }
}

bool get _onComputer => switch (defaultTargetPlatform) {
      TargetPlatform.macOS ||
      TargetPlatform.windows ||
      TargetPlatform.linux =>
        true,
      _ => false,
    };

String _pastedName() {
  final t = DateTime.now();
  String two(int v) => v.toString().padLeft(2, '0');
  return '粘贴的图片 ${t.year}${two(t.month)}${two(t.day)}-'
      '${two(t.hour)}${two(t.minute)}${two(t.second)}.png';
}

/// Files copied in the Finder or Explorer, else a picture (a screenshot);
/// null when the clipboard has neither, or has text and [textFirst].
Future<List<AgentAttachment>?> agentClipboardFiles(
    {bool textFirst = true}) async {
  try {
    final paths = await Pasteboard.files();
    final found = <AgentAttachment>[];
    for (final p in paths) {
      final f = File(p);
      if (await f.exists()) {
        found.add(AgentAttachment(
            p.split(Platform.pathSeparator).last, await f.readAsBytes()));
      }
    }
    if (found.isNotEmpty) return found;
    if (textFirst) {
      final t = await Clipboard.getData(Clipboard.kTextPlain);
      if (t?.text?.isNotEmpty == true) return null;
    }
    final img = await Pasteboard.image;
    if (img != null && img.isNotEmpty) {
      return [AgentAttachment(_pastedName(), img)];
    }
  } catch (_) {
    // No clipboard plugin on this platform, or it could not be read.
  }
  return null;
}

/// Lets the owner pick files, or on a phone photos; empty when they cancel.
Future<List<AgentAttachment>> pickAgentFiles(BuildContext context) async {
  var type = FileType.any;
  if (!_onComputer) {
    final choice = await showModalBottomSheet<String>(
      context: context,
      backgroundColor: PbColors.surface,
      builder: (ctx) => SafeArea(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          ListTile(
            leading: const Icon(Icons.photo_library_outlined),
            title: const Text('照片'),
            onTap: () => Navigator.pop(ctx, 'photos'),
          ),
          ListTile(
            leading: const Icon(Icons.insert_drive_file_outlined),
            title: const Text('文件'),
            onTap: () => Navigator.pop(ctx, 'files'),
          ),
          ListTile(
            leading: const Icon(Icons.content_paste),
            title: const Text('粘贴剪贴板里的图片'),
            onTap: () => Navigator.pop(ctx, 'paste'),
          ),
        ]),
      ),
    );
    if (choice == null) return const [];
    if (choice == 'paste') {
      final got = await agentClipboardFiles(textFirst: false);
      if (got == null && context.mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(const SnackBar(content: Text('剪贴板里没有图片')));
      }
      return got ?? const [];
    }
    if (choice == 'photos') type = FileType.image;
  }
  final result = await FilePicker.platform
      .pickFiles(allowMultiple: true, type: type, withData: true);
  if (result == null) return const [];
  return [
    for (final f in result.files)
      if (f.bytes != null) AgentAttachment(f.name, f.bytes!),
  ];
}

/// Cmd/Ctrl+V in the box: copied files or a picture go with the message;
/// text pastes as it always does.
class AgentPasteFiles extends StatelessWidget {
  const AgentPasteFiles({super.key, required this.files, required this.child});
  final AgentAttachments? files;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final files = this.files;
    if (files == null || !_onComputer) return child;
    return Actions(
      actions: {PasteTextIntent: _PasteAction(context, files)},
      child: child,
    );
  }
}

class _PasteAction extends Action<PasteTextIntent> {
  _PasteAction(this.context, this.files);
  final BuildContext context;
  final AgentAttachments files;

  @override
  Object? invoke(PasteTextIntent intent) {
    final text = callingAction;
    unawaited(() async {
      final got = await agentClipboardFiles();
      if (got == null) {
        text?.invoke(intent);
        return;
      }
      final why = files.add(got);
      if (why != null && context.mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(why)));
      }
    }());
    return null;
  }
}

String agentFileSize(int n) => n < 1024
    ? '$n B'
    : n < 1 << 20
        ? '${(n / 1024).toStringAsFixed(0)} KB'
        : '${(n / (1 << 20)).toStringAsFixed(1)} MB';

/// The files waiting in the box, each with a button to take it out.
class AgentAttachmentStrip extends StatelessWidget {
  const AgentAttachmentStrip({super.key, required this.files});
  final AgentAttachments files;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: files,
        builder: (_, __) {
          final list = files.files;
          if (list.isEmpty) return const SizedBox.shrink();
          return Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (var i = 0; i < list.length; i++)
                  _Waiting(
                    key: ValueKey('agent-attachment-$i'),
                    file: list[i],
                    onRemove: () => files.removeAt(i),
                  ),
              ],
            ),
          );
        },
      );
}

class _Waiting extends StatelessWidget {
  const _Waiting({super.key, required this.file, required this.onRemove});
  final AgentAttachment file;
  final VoidCallback onRemove;

  @override
  Widget build(BuildContext context) {
    final body = file.isPicture
        ? ClipRRect(
            borderRadius: BorderRadius.circular(8),
            child: Image.memory(file.bytes,
                width: 64,
                height: 64,
                fit: BoxFit.cover,
                cacheWidth: 192,
                errorBuilder: (_, __, ___) =>
                    _FileChip(name: file.name, size: file.bytes.length)),
          )
        : _FileChip(name: file.name, size: file.bytes.length);
    return Stack(
      clipBehavior: Clip.none,
      children: [
        Tooltip(message: file.name, child: body),
        Positioned(
          top: -6,
          right: -6,
          child: Material(
            color: PbColors.surface2,
            shape: const CircleBorder(),
            child: InkWell(
              key: const ValueKey('agent-attachment-remove'),
              customBorder: const CircleBorder(),
              onTap: onRemove,
              child: const Padding(
                padding: EdgeInsets.all(3),
                child: Icon(Icons.close, size: 13, color: PbColors.text),
              ),
            ),
          ),
        ),
      ],
    );
  }
}

class _FileChip extends StatelessWidget {
  const _FileChip({required this.name, required this.size});
  final String name;
  final int size;

  @override
  Widget build(BuildContext context) => Container(
        constraints: const BoxConstraints(maxWidth: 220),
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        decoration: BoxDecoration(
          color: PbColors.bg,
          borderRadius: BorderRadius.circular(8),
          border: Border.all(color: PbColors.hairline),
        ),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          const Icon(Icons.insert_drive_file_outlined,
              size: 16, color: PbColors.text3),
          const SizedBox(width: 6),
          Flexible(
            child: Text(name,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(color: PbColors.text, fontSize: 13)),
          ),
          const SizedBox(width: 6),
          Text(agentFileSize(size),
              style: const TextStyle(color: PbColors.text3, fontSize: 12)),
        ]),
      );
}

/// Reads a file sent in the conversation from the computer.
typedef AgentFileLoader = Future<Uint8List> Function(String name);

/// The files a message was sent with: pictures as thumbnails to open,
/// other files by name.
class AgentSentFiles extends StatelessWidget {
  const AgentSentFiles({super.key, required this.files, this.load});
  final List<AgentFile> files;
  final AgentFileLoader? load;

  @override
  Widget build(BuildContext context) => Wrap(
        alignment: WrapAlignment.end,
        spacing: 8,
        runSpacing: 8,
        children: [
          for (final f in files)
            f.image && load != null
                ? _SentPicture(key: ValueKey(f.name), file: f, load: load!)
                : _FileChip(name: f.name, size: f.size),
        ],
      );
}

class _SentPicture extends StatefulWidget {
  const _SentPicture({super.key, required this.file, required this.load});
  final AgentFile file;
  final AgentFileLoader load;

  @override
  State<_SentPicture> createState() => _SentPictureState();
}

class _SentPictureState extends State<_SentPicture> {
  late final Future<Uint8List> _bytes = widget.load(widget.file.name);

  @override
  Widget build(BuildContext context) => FutureBuilder<Uint8List>(
        future: _bytes,
        builder: (context, snap) {
          final b = snap.data;
          if (b == null) {
            return snap.hasError
                ? _FileChip(name: widget.file.name, size: widget.file.size)
                : Container(
                    width: 160,
                    height: 120,
                    decoration: BoxDecoration(
                        color: PbColors.surface2,
                        borderRadius: BorderRadius.circular(10)),
                  );
          }
          return GestureDetector(
            onTap: () => showDialog<void>(
              context: context,
              builder: (ctx) => Dialog(
                backgroundColor: Colors.black,
                insetPadding: const EdgeInsets.all(16),
                child: GestureDetector(
                  onTap: () => Navigator.pop(ctx),
                  child: InteractiveViewer(child: Image.memory(b)),
                ),
              ),
            ),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: ConstrainedBox(
                constraints:
                    const BoxConstraints(maxWidth: 240, maxHeight: 180),
                child: Image.memory(b,
                    fit: BoxFit.cover,
                    cacheWidth: 720,
                    errorBuilder: (_, __, ___) => _FileChip(
                        name: widget.file.name, size: widget.file.size)),
              ),
            ),
          );
        },
      );
}
