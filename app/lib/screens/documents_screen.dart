import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:intl/intl.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';
import 'package:webview_flutter/webview_flutter.dart';

import '../agents/agent_rich.dart';
import '../documents/document_models.dart';
import '../services/api_service.dart';
import '../services/connection_service.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_phone.dart';

/// The phone's 文档 tab: the owner's 文档区, searched by name (and by text
/// when 文档检索 is on), opened on the phone; the Wiki is read from here.
class DocumentsScreen extends StatefulWidget {
  /// For tests: the node to talk to.
  final ApiService? api;

  const DocumentsScreen({super.key, this.api});

  @override
  State<DocumentsScreen> createState() => _DocumentsScreenState();
}

enum _Filter { all, wechat, trash }

class _DocumentsScreenState extends State<DocumentsScreen> {
  ApiService? _api;
  DocList? _list;
  String? _error;
  bool _loading = true;
  _Filter _filter = _Filter.all;
  String _folder = '';
  DocOverview _overview = const DocOverview();

  final _search = TextEditingController();
  Timer? _delay;
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    ConnectionService.serverChanged.addListener(_reconnect);
    _reconnect();
  }

  @override
  void dispose() {
    ConnectionService.serverChanged.removeListener(_reconnect);
    _delay?.cancel();
    _search.dispose();
    super.dispose();
  }

  Future<void> _reconnect() async {
    _api = widget.api;
    if (_api == null) {
      final conn = ConnectionService();
      final url = await conn.getSavedServer();
      if (url != null && url.isNotEmpty) {
        _api = ApiService(url, deviceId: await conn.getDeviceId());
      }
    }
    await _load();
  }

  Future<void> _load() async {
    final api = _api;
    final seq = ++_seq;
    if (api == null) {
      setState(() {
        _loading = false;
        _error = '还没有连上存储节点';
      });
      return;
    }
    setState(() => _error = null);
    try {
      final overview = api.documentOverview();
      final list = await api.listDocuments(
        folder: _folder,
        recursive: _folder.isNotEmpty,
        source: _filter == _Filter.wechat ? docSourceWechat : '',
        trash: _filter == _Filter.trash,
        query: _search.text.trim(),
      );
      final o = await overview;
      if (seq != _seq || !mounted) return;
      setState(() {
        _list = list;
        _overview = o;
      });
    } on DocsException catch (e) {
      if (seq == _seq) _error = e.message;
    } catch (_) {
      if (seq == _seq) _error = '读取文档失败';
    }
    if (seq == _seq && mounted) setState(() => _loading = false);
  }

  void _toast(String msg) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));

  Future<void> _upload() async {
    final api = _api;
    if (api == null) return;
    final picked = await FilePicker.platform.pickFiles(allowMultiple: true);
    if (picked == null) return;
    for (final f in picked.files) {
      if (f.path == null) continue;
      try {
        final r = await api.uploadDocument(
          f.path!,
          folder: _folder,
          name: f.name,
        );
        _toast('${r.doc.name}：${docOutcomeLabel(r.outcome)}');
      } on DocsException catch (e) {
        _toast('${f.name} 没存进去：${e.message}');
      }
    }
    _load();
  }

  Future<void> _pickFolder() async {
    final folders = _overview.folders;
    final picked = await showModalBottomSheet<String>(
      context: context,
      backgroundColor: PbColors.surface,
      builder: (ctx) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            ListTile(
              title: const Text('全部文件夹'),
              trailing:
                  _folder.isEmpty ? const Icon(Icons.check_rounded) : null,
              onTap: () => Navigator.pop(ctx, ''),
            ),
            for (final f in folders)
              ListTile(
                contentPadding: EdgeInsets.only(
                  left: 16.0 + 16 * (f.path.split('/').length - 1),
                  right: 16,
                ),
                title: Text(f.path.split('/').last),
                subtitle: Text('${f.count} 份'),
                trailing:
                    _folder == f.path ? const Icon(Icons.check_rounded) : null,
                onTap: () => Navigator.pop(ctx, f.path),
              ),
          ],
        ),
      ),
    );
    if (picked == null) return;
    setState(() {
      _folder = picked;
      _filter = _Filter.all;
    });
    _load();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      body: SafeArea(
        bottom: false,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            PbPhoneHeader(
              title: '文档',
              actions: [
                PbCircleButton(
                  tooltip: 'Wiki',
                  icon: const Icon(Icons.menu_book_rounded),
                  onTap: _api == null
                      ? null
                      : () => Navigator.of(context).push(
                            MaterialPageRoute(
                              builder: (_) => WikiScreen(api: _api!),
                            ),
                          ),
                ),
                PbCircleButton(
                  tooltip: '上传',
                  icon: const Icon(Icons.add_rounded),
                  onTap: _api == null ? null : _upload,
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
              child: TextField(
                controller: _search,
                textInputAction: TextInputAction.search,
                onChanged: (_) {
                  _delay?.cancel();
                  _delay = Timer(const Duration(milliseconds: 350), _load);
                },
                decoration: InputDecoration(
                  isDense: true,
                  hintText: _overview.textEnabled ? '搜文件名和正文' : '搜文件名',
                  prefixIcon: const Icon(Icons.search_rounded, size: 20),
                  filled: true,
                  fillColor: PbColors.surface,
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                    borderSide: BorderSide.none,
                  ),
                ),
              ),
            ),
            SizedBox(
              height: 40,
              child: ListView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.symmetric(horizontal: 16),
                children: [
                  _chip(
                    _folder.isEmpty ? '文件夹' : _folder.split('/').last,
                    _folder.isNotEmpty,
                    _pickFolder,
                    icon: Icons.folder_outlined,
                  ),
                  _chip('全部', _filter == _Filter.all && _folder.isEmpty, () {
                    setState(() {
                      _filter = _Filter.all;
                      _folder = '';
                    });
                    _load();
                  }),
                  _chip('来自微信', _filter == _Filter.wechat, () {
                    setState(() {
                      _filter = _Filter.wechat;
                      _folder = '';
                    });
                    _load();
                  }),
                  _chip('回收站', _filter == _Filter.trash, () {
                    setState(() {
                      _filter = _Filter.trash;
                      _folder = '';
                    });
                    _load();
                  }),
                ],
              ),
            ),
            Expanded(child: _body()),
          ],
        ),
      ),
    );
  }

  Widget _chip(String label, bool on, VoidCallback onTap, {IconData? icon}) =>
      Padding(
        padding: const EdgeInsets.only(right: 8),
        child: ChoiceChip(
          avatar: icon == null ? null : Icon(icon, size: 16),
          label: Text(label),
          selected: on,
          onSelected: (_) => onTap(),
        ),
      );

  Widget _body() {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 32),
              child: Text(
                _error!,
                textAlign: TextAlign.center,
                style: const TextStyle(color: PbColors.text2),
              ),
            ),
            TextButton(onPressed: _reconnect, child: const Text('重试')),
          ],
        ),
      );
    }
    final docs = _list?.docs ?? const <Doc>[];
    return RefreshIndicator(
      onRefresh: _load,
      child: docs.isEmpty
          ? ListView(
              children: const [
                SizedBox(height: 120),
                Center(
                  child: Text('没有文档', style: TextStyle(color: PbColors.text3)),
                ),
              ],
            )
          : ListView.separated(
              // Clear of the floating tab bar.
              padding: const EdgeInsets.fromLTRB(16, 6, 16, 118),
              itemCount: docs.length,
              separatorBuilder: (_, __) => const SizedBox(height: 6),
              itemBuilder: (_, i) => _row(docs[i]),
            ),
    );
  }

  Widget _row(Doc d) {
    final fmt = DateFormat('yyyy-MM-dd');
    final when = d.when;
    return Material(
      color: PbColors.surface,
      borderRadius: BorderRadius.circular(PbRadii.row),
      child: InkWell(
        borderRadius: BorderRadius.circular(PbRadii.row),
        onTap: () async {
          await Navigator.of(context).push(
            MaterialPageRoute(
              builder: (_) => DocumentScreen(api: _api!, id: d.id),
            ),
          );
          _load();
        },
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              PhoneDocIcon(ext: d.ext),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      d.name,
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 15,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    const SizedBox(height: 3),
                    Text(
                      [
                        d.place,
                        if (when != null) fmt.format(when),
                        formatDocSize(d.size),
                      ].join(' · '),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text2,
                        fontSize: 12.5,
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
                          fontSize: 12.5,
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// One document on the phone: what it is, open it, read its text.
class DocumentScreen extends StatefulWidget {
  final ApiService api;
  final int id;
  const DocumentScreen({super.key, required this.api, required this.id});

  @override
  State<DocumentScreen> createState() => _DocumentScreenState();
}

class _DocumentScreenState extends State<DocumentScreen> {
  DocDetail? _detail;
  String? _error;
  bool _opening = false;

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

  /// iOS shows PDF, Word, Excel and slides itself in a web view; elsewhere
  /// the text 文档检索 read is what the phone can show.
  Future<void> _open(Doc d) async {
    if (!Platform.isIOS) {
      _readText(d);
      return;
    }
    setState(() => _opening = true);
    try {
      final tmp = await getTemporaryDirectory();
      final dir = Directory(
        p.join(tmp.path, 'rwc-documents', '${d.id}-${d.rev}'),
      );
      await dir.create(recursive: true);
      final path = p.join(dir.path, d.name);
      if (!File(path).existsSync()) {
        await widget.api.downloadDocument(d.id, path);
      }
      if (!mounted) return;
      await Navigator.of(context).push(
        MaterialPageRoute(
          builder: (_) => _FileViewer(title: d.name, path: path),
        ),
      );
    } on DocsException catch (e) {
      _toast('打不开：${e.message}');
    }
    if (mounted) setState(() => _opening = false);
  }

  void _readText(Doc d) => Navigator.of(context).push(
        MaterialPageRoute(
          builder: (_) => _TextScreen(api: widget.api, doc: d),
        ),
      );

  @override
  Widget build(BuildContext context) {
    final detail = _detail;
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(backgroundColor: PbColors.bg, title: const Text('文档')),
      body: detail == null
          ? Center(
              child: _error != null
                  ? Text(_error!, style: const TextStyle(color: PbColors.text2))
                  : const CircularProgressIndicator(strokeWidth: 2.5),
            )
          : _content(detail),
    );
  }

  Widget _content(DocDetail detail) {
    final d = detail.doc;
    final fmt = DateFormat('yyyy-MM-dd HH:mm');
    final hasText = detail.textEnabled &&
        (d.textStatus == 'ok' || d.textStatus == 'truncated');
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 40),
      children: [
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            PhoneDocIcon(ext: d.ext, size: 48),
            const SizedBox(width: 14),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  SelectableText(
                    d.name,
                    style: const TextStyle(
                      color: PbColors.text,
                      fontSize: 18,
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    '${d.place} · ${formatDocSize(d.size)} · 第 ${d.rev} 版',
                    style: const TextStyle(color: PbColors.text2, fontSize: 13),
                  ),
                ],
              ),
            ),
          ],
        ),
        const SizedBox(height: 18),
        Row(
          children: [
            if (Platform.isIOS)
              Expanded(
                child: FilledButton.icon(
                  onPressed:
                      _opening || d.deletedAt != null ? null : () => _open(d),
                  icon: _opening
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.visibility_outlined, size: 18),
                  label: const Text('打开'),
                ),
              ),
            if (Platform.isIOS && hasText) const SizedBox(width: 10),
            if (hasText)
              Expanded(
                child: OutlinedButton.icon(
                  onPressed: () => _readText(d),
                  icon: const Icon(Icons.notes_rounded, size: 18),
                  label: const Text('看正文'),
                ),
              ),
          ],
        ),
        if (d.deletedAt != null) ...[
          const SizedBox(height: 10),
          OutlinedButton(
            onPressed: () async {
              try {
                await widget.api.undeleteDocument(d.id);
                _toast('已恢复');
                _load();
              } on DocsException catch (e) {
                _toast(e.message);
              }
            },
            child: const Text('从回收站恢复'),
          ),
        ],
        if (detail.textEnabled && d.textStatus.isNotEmpty) ...[
          const SizedBox(height: 10),
          Text(
            docTextLabel(d.textStatus),
            style: const TextStyle(color: PbColors.text3, fontSize: 12.5),
          ),
        ],
        const SizedBox(height: 22),
        PbSurfaceCard(
          child: Column(
            children: [
              for (var i = 0; i < d.sources.length; i++) ...[
                if (i > 0) const PbRowDivider(),
                PbSettingRow(
                  icon: Icons.input_rounded,
                  title: docSourceLabel(d.sources[i].source),
                  subtitle: [
                    if (d.sources[i].source == docSourceWechat)
                      d.sourceName
                    else
                      d.sources[i].sourceRef,
                    if (d.sources[i].createdAt != null)
                      fmt.format(d.sources[i].createdAt!),
                  ].where((s) => s.isNotEmpty).join(' · '),
                ),
              ],
            ],
          ),
        ),
        if (detail.versions.isNotEmpty) ...[
          const SizedBox(height: 16),
          const _PhoneLabel('以前的版本（在电脑上可以打开和恢复）'),
          PbSurfaceCard(
            child: Column(
              children: [
                for (var i = 0; i < detail.versions.length; i++) ...[
                  if (i > 0) const PbRowDivider(),
                  PbSettingRow(
                    icon: Icons.history_rounded,
                    title: '第 ${detail.versions[i].rev} 版',
                    subtitle: [
                      formatDocSize(detail.versions[i].size),
                      if (detail.versions[i].createdAt != null)
                        fmt.format(detail.versions[i].createdAt!),
                    ].join(' · '),
                  ),
                ],
              ],
            ),
          ),
        ],
        if (detail.wiki.isNotEmpty) ...[
          const SizedBox(height: 16),
          const _PhoneLabel('引用它的 Wiki 页'),
          PbSurfaceCard(
            child: Column(
              children: [
                for (var i = 0; i < detail.wiki.length; i++) ...[
                  if (i > 0) const PbRowDivider(),
                  PbSettingRow(
                    icon: Icons.menu_book_rounded,
                    title: detail.wiki[i].title.isEmpty
                        ? detail.wiki[i].slug
                        : detail.wiki[i].title,
                    onTap: () => Navigator.of(context).push(
                      MaterialPageRoute(
                        builder: (_) => WikiPageScreen(
                          api: widget.api,
                          slug: detail.wiki[i].slug,
                        ),
                      ),
                    ),
                  ),
                ],
              ],
            ),
          ),
        ],
      ],
    );
  }
}

class _FileViewer extends StatefulWidget {
  final String title;
  final String path;
  const _FileViewer({required this.title, required this.path});

  @override
  State<_FileViewer> createState() => _FileViewerState();
}

class _FileViewerState extends State<_FileViewer> {
  late final WebViewController _web = WebViewController()
    ..loadFile(widget.path);

  @override
  Widget build(BuildContext context) => Scaffold(
        backgroundColor: PbColors.bg,
        appBar: AppBar(
          backgroundColor: PbColors.bg,
          title: Text(widget.title, overflow: TextOverflow.ellipsis),
        ),
        body: WebViewWidget(controller: _web),
      );
}

class _TextScreen extends StatelessWidget {
  final ApiService api;
  final Doc doc;
  const _TextScreen({required this.api, required this.doc});

  @override
  Widget build(BuildContext context) => Scaffold(
        backgroundColor: PbColors.bg,
        appBar: AppBar(
          backgroundColor: PbColors.bg,
          title: Text(doc.name, overflow: TextOverflow.ellipsis),
        ),
        body: FutureBuilder(
          future: api.documentText(doc.id, limit: 100000),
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
            if (t.text.isEmpty) {
              return const Center(
                child: Text('没有读到正文', style: TextStyle(color: PbColors.text2)),
              );
            }
            return SingleChildScrollView(
              padding: const EdgeInsets.fromLTRB(18, 8, 18, 40),
              child: SelectableText(
                t.text.length < t.total
                    ? '${t.text}\n\n…（共 ${t.total} 字，只显示前 ${t.text.length} 字）'
                    : t.text,
                style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 16,
                  height: 1.75,
                ),
              ),
            );
          },
        ),
      );
}

/// The Wiki on the phone: read only, by kind, searchable.
class WikiScreen extends StatefulWidget {
  final ApiService api;
  const WikiScreen({super.key, required this.api});

  @override
  State<WikiScreen> createState() => _WikiScreenState();
}

class _WikiScreenState extends State<WikiScreen> {
  List<WikiPage>? _pages;
  String? _error;
  final _search = TextEditingController();
  Timer? _delay;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _delay?.cancel();
    _search.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final pages = await widget.api.wikiPages(query: _search.text.trim());
      if (mounted) {
        setState(() {
          _pages = pages;
          _error = null;
        });
      }
    } on DocsException catch (e) {
      if (mounted) {
        setState(
          () => _error = e.status == 404 ? 'Wiki 插件没有打开，或节点还没升级' : e.message,
        );
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final pages = _pages;
    final byKind = <String, List<WikiPage>>{};
    for (final p in pages ?? const <WikiPage>[]) {
      byKind.putIfAbsent(p.kind, () => []).add(p);
    }
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(backgroundColor: PbColors.bg, title: const Text('Wiki')),
      body: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
            child: TextField(
              controller: _search,
              onChanged: (_) {
                _delay?.cancel();
                _delay = Timer(const Duration(milliseconds: 350), _load);
              },
              decoration: InputDecoration(
                isDense: true,
                hintText: '搜页名和内容',
                prefixIcon: const Icon(Icons.search_rounded, size: 20),
                filled: true,
                fillColor: PbColors.surface,
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(14),
                  borderSide: BorderSide.none,
                ),
              ),
            ),
          ),
          Expanded(
            child: _error != null
                ? Center(
                    child: Text(
                      _error!,
                      style: const TextStyle(color: PbColors.text2),
                    ),
                  )
                : pages == null
                    ? const Center(
                        child: CircularProgressIndicator(strokeWidth: 2.5),
                      )
                    : pages.isEmpty
                        ? const Center(
                            child: Padding(
                              padding: EdgeInsets.all(32),
                              child: Text(
                                '还没有页面。电脑上的 AI 整理资料时会写进来。',
                                textAlign: TextAlign.center,
                                style: TextStyle(color: PbColors.text2),
                              ),
                            ),
                          )
                        : ListView(
                            padding: const EdgeInsets.fromLTRB(16, 0, 16, 40),
                            children: [
                              for (final kind in [
                                ...wikiKinds.where(byKind.containsKey),
                                ...byKind.keys
                                    .where((k) => !wikiKinds.contains(k)),
                              ]) ...[
                                _PhoneLabel(
                                  '${wikiKindLabel(kind)}（${byKind[kind]!.length}）',
                                ),
                                PbSurfaceCard(
                                  child: Column(
                                    children: [
                                      for (var i = 0;
                                          i < byKind[kind]!.length;
                                          i++) ...[
                                        if (i > 0) const PbRowDivider(),
                                        PbSettingRow(
                                          icon: Icons.article_outlined,
                                          title: byKind[kind]![i].display,
                                          onTap: () =>
                                              Navigator.of(context).push(
                                            MaterialPageRoute(
                                              builder: (_) => WikiPageScreen(
                                                api: widget.api,
                                                slug: byKind[kind]![i].slug,
                                              ),
                                            ),
                                          ),
                                        ),
                                      ],
                                    ],
                                  ),
                                ),
                                const SizedBox(height: 16),
                              ],
                            ],
                          ),
          ),
        ],
      ),
    );
  }
}

/// One Wiki page on the phone, its [[links]] opening the pages they name.
class WikiPageScreen extends StatefulWidget {
  final ApiService api;
  final String slug;
  const WikiPageScreen({super.key, required this.api, required this.slug});

  @override
  State<WikiPageScreen> createState() => _WikiPageScreenState();
}

class _WikiPageScreenState extends State<WikiPageScreen> {
  late final Future<WikiPageView> _view = widget.api.wikiPage(widget.slug);

  void _go(String slug) => Navigator.of(context).push(
        MaterialPageRoute(
          builder: (_) => WikiPageScreen(api: widget.api, slug: slug),
        ),
      );

  @override
  Widget build(BuildContext context) {
    final fmt = DateFormat('yyyy-MM-dd');
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(backgroundColor: PbColors.bg),
      body: FutureBuilder<WikiPageView>(
        future: _view,
        builder: (_, snap) {
          if (snap.hasError) {
            final e = snap.error;
            return Center(
              child: Text(
                e is DocsException && e.status == 404
                    ? '还没有「${widget.slug}」这一页'
                    : '$e',
                style: const TextStyle(color: PbColors.text2),
              ),
            );
          }
          if (!snap.hasData) {
            return const Center(
              child: CircularProgressIndicator(strokeWidth: 2.5),
            );
          }
          final v = snap.data!;
          final p = v.page;
          return ListView(
            padding: const EdgeInsets.fromLTRB(18, 0, 18, 48),
            children: [
              Text(
                p.display,
                style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 24,
                  fontWeight: FontWeight.w700,
                ),
              ),
              const SizedBox(height: 4),
              Text(
                '${wikiKindLabel(p.kind)} · 第 ${p.rev} 版'
                '${p.updatedAt == null ? '' : ' · ${fmt.format(p.updatedAt!)}'}',
                style: const TextStyle(color: PbColors.text3, fontSize: 12.5),
              ),
              const SizedBox(height: 14),
              SelectionArea(
                child: AgentMarkdown(
                  wikiLinkify(p.body),
                  onLinkTap: (url) {
                    final slug = wikiSlugOfLink(url);
                    if (slug == null) return false;
                    _go(slug);
                    return true;
                  },
                ),
              ),
              if (v.sources.isNotEmpty) ...[
                const SizedBox(height: 22),
                const _PhoneLabel('出处'),
                for (final s in v.sources)
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: 4),
                    child: s.documentId > 0 && !s.missing
                        ? InkWell(
                            onTap: () => Navigator.of(context).push(
                              MaterialPageRoute(
                                builder: (_) => DocumentScreen(
                                  api: widget.api,
                                  id: s.documentId,
                                ),
                              ),
                            ),
                            child: Text(
                              '· ${s.text} · 文档「${s.documentName}」',
                              style: const TextStyle(
                                color: PbColors.cyan,
                                fontSize: 14,
                              ),
                            ),
                          )
                        : Text(
                            '· ${s.text}${s.missing ? '（文档区里已经没有这份文档）' : ''}',
                            style: const TextStyle(
                              color: PbColors.text2,
                              fontSize: 14,
                            ),
                          ),
                  ),
              ],
              if (v.backlinks.isNotEmpty) ...[
                const SizedBox(height: 18),
                const _PhoneLabel('链接到这一页的'),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: [
                    for (final b in v.backlinks)
                      ActionChip(label: Text(b), onPressed: () => _go(b)),
                  ],
                ),
              ],
            ],
          );
        },
      ),
    );
  }
}

class PhoneDocIcon extends StatelessWidget {
  final String ext;
  final double size;
  const PhoneDocIcon({super.key, required this.ext, this.size = 40});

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

class _PhoneLabel extends StatelessWidget {
  final String text;
  const _PhoneLabel(this.text);

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(4, 0, 4, 8),
        child: Text(
          text,
          style: const TextStyle(
            color: PbColors.text2,
            fontSize: 13,
            fontWeight: FontWeight.w600,
          ),
        ),
      );
}
