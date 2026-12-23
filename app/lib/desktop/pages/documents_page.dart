import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:intl/intl.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';
import 'package:window_manager/window_manager.dart';

import '../../documents/document_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../reveal.dart';
import 'document_import_dialog.dart';
import 'project_root_dialog.dart';
import 'wiki_page.dart';

/// What the list shows.
enum _Scope { all, folder, wechat, chat, project, trash }

/// 文档: the owner's finished documents (文档区), by folder, by the WeChat
/// chat they came in, or found by a word in their name or text; and, at
/// the switch by the title, the Wiki the AI tools keep from them.
class DocumentsDesktopPage extends StatefulWidget {
  final ApiService api;

  const DocumentsDesktopPage({super.key, required this.api});

  @override
  State<DocumentsDesktopPage> createState() => _DocumentsDesktopPageState();
}

class _DocumentsDesktopPageState extends State<DocumentsDesktopPage> {
  DocOverview _overview = const DocOverview();
  DocList? _list;
  String? _error;
  bool _loading = true;

  _Scope _scope = _Scope.all;

  /// The folder, chat id or project of [_scope].
  String _arg = '';
  String _argLabel = '';

  final _search = TextEditingController();
  Timer? _searchDelay;
  int _loadSeq = 0;

  /// The Wiki is showing, at [_wikiSlug] when a document's citing page was
  /// picked ([_wikiOpens] starts it afresh).
  bool _showWiki = false;
  String? _wikiSlug;
  int _wikiOpens = 0;

  void _openWiki(String? slug) => setState(() {
        _showWiki = true;
        _wikiSlug = slug;
        _wikiOpens++;
      });

  Widget _switch() => DocWikiSwitch(
        wiki: _showWiki,
        onChanged: (wiki) {
          if (wiki) {
            _openWiki(null);
          } else {
            setState(() => _showWiki = false);
            _load();
          }
        },
      );

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _searchDelay?.cancel();
    _search.dispose();
    super.dispose();
  }

  String get _query => _search.text.trim();

  Future<void> _load() async {
    final seq = ++_loadSeq;
    setState(() {
      _loading = _list == null;
      _error = null;
    });
    try {
      final overview = widget.api.documentOverview();
      final list = await widget.api.listDocuments(
        folder: _scope == _Scope.folder ? _arg : '',
        recursive: _scope == _Scope.folder,
        source: _scope == _Scope.wechat ? docSourceWechat : '',
        chat: _scope == _Scope.chat ? _arg : '',
        project: _scope == _Scope.project ? _arg : '',
        trash: _scope == _Scope.trash,
        query: _query,
        limit: 500,
      );
      final o = await overview;
      if (seq != _loadSeq || !mounted) return;
      setState(() {
        _list = list;
        _overview = o;
      });
    } on DocsException catch (e) {
      if (seq == _loadSeq) _error = e.message;
    } catch (_) {
      if (seq == _loadSeq) _error = '读取文档失败';
    }
    if (seq == _loadSeq && mounted) setState(() => _loading = false);
  }

  void _pick(_Scope scope, [String arg = '', String label = '']) {
    setState(() {
      _scope = scope;
      _arg = arg;
      _argLabel = label;
    });
    _load();
  }

  void _searchChanged(String _) {
    _searchDelay?.cancel();
    _searchDelay = Timer(const Duration(milliseconds: 300), _load);
  }

  void _toast(String msg) => ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(msg), duration: const Duration(seconds: 3)),
      );

  /// The folder new uploads go into: the one shown, else the top.
  String get _uploadFolder => _scope == _Scope.folder ? _arg : '';

  Future<void> _upload() async {
    final picked = await FilePicker.platform.pickFiles(
      allowMultiple: true,
      dialogTitle: '选要存进文档区的文件',
    );
    if (picked == null) return;
    final paths = [
      for (final f in picked.files)
        if (f.path != null) f.path!,
    ];
    if (paths.isEmpty) return;
    var done = 0;
    String? last;
    for (final path in paths) {
      try {
        final r = await widget.api.uploadDocument(
          path,
          folder: _uploadFolder,
          name: p.basename(path),
        );
        done++;
        last = '${r.doc.name}：${docOutcomeLabel(r.outcome)}';
      } on DocsException catch (e) {
        _toast('${p.basename(path)} 没存进去：${e.message}');
      }
    }
    if (done == 1 && last != null) {
      _toast(last);
    } else if (done > 1) {
      _toast('已存入 $done 个文件');
    }
    _load();
  }

  Future<void> _import() async {
    await showDialog<void>(
      context: context,
      builder: (_) => DocumentImportDialog(api: widget.api),
    );
    _load();
  }

  Future<void> _openDetail(Doc d) async {
    await showDialog<void>(
      context: context,
      builder: (_) => DocumentDetailDialog(
        api: widget.api,
        id: d.id,
        onOpenWiki: _openWiki,
      ),
    );
    _load();
  }

  @override
  Widget build(BuildContext context) {
    if (_showWiki) {
      return WikiDesktopPage(
        key: ValueKey('wiki-$_wikiOpens'),
        api: widget.api,
        initialSlug: _wikiSlug,
        title: _switch(),
      );
    }
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _header(),
          Expanded(
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SizedBox(width: 230, child: _scopes()),
                const SizedBox(width: 18),
                Expanded(child: _body()),
                const SizedBox(width: _kSide),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _header() {
    final root = _list?.root ?? '';
    return Padding(
      padding: const EdgeInsets.fromLTRB(_kSide, 28, _kSide, 18),
      child: SizedBox(
        height: 60,
        child: Row(
          children: [
            _switch(),
            const SizedBox(width: 24),
            SizedBox(
              width: 320,
              child: TextField(
                controller: _search,
                onChanged: _searchChanged,
                decoration: InputDecoration(
                  isDense: true,
                  hintText: _overview.textEnabled ? '搜文件名和正文' : '搜文件名',
                  prefixIcon: const Icon(Icons.search_rounded, size: 18),
                  suffixIcon: _search.text.isEmpty
                      ? null
                      : IconButton(
                          icon: const Icon(Icons.close_rounded, size: 16),
                          onPressed: () {
                            _search.clear();
                            _load();
                          },
                        ),
                ),
              ),
            ),
            const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
            if (root.isNotEmpty) ...[
              TextButton.icon(
                onPressed: () => openFolder(root),
                icon: const Icon(Icons.folder_open_rounded, size: 16),
                label: const Text('打开文件夹'),
              ),
              const SizedBox(width: 6),
              TextButton.icon(
                onPressed: () async {
                  await showDialog<void>(
                      context: context,
                      builder: (_) => ProjectRootDialog(api: widget.api));
                  _load();
                },
                icon: const Icon(Icons.cleaning_services_outlined, size: 16),
                label: const Text('整理项目根目录'),
              ),
              const SizedBox(width: 6),
            ],
            OutlinedButton.icon(
              onPressed: _import,
              icon: const Icon(Icons.drive_folder_upload_outlined, size: 16),
              label: const Text('从项目导入'),
            ),
            const SizedBox(width: 10),
            FilledButton.icon(
              onPressed: _scope == _Scope.trash ? null : _upload,
              icon: const Icon(Icons.upload_file_rounded, size: 16),
              label: Text(_uploadFolder.isEmpty ? '上传' : '上传到 $_uploadFolder'),
            ),
            const SizedBox(width: 10),
            IconButton(
              tooltip: '刷新',
              icon: const Icon(Icons.refresh_rounded, size: 20),
              onPressed: _load,
              style: IconButton.styleFrom(
                foregroundColor: PbColors.text,
                backgroundColor: PbColors.surface,
                fixedSize: const Size(44, 44),
                side: const BorderSide(color: PbColors.hairline),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _scopes() {
    final o = _overview;
    Widget row(
      String label,
      _Scope scope, {
      String arg = '',
      int? count,
      IconData? icon,
      double indent = 0,
    }) {
      final on = _scope == scope && _arg == arg;
      return Padding(
        padding: EdgeInsets.only(left: indent, bottom: 2),
        child: Material(
          color: on ? PbColors.surface2 : Colors.transparent,
          borderRadius: BorderRadius.circular(10),
          child: InkWell(
            borderRadius: BorderRadius.circular(10),
            onTap: () => _pick(scope, arg, label),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
              child: Row(
                children: [
                  if (icon != null) ...[
                    Icon(
                      icon,
                      size: 16,
                      color: on ? PbColors.amber : PbColors.text2,
                    ),
                    const SizedBox(width: 8),
                  ],
                  Expanded(
                    child: Text(
                      label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        color: on ? PbColors.text : PbColors.text2,
                        fontSize: 13.5,
                        fontWeight: on ? FontWeight.w600 : null,
                      ),
                    ),
                  ),
                  if (count != null)
                    Text(
                      '$count',
                      style: const TextStyle(
                        color: PbColors.text3,
                        fontSize: 12,
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      );
    }

    final top = <String, int>{};
    for (final f in o.folders) {
      final first = f.path.split('/').first;
      top[first] = (top[first] ?? 0) + f.count;
    }
    final wechatCount = o.chats.fold<int>(0, (n, c) => n + c.count);
    final textLine = o.textLine;
    return ListView(
      padding: const EdgeInsets.fromLTRB(_kSide - 10, 0, 0, 40),
      children: [
        row('全部', _Scope.all, icon: Icons.description_outlined),
        const SizedBox(height: 10),
        const _Label('文件夹'),
        if (o.folders.isEmpty)
          const Padding(
            padding: EdgeInsets.fromLTRB(10, 2, 10, 8),
            child: Text(
              '上传时选文件夹，或者在文件夹里直接新建',
              style: TextStyle(color: PbColors.text3, fontSize: 12),
            ),
          ),
        for (final f in o.folders)
          row(
            f.path.split('/').last,
            _Scope.folder,
            arg: f.path,
            count: f.count,
            icon: Icons.folder_outlined,
            indent: 14.0 * (f.path.split('/').length - 1),
          ),
        const SizedBox(height: 10),
        const _Label('来自微信'),
        row(
          '所有微信文件',
          _Scope.wechat,
          count: wechatCount,
          icon: Icons.chat_bubble_outline_rounded,
        ),
        for (final c in o.chats.take(40))
          row(
            c.name.isEmpty ? c.chatId : c.name,
            _Scope.chat,
            arg: c.chatId,
            count: c.count,
            indent: 14,
          ),
        if (o.chats.length > 40)
          const Padding(
            padding: EdgeInsets.fromLTRB(24, 4, 10, 4),
            child: Text(
              '其余的会话用搜索找',
              style: TextStyle(color: PbColors.text3, fontSize: 12),
            ),
          ),
        const SizedBox(height: 10),
        row('回收站', _Scope.trash, icon: Icons.delete_outline_rounded),
        if (textLine != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 16, 10, 0),
            child: Text(
              textLine,
              style: const TextStyle(
                color: PbColors.text3,
                fontSize: 12,
                height: 1.5,
              ),
            ),
          ),
      ],
    );
  }

  Widget _body() {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              _error!,
              textAlign: TextAlign.center,
              style: const TextStyle(color: PbColors.text, fontSize: 14),
            ),
            const SizedBox(height: 8),
            TextButton(onPressed: _load, child: const Text('重试')),
          ],
        ),
      );
    }
    final docs = _list?.docs ?? const <Doc>[];
    final title = switch (_scope) {
      _Scope.all => _query.isEmpty ? '全部文档' : '搜索「$_query」',
      _Scope.folder => _arg,
      _Scope.wechat => '微信里收到的文件',
      _Scope.chat => '微信「$_argLabel」',
      _Scope.project => '项目 $_arg',
      _Scope.trash => '回收站（30 天后清掉；微信文件只是隐藏）',
    };
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: Text(
            '$title · ${docs.length}${docs.length >= 500 ? '+' : ''} 份',
            style: const TextStyle(color: PbColors.text2, fontSize: 13),
          ),
        ),
        Expanded(
          child: docs.isEmpty
              ? Center(
                  child: Text(
                    _query.isNotEmpty
                        ? '没有找到'
                        : _scope == _Scope.trash
                            ? '回收站是空的'
                            : '还没有文档。点「上传」，或者把文件放进文档文件夹，过几分钟就会出现在这里。',
                    style: const TextStyle(color: PbColors.text2, fontSize: 13),
                  ),
                )
              : ListView.separated(
                  padding: const EdgeInsets.only(bottom: 48),
                  itemCount: docs.length,
                  separatorBuilder: (_, __) => const SizedBox(height: 6),
                  itemBuilder: (_, i) => _row(docs[i]),
                ),
        ),
      ],
    );
  }

  Widget _row(Doc d) {
    final fmt = DateFormat('yyyy-MM-dd HH:mm');
    final when = d.when;
    final meta = [
      d.place,
      if (when != null) fmt.format(when),
      formatDocSize(d.size),
      if (d.rev > 1) '第 ${d.rev} 版',
    ].join(' · ');
    return Material(
      color: PbColors.surface,
      borderRadius: BorderRadius.circular(PbRadii.row),
      child: InkWell(
        borderRadius: BorderRadius.circular(PbRadii.row),
        onTap: () => _openDetail(d),
        child: Container(
          padding: const EdgeInsets.fromLTRB(12, 10, 10, 10),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(PbRadii.row),
            border: Border.all(color: PbColors.hairline),
          ),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              DocIcon(ext: d.ext),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      d.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 14,
                        height: 20 / 14,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      meta,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text2,
                        fontSize: 12,
                        height: 1.4,
                      ),
                    ),
                    if (d.snippet.isNotEmpty) ...[
                      const SizedBox(height: 4),
                      Text(
                        d.snippet.replaceAll(RegExp(r'\s+'), ' '),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          color: PbColors.text3,
                          fontSize: 12,
                          height: 1.5,
                        ),
                      ),
                    ],
                  ],
                ),
              ),
              const SizedBox(width: 8),
              if (_scope == _Scope.trash)
                TextButton(
                  onPressed: () async {
                    try {
                      await widget.api.undeleteDocument(d.id);
                      _toast('已恢复「${d.name}」');
                    } on DocsException catch (e) {
                      _toast(e.message);
                    }
                    _load();
                  },
                  child: const Text('恢复'),
                )
              else
                IconButton(
                  tooltip: '打开',
                  icon: const Icon(Icons.open_in_new_rounded, size: 18),
                  onPressed: () => openDocument(context, widget.api, d),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Opens [d] in the program the computer opens its kind of file with: the
/// file itself when the node is on this computer (edits there become a new
/// version at the next scan), else a copy downloaded for the purpose.
Future<void> openDocument(
  BuildContext context,
  ApiService api,
  Doc d, {
  String path = '',
  int? rev,
}) async {
  final messenger = ScaffoldMessenger.of(context);
  try {
    var target = path;
    if (target.isEmpty && rev == null) {
      target = (await api.documentDetail(d.id)).path;
    }
    if (target.isEmpty || rev != null || !File(target).existsSync()) {
      final tmp = await getTemporaryDirectory();
      final dir = Directory(
        p.join(tmp.path, 'rwc-documents', '${d.id}-${rev ?? d.rev}'),
      );
      await dir.create(recursive: true);
      target = p.join(dir.path, d.name);
      if (!File(target).existsSync()) {
        await api.downloadDocument(d.id, target, rev: rev);
      }
    }
    await openFolder(target);
  } on DocsException catch (e) {
    messenger.showSnackBar(SnackBar(content: Text('打不开：${e.message}')));
  } catch (_) {
    messenger.showSnackBar(const SnackBar(content: Text('打不开这个文件')));
  }
}

/// One document: where it came from, its versions, the Wiki pages citing
/// it, and what can be done with it.
class DocumentDetailDialog extends StatefulWidget {
  final ApiService api;
  final int id;
  final void Function(String slug)? onOpenWiki;

  const DocumentDetailDialog({
    super.key,
    required this.api,
    required this.id,
    this.onOpenWiki,
  });

  @override
  State<DocumentDetailDialog> createState() => _DocumentDetailDialogState();
}

class _DocumentDetailDialogState extends State<DocumentDetailDialog> {
  DocDetail? _detail;
  String? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final d = await widget.api.documentDetail(widget.id);
      if (mounted) setState(() => _detail = d);
    } on DocsException catch (e) {
      if (mounted) setState(() => _error = e.message);
    }
  }

  void _toast(String msg) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));

  Future<void> _run(Future<void> Function() f) async {
    setState(() => _busy = true);
    try {
      await f();
    } on DocsException catch (e) {
      _toast(e.message);
    }
    if (mounted) setState(() => _busy = false);
  }

  Future<void> _move(Doc d) async {
    final folder = TextEditingController(text: d.folder);
    final name = TextEditingController(text: d.name);
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('移动或改名'),
        content: SizedBox(
          width: 420,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                controller: folder,
                decoration: const InputDecoration(
                  labelText: '文件夹',
                  hintText: '例如 合同/2026，空着就是最外层',
                ),
              ),
              const SizedBox(height: 12),
              TextField(
                controller: name,
                decoration: const InputDecoration(labelText: '文件名'),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('保存'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    await _run(() async {
      await widget.api.moveDocument(
        d.id,
        folder: folder.text.trim(),
        name: name.text.trim(),
      );
      await _load();
    });
  }

  Future<void> _saveAs(Doc d, {int? rev}) async {
    final to = await FilePicker.platform.saveFile(
      dialogTitle: '另存为',
      fileName: d.name,
    );
    if (to == null) return;
    await _run(() async {
      await widget.api.downloadDocument(d.id, to, rev: rev);
      _toast('已存到 $to');
    });
  }

  Future<void> _showText(Doc d) async {
    await showDialog<void>(
      context: context,
      builder: (_) => _TextDialog(api: widget.api, doc: d),
    );
  }

  Future<void> _delete(Doc d) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删除「${d.name}」？'),
        content: Text(
          d.isWechat
              ? '微信里的文件只是不在文档区显示，原件仍在微信记录里。'
              : '放进回收站，30 天内可以恢复；以前的版本一起保留到那时。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: FilledButton.styleFrom(backgroundColor: PbColors.coral),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    await _run(() async {
      await widget.api.deleteDocument(d.id);
      if (mounted) Navigator.pop(context);
    });
  }

  @override
  Widget build(BuildContext context) {
    final detail = _detail;
    return Dialog(
      backgroundColor: PbColors.surface,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 640, maxHeight: 640),
        child: detail == null
            ? SizedBox(
                height: 200,
                child: Center(
                  child: _error != null
                      ? Text(
                          _error!,
                          style: const TextStyle(color: PbColors.text2),
                        )
                      : const CircularProgressIndicator(strokeWidth: 2.5),
                ),
              )
            : _content(detail),
      ),
    );
  }

  Widget _content(DocDetail detail) {
    final d = detail.doc;
    final fmt = DateFormat('yyyy-MM-dd HH:mm');
    final deleted = d.deletedAt != null;
    return Padding(
      padding: const EdgeInsets.all(24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              DocIcon(ext: d.ext),
              const SizedBox(width: 12),
              Expanded(
                child: SelectableText(
                  d.name,
                  style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 18,
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ),
              IconButton(
                icon: const Icon(Icons.close_rounded),
                onPressed: () => Navigator.pop(context),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            '${d.place} · ${formatDocSize(d.size)} · #${d.id}'
            '${d.textStatus.isEmpty || !detail.textEnabled ? '' : ' · ${docTextLabel(d.textStatus)}'}',
            style: const TextStyle(color: PbColors.text2, fontSize: 12.5),
          ),
          const SizedBox(height: 16),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              FilledButton.icon(
                onPressed: _busy || deleted
                    ? null
                    : () => openDocument(
                          context,
                          widget.api,
                          d,
                          path: detail.path,
                        ),
                icon: const Icon(Icons.open_in_new_rounded, size: 16),
                label: const Text('打开'),
              ),
              if (detail.path.isNotEmpty && !deleted)
                OutlinedButton.icon(
                  onPressed: () => revealInFileManager(detail.path),
                  icon: const Icon(Icons.folder_open_rounded, size: 16),
                  label: Text(revealLabel()),
                ),
              OutlinedButton(
                onPressed: _busy ? null : () => _saveAs(d),
                child: const Text('另存为…'),
              ),
              if (detail.textEnabled &&
                  (d.textStatus == 'ok' || d.textStatus == 'truncated'))
                OutlinedButton(
                  onPressed: () => _showText(d),
                  child: const Text('看正文'),
                ),
              if (!d.isWechat && !deleted)
                OutlinedButton(
                  onPressed: _busy ? null : () => _move(d),
                  child: const Text('移动/改名'),
                ),
              if (detail.path.isNotEmpty)
                OutlinedButton(
                  onPressed: () async {
                    await Clipboard.setData(ClipboardData(text: detail.path));
                    _toast('已复制路径');
                  },
                  child: const Text('复制路径'),
                ),
              if (!deleted)
                TextButton(
                  onPressed: _busy ? null : () => _delete(d),
                  style: TextButton.styleFrom(foregroundColor: PbColors.coral),
                  child: const Text('删除'),
                ),
            ],
          ),
          const SizedBox(height: 18),
          Flexible(
            child: ListView(
              shrinkWrap: true,
              children: [
                const _Label('来源'),
                for (final s in d.sources)
                  _Line(
                    '${docSourceLabel(s.source)}'
                    '${s.source == docSourceWechat ? (d.sourceName.isEmpty ? '' : '「${d.sourceName}」') : s.sourceRef.isEmpty ? '' : '：${s.sourceRef}'}'
                    '${s.createdAt == null ? '' : ' · ${fmt.format(s.createdAt!)}'}',
                  ),
                if (d.sources.isEmpty) _Line(docSourceLabel(d.source)),
                const SizedBox(height: 12),
                _Label('版本（当前第 ${d.rev} 版）'),
                _Line(
                  '第 ${d.rev} 版 · 当前 · ${d.updatedAt == null ? '' : fmt.format(d.updatedAt!)}',
                ),
                for (final v in detail.versions)
                  Row(
                    children: [
                      Expanded(
                        child: _Line(
                          '第 ${v.rev} 版 · ${formatDocSize(v.size)}'
                          '${v.author.isEmpty ? '' : ' · ${v.author}'}'
                          '${v.createdAt == null ? '' : ' · ${fmt.format(v.createdAt!)}'}',
                        ),
                      ),
                      TextButton(
                        onPressed: () =>
                            openDocument(context, widget.api, d, rev: v.rev),
                        child: const Text('打开'),
                      ),
                      TextButton(
                        onPressed: _busy || deleted
                            ? null
                            : () => _run(() async {
                                  await widget.api.restoreDocumentVersion(
                                    d.id,
                                    v.rev,
                                  );
                                  _toast('已恢复成第 ${v.rev} 版的内容');
                                  await _load();
                                }),
                        child: const Text('恢复成这版'),
                      ),
                    ],
                  ),
                if (detail.wiki.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  const _Label('引用它的 Wiki 页'),
                  Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    children: [
                      for (final w in detail.wiki)
                        ActionChip(
                          label: Text(w.title.isEmpty ? w.slug : w.title),
                          onPressed: widget.onOpenWiki == null
                              ? null
                              : () {
                                  Navigator.pop(context);
                                  widget.onOpenWiki!(w.slug);
                                },
                        ),
                    ],
                  ),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _TextDialog extends StatelessWidget {
  final ApiService api;
  final Doc doc;
  const _TextDialog({required this.api, required this.doc});

  @override
  Widget build(BuildContext context) {
    return Dialog(
      backgroundColor: PbColors.surface,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 760, maxHeight: 720),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      '${doc.name} · 正文',
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 16,
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                  ),
                  IconButton(
                    icon: const Icon(Icons.close_rounded),
                    onPressed: () => Navigator.pop(context),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              Expanded(
                child: FutureBuilder(
                  future: api.documentText(doc.id, limit: 200000),
                  builder: (_, snap) {
                    if (snap.hasError) {
                      return Center(
                        child: Text(
                          '${snap.error}',
                          style: const TextStyle(color: PbColors.text2),
                        ),
                      );
                    }
                    if (!snap.hasData) {
                      return const Center(
                        child: CircularProgressIndicator(strokeWidth: 2.5),
                      );
                    }
                    final t = snap.data!;
                    return SingleChildScrollView(
                      child: SelectableText(
                        t.text.length < t.total
                            ? '${t.text}\n\n…（共 ${t.total} 字，只显示前 ${t.text.length} 字）'
                            : t.text,
                        style: const TextStyle(
                          color: PbColors.text,
                          fontSize: 13.5,
                          height: 1.7,
                        ),
                      ),
                    );
                  },
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// A document's kind as a small coloured square with its extension.
class DocIcon extends StatelessWidget {
  final String ext;
  final double size;
  const DocIcon({super.key, required this.ext, this.size = 38});

  @override
  Widget build(BuildContext context) {
    final color = switch (ext) {
      'pdf' => PbColors.coral,
      'doc' || 'docx' || 'wps' || 'odt' || 'rtf' => PbColors.cyan,
      'xls' || 'xlsx' || 'csv' || 'et' || 'ods' => PbColors.green,
      'ppt' || 'pptx' || 'dps' || 'odp' || 'key' => PbColors.amber,
      'md' || 'txt' => PbColors.violet,
      _ => PbColors.text2,
    };
    final label = ext.isEmpty ? '?' : ext.toUpperCase();
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(size * 0.3),
      ),
      alignment: Alignment.center,
      child: Text(
        label.length > 4 ? label.substring(0, 4) : label,
        style: TextStyle(
          color: color,
          fontSize: size * 0.26,
          fontWeight: FontWeight.w700,
        ),
      ),
    );
  }
}

class _Label extends StatelessWidget {
  final String text;
  const _Label(this.text);

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(10, 0, 10, 6),
        child: Text(
          text,
          style: const TextStyle(
            color: PbColors.text3,
            fontSize: 12,
            fontWeight: FontWeight.w600,
          ),
        ),
      );
}

class _Line extends StatelessWidget {
  final String text;
  const _Line(this.text);

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(10, 3, 10, 3),
        child: Text(
          text,
          style: const TextStyle(color: PbColors.text, fontSize: 13),
        ),
      );
}

const double _kSide = 36;

const kDocPageTitle = TextStyle(
  color: PbColors.text,
  fontSize: 30,
  height: 38 / 30,
  letterSpacing: 0.5,
  fontWeight: FontWeight.w700,
);

/// The 文档 page's title: 文档 and Wiki side by side, the one showing in
/// full colour, the other a click away.
class DocWikiSwitch extends StatelessWidget {
  final bool wiki;
  final ValueChanged<bool> onChanged;

  const DocWikiSwitch({super.key, required this.wiki, required this.onChanged});

  @override
  Widget build(BuildContext context) {
    Widget item(String label, bool on, bool value) => MouseRegion(
          cursor: on ? MouseCursor.defer : SystemMouseCursors.click,
          child: GestureDetector(
            onTap: on ? null : () => onChanged(value),
            child: Text(label,
                maxLines: 1,
                style: kDocPageTitle.copyWith(
                    color: on ? PbColors.text : PbColors.text3)),
          ),
        );
    return Row(mainAxisSize: MainAxisSize.min, children: [
      item('文档', !wiki, false),
      const SizedBox(width: 20),
      item('Wiki', wiki, true),
    ]);
  }
}
