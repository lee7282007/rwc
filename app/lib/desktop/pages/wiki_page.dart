import 'dart:async';

import 'package:flutter/material.dart';
import 'package:intl/intl.dart';
import 'package:window_manager/window_manager.dart';

import '../../agents/agent_rich.dart';
import '../../documents/document_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import 'documents_page.dart' show DocumentDetailDialog, kDocPageTitle;

/// Wiki: the pages the AI tools keep about the owner's people, places,
/// trips, projects and topics, linked with [[…]]. The owner reads them
/// here, and can correct one; a page changed meanwhile is not overwritten.
class WikiDesktopPage extends StatefulWidget {
  final ApiService api;

  /// The page to show first, e.g. one a document is cited by.
  final String? initialSlug;

  /// In place of the title 「Wiki」: the 文档 page's 文档 | Wiki switch.
  final Widget? title;

  const WikiDesktopPage(
      {super.key, required this.api, this.initialSlug, this.title});

  @override
  State<WikiDesktopPage> createState() => _WikiDesktopPageState();
}

class _WikiDesktopPageState extends State<WikiDesktopPage> {
  List<WikiPage>? _pages;
  String? _error;
  final _search = TextEditingController();
  Timer? _searchDelay;

  String? _slug;
  WikiPageView? _view;
  String? _viewError;
  bool _editing = false;

  /// The slugs walked through, for 返回.
  final List<String> _trail = [];

  @override
  void initState() {
    super.initState();
    _loadList();
    if (widget.initialSlug != null) _open(widget.initialSlug!);
  }

  @override
  void dispose() {
    _searchDelay?.cancel();
    _search.dispose();
    super.dispose();
  }

  void _toast(String msg) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));

  Future<void> _loadList() async {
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
          () => _error = e.status == 404
              ? 'Wiki 插件没有打开，或节点还没升级。到「设置 › 插件」里打开 Wiki。'
              : e.message,
        );
      }
    }
  }

  Future<void> _open(String slug, {bool push = true}) async {
    if (push && _slug != null && _slug != slug) _trail.add(_slug!);
    setState(() {
      _slug = slug;
      _view = null;
      _viewError = null;
      _editing = false;
    });
    try {
      final v = await widget.api.wikiPage(slug);
      if (mounted && _slug == slug) setState(() => _view = v);
    } on DocsException catch (e) {
      if (mounted && _slug == slug) {
        setState(
          () => _viewError = e.status == 404 ? '还没有「$slug」这一页' : e.message,
        );
      }
    }
  }

  void _back() {
    if (_trail.isEmpty) return;
    _open(_trail.removeLast(), push: false);
  }

  void _new([String slug = '']) {
    setState(() {
      _slug = slug;
      _view = WikiPageView(
        WikiPage(slug: slug),
        const [],
        const [],
        const [],
        const [],
      );
      _viewError = null;
      _editing = true;
    });
  }

  Future<void> _history() async {
    final slug = _slug;
    if (slug == null) return;
    await showDialog<void>(
      context: context,
      builder: (_) => _HistoryDialog(api: widget.api, slug: slug),
    );
  }

  Future<void> _delete(WikiPage p) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删除「${p.display}」？'),
        content: const Text('历史版本会留着，以后可以照着重写。'),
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
    try {
      await widget.api.deleteWikiPage(p.slug, p.rev);
      setState(() {
        _slug = null;
        _view = null;
      });
      _loadList();
    } on DocsException catch (e) {
      _toast(e.message);
    }
  }

  Future<void> _save(WikiPage page, int baseRev) async {
    try {
      await widget.api.putWikiPage(page, baseRev);
      _toast('已保存');
      _loadList();
      _open(page.slug, push: false);
    } on DocsException catch (e) {
      _toast(e.message);
      if (e.status == 409) _open(page.slug, push: false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(36, 28, 36, 18),
            child: SizedBox(
              height: 60,
              child: Row(
                children: [
                  widget.title ?? const Text('Wiki', style: kDocPageTitle),
                  const SizedBox(width: 24),
                  SizedBox(
                    width: 300,
                    child: TextField(
                      controller: _search,
                      onChanged: (_) {
                        _searchDelay?.cancel();
                        _searchDelay = Timer(
                          const Duration(milliseconds: 300),
                          _loadList,
                        );
                      },
                      decoration: const InputDecoration(
                        isDense: true,
                        hintText: '搜页名和内容',
                        prefixIcon: Icon(Icons.search_rounded, size: 18),
                      ),
                    ),
                  ),
                  const Expanded(
                    child: DragToMoveArea(child: SizedBox.expand()),
                  ),
                  FilledButton.icon(
                    onPressed: () => _new(),
                    icon: const Icon(Icons.add_rounded, size: 16),
                    label: const Text('新建页'),
                  ),
                  const SizedBox(width: 10),
                  IconButton(
                    tooltip: '刷新',
                    icon: const Icon(Icons.refresh_rounded, size: 20),
                    onPressed: () {
                      _loadList();
                      if (_slug != null && !_editing) {
                        _open(_slug!, push: false);
                      }
                    },
                  ),
                ],
              ),
            ),
          ),
          Expanded(
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SizedBox(width: 260, child: _list()),
                const VerticalDivider(width: 1, color: PbColors.hairline),
                Expanded(child: _right()),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _list() {
    if (_error != null) {
      return Padding(
        padding: const EdgeInsets.all(24),
        child: Text(
          _error!,
          style: const TextStyle(color: PbColors.text2, height: 1.5),
        ),
      );
    }
    final pages = _pages;
    if (pages == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (pages.isEmpty) {
      return const Padding(
        padding: EdgeInsets.all(24),
        child: Text(
          '还没有页面。在电脑上让 Claude Code 或 Codex 整理资料时，它们会把查实的事写进 Wiki；也可以自己新建。',
          style: TextStyle(color: PbColors.text2, height: 1.6, fontSize: 13),
        ),
      );
    }
    final byKind = <String, List<WikiPage>>{};
    for (final p in pages) {
      byKind.putIfAbsent(p.kind, () => []).add(p);
    }
    return ListView(
      padding: const EdgeInsets.fromLTRB(26, 0, 12, 40),
      children: [
        for (final kind in [
          ...wikiKinds.where(byKind.containsKey),
          ...byKind.keys.where((k) => !wikiKinds.contains(k)),
        ]) ...[
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 10, 10, 4),
            child: Text(
              '${wikiKindLabel(kind)}（${byKind[kind]!.length}）',
              style: const TextStyle(
                color: PbColors.text3,
                fontSize: 12,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
          for (final p in byKind[kind]!)
            Material(
              color: p.slug == _slug ? PbColors.surface2 : Colors.transparent,
              borderRadius: BorderRadius.circular(10),
              child: InkWell(
                borderRadius: BorderRadius.circular(10),
                onTap: () => _open(p.slug),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 10,
                    vertical: 8,
                  ),
                  child: Text(
                    p.display,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      color: p.slug == _slug ? PbColors.text : PbColors.text2,
                      fontSize: 13.5,
                    ),
                  ),
                ),
              ),
            ),
        ],
      ],
    );
  }

  Widget _right() {
    if (_slug == null) {
      return const Center(
        child: Text(
          '选左边的一页',
          style: TextStyle(color: PbColors.text3, fontSize: 13),
        ),
      );
    }
    if (_viewError != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(_viewError!, style: const TextStyle(color: PbColors.text2)),
            const SizedBox(height: 10),
            if (_viewError!.startsWith('还没有'))
              FilledButton(
                onPressed: () => _new(_slug!),
                child: const Text('新建这一页'),
              ),
            if (_trail.isNotEmpty)
              TextButton(onPressed: _back, child: const Text('返回')),
          ],
        ),
      );
    }
    final v = _view;
    if (v == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_editing) {
      return WikiEditor(
        key: ValueKey('edit-${v.page.slug}-${v.page.rev}'),
        page: v.page,
        onCancel: () => v.page.rev == 0
            ? setState(() {
                _slug = null;
                _view = null;
                _editing = false;
              })
            : setState(() => _editing = false),
        onSave: (p) => _save(p, v.page.rev),
      );
    }
    return _pageView(v);
  }

  Widget _pageView(WikiPageView v) {
    final p = v.page;
    final fmt = DateFormat('yyyy-MM-dd HH:mm');
    return ListView(
      padding: const EdgeInsets.fromLTRB(36, 4, 36, 60),
      children: [
        Row(
          children: [
            if (_trail.isNotEmpty)
              IconButton(
                tooltip: '返回',
                icon: const Icon(Icons.arrow_back_rounded, size: 20),
                onPressed: _back,
              ),
            Expanded(
              child: SelectableText(
                p.display,
                style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 24,
                  fontWeight: FontWeight.w700,
                ),
              ),
            ),
            TextButton(onPressed: _history, child: const Text('历史')),
            TextButton(
              onPressed: () => setState(() => _editing = true),
              child: const Text('编辑'),
            ),
            TextButton(
              onPressed: () => _delete(p),
              style: TextButton.styleFrom(foregroundColor: PbColors.coral),
              child: const Text('删除'),
            ),
          ],
        ),
        const SizedBox(height: 4),
        Text(
          '${wikiKindLabel(p.kind)} · 第 ${p.rev} 版'
          '${p.updatedBy.isEmpty ? '' : ' · ${p.updatedBy}'}'
          '${p.updatedAt == null ? '' : ' · ${fmt.format(p.updatedAt!)}'}',
          style: const TextStyle(color: PbColors.text3, fontSize: 12),
        ),
        const SizedBox(height: 18),
        WikiBody(body: p.body, missing: v.missing, onOpen: _open),
        if (v.sources.isNotEmpty) ...[
          const SizedBox(height: 24),
          const _Section('出处'),
          for (final s in v.sources) WikiSourceLine(source: s, api: widget.api),
        ],
        if (v.backlinks.isNotEmpty) ...[
          const SizedBox(height: 20),
          const _Section('链接到这一页的'),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              for (final b in v.backlinks)
                ActionChip(label: Text(b), onPressed: () => _open(b)),
            ],
          ),
        ],
        if (v.missing.isNotEmpty) ...[
          const SizedBox(height: 20),
          const _Section('提到了、还没有的页'),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              for (final m in v.missing)
                ActionChip(
                  label: Text(m, style: const TextStyle(color: PbColors.text3)),
                  onPressed: () => _new(m),
                ),
            ],
          ),
        ],
      ],
    );
  }
}

/// A page's text with its [[links]] as links; a link to a page that does
/// not exist yet still opens (to offer writing it).
class WikiBody extends StatelessWidget {
  final String body;
  final List<String> missing;
  final void Function(String slug) onOpen;

  const WikiBody({
    super.key,
    required this.body,
    this.missing = const [],
    required this.onOpen,
  });

  @override
  Widget build(BuildContext context) {
    return SelectionArea(
      child: AgentMarkdown(
        wikiLinkify(body),
        onLinkTap: (url) {
          final slug = wikiSlugOfLink(url);
          if (slug == null) return false;
          onOpen(slug);
          return true;
        },
      ),
    );
  }
}

/// One source of a page; one citing a 文档区 document opens it.
class WikiSourceLine extends StatelessWidget {
  final WikiSource source;
  final ApiService api;
  const WikiSourceLine({super.key, required this.source, required this.api});

  @override
  Widget build(BuildContext context) {
    final s = source;
    final text = Text(
      s.documentId > 0
          ? s.missing
              ? '${s.text}（文档区里已经没有这份文档）'
              : '${s.text} · 文档「${s.documentName}」'
          : s.text,
      style: TextStyle(
        color: s.documentId > 0 && !s.missing ? PbColors.cyan : PbColors.text2,
        fontSize: 13,
        height: 1.5,
      ),
    );
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 3),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text('·  ', style: TextStyle(color: PbColors.text3)),
          Expanded(
            child: s.documentId > 0 && !s.missing
                ? InkWell(
                    onTap: () => showDialog<void>(
                      context: context,
                      builder: (_) =>
                          DocumentDetailDialog(api: api, id: s.documentId),
                    ),
                    child: text,
                  )
                : text,
          ),
        ],
      ),
    );
  }
}

/// Writing a page: its name (new pages only), kind, title, text, sources.
class WikiEditor extends StatefulWidget {
  final WikiPage page;
  final VoidCallback onCancel;
  final void Function(WikiPage) onSave;

  const WikiEditor({
    super.key,
    required this.page,
    required this.onCancel,
    required this.onSave,
  });

  @override
  State<WikiEditor> createState() => _WikiEditorState();
}

class _WikiEditorState extends State<WikiEditor> {
  late final _slug = TextEditingController(text: widget.page.slug);
  late final _title = TextEditingController(text: widget.page.title);
  late final _body = TextEditingController(text: widget.page.body);
  late final _sources = TextEditingController(
    text: widget.page.sources.join('\n'),
  );
  late String _kind =
      wikiKinds.contains(widget.page.kind) ? widget.page.kind : 'topic';

  @override
  void dispose() {
    _slug.dispose();
    _title.dispose();
    _body.dispose();
    _sources.dispose();
    super.dispose();
  }

  void _save() {
    widget.onSave(
      WikiPage(
        slug: _slug.text.trim(),
        title: _title.text.trim(),
        kind: _kind,
        body: _body.text,
        sources: [
          for (final l in _sources.text.split('\n'))
            if (l.trim().isNotEmpty) l.trim(),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final isNew = widget.page.rev == 0;
    return ListView(
      padding: const EdgeInsets.fromLTRB(36, 4, 36, 60),
      children: [
        Row(
          children: [
            Expanded(
              child: TextField(
                controller: _slug,
                enabled: isNew,
                decoration: const InputDecoration(
                  labelText: '页名',
                  hintText: '别的页用 [[页名]] 链接到这里',
                ),
              ),
            ),
            const SizedBox(width: 12),
            DropdownButton<String>(
              value: _kind,
              items: [
                for (final k in wikiKinds)
                  DropdownMenuItem(value: k, child: Text(wikiKindLabel(k))),
              ],
              onChanged: (k) => setState(() => _kind = k ?? _kind),
            ),
          ],
        ),
        const SizedBox(height: 12),
        TextField(
          controller: _title,
          decoration: const InputDecoration(labelText: '标题（可不填，默认用页名）'),
        ),
        const SizedBox(height: 12),
        TextField(
          controller: _body,
          minLines: 14,
          maxLines: null,
          style: const TextStyle(fontSize: 14, height: 1.6),
          decoration: const InputDecoration(
            labelText: '正文（Markdown，用 [[页名]] 链接别的页）',
            alignLabelWithHint: true,
          ),
        ),
        const SizedBox(height: 12),
        TextField(
          controller: _sources,
          minLines: 2,
          maxLines: null,
          decoration: const InputDecoration(
            labelText: '出处（一行一条；文档区的文档写 doc:编号 说明）',
            alignLabelWithHint: true,
          ),
        ),
        const SizedBox(height: 16),
        Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            TextButton(onPressed: widget.onCancel, child: const Text('取消')),
            const SizedBox(width: 8),
            FilledButton(onPressed: _save, child: const Text('保存')),
          ],
        ),
      ],
    );
  }
}

class _HistoryDialog extends StatefulWidget {
  final ApiService api;
  final String slug;
  const _HistoryDialog({required this.api, required this.slug});

  @override
  State<_HistoryDialog> createState() => _HistoryDialogState();
}

class _HistoryDialogState extends State<_HistoryDialog> {
  late final Future<List<WikiRevision>> _revs = widget.api.wikiHistory(
    widget.slug,
  );
  WikiRevision? _shown;

  @override
  Widget build(BuildContext context) {
    final fmt = DateFormat('yyyy-MM-dd HH:mm');
    return Dialog(
      backgroundColor: PbColors.surface,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 820, maxHeight: 680),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      '「${widget.slug}」的历史',
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 17,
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
                child: FutureBuilder<List<WikiRevision>>(
                  future: _revs,
                  builder: (_, snap) {
                    if (snap.hasError) {
                      return Center(child: Text('${snap.error}'));
                    }
                    if (!snap.hasData) {
                      return const Center(
                        child: CircularProgressIndicator(strokeWidth: 2.5),
                      );
                    }
                    final revs = snap.data!;
                    final shown = _shown ?? (revs.isEmpty ? null : revs.first);
                    return Row(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        SizedBox(
                          width: 230,
                          child: ListView(
                            children: [
                              for (final r in revs)
                                ListTile(
                                  dense: true,
                                  selected: r == shown,
                                  title: Text(
                                    '第 ${r.rev} 版${r.deleted ? '（删除）' : ''}',
                                  ),
                                  subtitle: Text(
                                    '${r.author}${r.createdAt == null ? '' : ' · ${fmt.format(r.createdAt!)}'}',
                                  ),
                                  onTap: () => setState(() => _shown = r),
                                ),
                            ],
                          ),
                        ),
                        const VerticalDivider(width: 24),
                        Expanded(
                          child: shown == null
                              ? const SizedBox()
                              : SingleChildScrollView(
                                  child: SelectableText(
                                    shown.body,
                                    style: const TextStyle(
                                      color: PbColors.text,
                                      fontSize: 13.5,
                                      height: 1.6,
                                    ),
                                  ),
                                ),
                        ),
                      ],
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

class _Section extends StatelessWidget {
  final String text;
  const _Section(this.text);

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(bottom: 8),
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
