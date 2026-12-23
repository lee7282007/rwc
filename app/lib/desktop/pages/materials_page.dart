import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:path/path.dart' as p;
import 'package:window_manager/window_manager.dart';

import '../../documents/document_models.dart' show DocsException;
import '../../materials/material_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../material_actions.dart';
import '../reveal.dart';
import '../widgets/material_folder_tree.dart';
import '../widgets/material_thumb.dart';
import '../widgets/material_viewer.dart';

const double _kSide = 36;

/// 素材: pictures, videos and sounds kept for making things, by the folders
/// they are in on the disk, apart from the photo library.
class MaterialsDesktopPage extends StatefulWidget {
  final ApiService api;

  const MaterialsDesktopPage({super.key, required this.api});

  @override
  State<MaterialsDesktopPage> createState() => _MaterialsDesktopPageState();
}

class _MaterialsDesktopPageState extends State<MaterialsDesktopPage> {
  static const _pageSize = 200;

  MaterialFolderNode _tree = materialTree(const []);
  List<String> _folders = const [];

  /// The 素材区 on this computer's disk.
  String _root = '';

  List<MaterialItem> _items = const [];
  bool _more = false;
  bool _loadingMore = false;
  bool _loading = true;
  String? _error;

  /// The folder shown; '' is every folder.
  String _folder = '';
  bool _recursive = true;
  String _kind = '';
  bool _trash = false;

  final _search = TextEditingController();
  final _scroll = ScrollController();
  Timer? _searchDelay;
  int _loadSeq = 0;

  bool _scanning = false;

  /// What is being put in, while it is.
  String? _uploading;

  String get _query => _search.text.trim();

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_nearEnd);
    _load();
  }

  @override
  void dispose() {
    _searchDelay?.cancel();
    _search.dispose();
    _scroll.dispose();
    super.dispose();
  }

  void _toast(String msg) => materialToast(context, msg);

  Future<List<MaterialItem>> _fetch(int offset) async {
    final got = await widget.api.listMaterials(
      folder: _trash ? '' : _folder,
      recursive: _recursive,
      kind: _kind,
      query: _query,
      trash: _trash,
      limit: _pageSize,
      offset: offset,
    );
    _root = got.root;
    return got.items;
  }

  /// Reads the folders and the first page again.
  Future<void> _load() async {
    final seq = ++_loadSeq;
    setState(() {
      _loading = true;
      _error = null;
    });
    String? error;
    try {
      final (folders, items) =
          await (widget.api.materialFolders(), _fetch(0)).wait;
      if (seq != _loadSeq || !mounted) return;
      _setFolders(folders.folders);
      _items = items;
      _more = items.length == _pageSize;
      if (_scroll.hasClients) _scroll.jumpTo(0);
    } on ParallelWaitError catch (e) {
      final (a, b) = e.errors as (AsyncError?, AsyncError?);
      final cause = (a ?? b)?.error;
      error = cause is DocsException ? cause.message : '读取素材失败';
    }
    if (seq != _loadSeq || !mounted) return;
    setState(() {
      _error = error;
      _loading = false;
    });
  }

  void _setFolders(List<MaterialFolder> folders) {
    _tree = materialTree(folders);
    _folders = [
      for (final f in folders)
        if (f.folder.isNotEmpty) f.folder
    ];
  }

  Future<void> _loadFolders() async {
    try {
      final got = await widget.api.materialFolders();
      if (mounted) setState(() => _setFolders(got.folders));
    } on DocsException {
      // The counts are a little old until the next look.
    }
  }

  void _nearEnd() {
    if (_scroll.position.extentAfter < 1200) _loadMore();
  }

  Future<void> _loadMore() async {
    if (!_more || _loadingMore || _loading) return;
    _loadingMore = true;
    final seq = _loadSeq;
    try {
      final next = await _fetch(_items.length);
      if (seq != _loadSeq || !mounted) return;
      final have = {for (final m in _items) m.id};
      setState(() {
        // A file added meanwhile moves the rest along by one.
        _items = [
          ..._items,
          for (final m in next)
            if (!have.contains(m.id)) m
        ];
        _more = next.length == _pageSize;
      });
    } on DocsException catch (e) {
      if (mounted && seq == _loadSeq) _toast(e.message);
    } finally {
      _loadingMore = false;
    }
  }

  void _pick(String folder, {bool trash = false}) {
    _folder = folder;
    _trash = trash;
    _load();
  }

  void _searchChanged(String _) {
    _searchDelay?.cancel();
    _searchDelay = Timer(const Duration(milliseconds: 300), _load);
  }

  /// Has the node look at the disk, and reads again once it has.
  Future<void> _rescan() async {
    if (_scanning) return;
    setState(() => _scanning = true);
    try {
      await widget.api.rescanMaterials();
      do {
        await Future<void>.delayed(const Duration(milliseconds: 600));
        if (!mounted) return;
      } while ((await widget.api.materialFolders()).scanning);
    } on DocsException catch (e) {
      if (mounted) _toast(e.message);
    }
    if (!mounted) return;
    setState(() => _scanning = false);
    await _load();
  }

  Future<void> _upload() async {
    final picked = await FilePicker.platform.pickFiles(
      allowMultiple: true,
      type: FileType.custom,
      allowedExtensions: materialExtensions,
      dialogTitle: '选要存进素材区的图片、视频或音频',
    );
    final paths = [
      for (final f in picked?.files ?? const <PlatformFile>[])
        if (f.path != null) f.path!
    ];
    if (paths.isEmpty) return;
    final folder = _folder;
    final failed = <String>[];
    for (final (i, path) in paths.indexed) {
      final name = p.basename(path);
      var shown = -1;
      void show(int percent) {
        if (percent == shown || !mounted) return;
        shown = percent;
        setState(() =>
            _uploading = '正在存入 ${i + 1}/${paths.length}：$name  $percent%');
      }

      show(0);
      try {
        await widget.api.uploadMaterial(path,
            folder: folder,
            name: name,
            onProgress: (sent, total) =>
                show(total > 0 ? sent * 100 ~/ total : 0));
      } on DocsException catch (e) {
        failed.add('$name：${e.message}');
      }
    }
    if (!mounted) return;
    setState(() => _uploading = null);
    final done = paths.length - failed.length;
    _toast(failed.isEmpty
        ? '已存入 $done 个文件'
        : '存入 $done 个，${failed.length} 个没存进去：${failed.first}');
    await _load();
  }

  Future<void> _newFolder([String? inside]) async {
    final to = await askMaterialPlace(context,
        title: '新建文件夹',
        folder: inside ?? _folder,
        name: '',
        nameLabel: '文件夹名',
        folders: _folders);
    if (to == null) return;
    try {
      await widget.api.makeMaterialFolder(_join(to.folder, to.name));
      await _loadFolders();
    } on DocsException catch (e) {
      if (mounted) _toast(e.message);
    }
  }

  static String _join(String folder, String name) =>
      folder.isEmpty ? name : '$folder/$name';

  Future<void> _moveFolder(String from) async {
    final cut = from.lastIndexOf('/');
    final to = await askMaterialPlace(context,
        title: '文件夹改名或移动',
        folder: cut < 0 ? '' : from.substring(0, cut),
        name: from.substring(cut + 1),
        nameLabel: '文件夹名',
        folders: [
          for (final f in _folders)
            if (!materialWithin(f, from)) f
        ]);
    if (to == null) return;
    final target = _join(to.folder, to.name);
    if (target == from) return;
    try {
      await widget.api.moveMaterialFolder(from, target);
      if (!mounted) return;
      if (_folder.isNotEmpty && materialWithin(_folder, from)) {
        _folder = target + _folder.substring(from.length);
      }
      await _load();
    } on DocsException catch (e) {
      if (mounted) _toast(e.message);
    }
  }

  Future<void> _openOnDisk(String folder) async {
    final dir =
        folder.isEmpty ? _root : p.joinAll([_root, ...folder.split('/')]);
    if (_root.isEmpty || !Directory(dir).existsSync()) {
      _toast('文件夹还不存在，先新建一个文件夹或上传一个文件');
      return;
    }
    await openFolder(dir);
  }

  /// Puts [now] in place of what is listed under its id.
  void _replace(MaterialItem now) {
    if (!mounted) return;
    setState(() => _items = [
          for (final m in _items)
            if (m.id != now.id)
              m
            else if (materialWithin(now.folder, _folder) &&
                (_recursive || _folder.isEmpty || now.folder == _folder))
              now
        ]);
  }

  void _changed(MaterialItem now) {
    _replace(now);
    _loadFolders();
  }

  void _gone(MaterialItem item) {
    if (!mounted) return;
    setState(() => _items = [
          for (final m in _items)
            if (m.id != item.id) m
        ]);
    _loadFolders();
  }

  Future<void> _open(int index) => Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => MaterialViewer(
            api: widget.api,
            items: _items,
            initialIndex: index,
            folders: _folders,
            onChanged: _changed,
            onDeleted: _gone,
          ),
        ),
      );

  Future<void> _restore(MaterialItem m) async {
    try {
      final back = await widget.api.undeleteMaterial(m.id);
      if (!mounted) return;
      _toast('已放回「${back.place}」');
      _gone(m);
    } on DocsException catch (e) {
      if (mounted) _toast(e.message);
    }
  }

  Future<void> _menu(int index, Offset at) async {
    final m = _items[index];
    final what = await showMaterialMenu(context, at, {
      'open': '打开',
      'reveal': revealLabel(),
      'default': '用默认程序打开',
      'move': '改名或移动…',
      'delete': '删除…',
    });
    if (!mounted) return;
    switch (what) {
      case 'open':
        await _open(index);
      case 'reveal':
        await openMaterialFile(context, widget.api, m, reveal: true);
      case 'default':
        await openMaterialFile(context, widget.api, m);
      case 'move':
        final now = await moveMaterialAsking(context, widget.api, m, _folders);
        if (now != null) _changed(now);
      case 'delete':
        if (await deleteMaterialAsking(context, widget.api, m)) _gone(m);
    }
  }

  Future<void> _folderMenu(String folder, Offset at) async {
    final what = await showMaterialMenu(context, at, {
      'new': '在里面新建文件夹…',
      if (folder.isNotEmpty) 'move': '改名或移动…',
      'disk': '打开文件夹',
    });
    if (!mounted) return;
    switch (what) {
      case 'new':
        await _newFolder(folder);
      case 'move':
        await _moveFolder(folder);
      case 'disk':
        await _openOnDisk(folder);
    }
  }

  @override
  Widget build(BuildContext context) => DecoratedBox(
        decoration: const BoxDecoration(color: PbColors.bg),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _header(),
            Expanded(
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  SizedBox(
                    width: 250,
                    child: MaterialFolderTree(
                      root: _tree,
                      selected: _trash ? null : _folder,
                      trash: _trash,
                      onPick: _pick,
                      onPickTrash: () => _pick('', trash: true),
                      onMenu: _folderMenu,
                    ),
                  ),
                  const SizedBox(width: 18),
                  Expanded(child: _body()),
                  const SizedBox(width: _kSide),
                ],
              ),
            ),
          ],
        ),
      );

  Widget _header() => Padding(
        padding: const EdgeInsets.fromLTRB(_kSide, 28, _kSide, 18),
        child: SizedBox(
          height: 60,
          child: LayoutBuilder(builder: (context, box) {
            final narrow = box.maxWidth < 860;
            return Row(
              children: [
                const Text(
                  '素材',
                  style: TextStyle(
                    color: PbColors.text,
                    fontSize: 30,
                    height: 38 / 30,
                    letterSpacing: 0.5,
                    fontWeight: FontWeight.w700,
                  ),
                ),
                const SizedBox(width: 24),
                SizedBox(
                  width: narrow ? 180 : 300,
                  child: TextField(
                    controller: _search,
                    onChanged: _searchChanged,
                    decoration: InputDecoration(
                      isDense: true,
                      hintText: '搜文件名和文件夹',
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
                if (narrow) ...[
                  IconButton(
                    tooltip: '打开文件夹',
                    onPressed: () => _openOnDisk(_folder),
                    icon: const Icon(Icons.folder_open_rounded, size: 18),
                  ),
                  IconButton(
                    tooltip: '新建文件夹',
                    onPressed: _newFolder,
                    icon:
                        const Icon(Icons.create_new_folder_outlined, size: 18),
                  ),
                ] else ...[
                  TextButton.icon(
                    onPressed: () => _openOnDisk(_folder),
                    icon: const Icon(Icons.folder_open_rounded, size: 16),
                    label: const Text('打开文件夹'),
                  ),
                  const SizedBox(width: 6),
                  OutlinedButton.icon(
                    onPressed: _newFolder,
                    icon:
                        const Icon(Icons.create_new_folder_outlined, size: 16),
                    label: const Text('新建文件夹'),
                  ),
                ],
                const SizedBox(width: 10),
                Tooltip(
                  message: _folder.isEmpty ? '存到最外层' : '存到「$_folder」',
                  child: FilledButton.icon(
                    onPressed: _trash || _uploading != null ? null : _upload,
                    icon: const Icon(Icons.upload_file_rounded, size: 16),
                    label: const Text('上传'),
                  ),
                ),
                const SizedBox(width: 10),
                IconButton(
                  tooltip: _scanning ? '正在看磁盘上的文件夹' : '刷新',
                  onPressed: _scanning ? null : _rescan,
                  icon: _scanning
                      ? const SizedBox(
                          width: 18,
                          height: 18,
                          child: CircularProgressIndicator(strokeWidth: 2))
                      : const Icon(Icons.refresh_rounded, size: 20),
                  style: IconButton.styleFrom(
                    foregroundColor: PbColors.text,
                    backgroundColor: PbColors.surface,
                    fixedSize: const Size(44, 44),
                    side: const BorderSide(color: PbColors.hairline),
                  ),
                ),
              ],
            );
          }),
        ),
      );

  MaterialFolderNode? _nodeAt(String path) {
    MaterialFolderNode? find(MaterialFolderNode n) {
      if (n.path == path) return n;
      for (final c in n.children) {
        if (materialWithin(path, c.path)) return find(c);
      }
      return null;
    }

    return find(_tree);
  }

  String get _title {
    final place = _trash
        ? '回收站（30 天后清掉）'
        : _folder.isEmpty
            ? '全部素材'
            : _folder;
    final node = _nodeAt(_folder);
    final plain = !_trash && _kind.isEmpty && _query.isEmpty && node != null;
    final count = plain
        ? '${_recursive || _folder.isEmpty ? node.total : node.own}'
        : '${_items.length}${_more ? '+' : ''}';
    return '$place · $count 个';
  }

  Widget _filters() {
    Widget kind(String kind, String label) => _Pill(
          label: label,
          on: _kind == kind,
          onTap: () {
            _kind = kind;
            _load();
          },
        );
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        kind('', '全部类型'),
        kind(materialImage, '图片'),
        kind(materialVideo, '视频'),
        kind(materialAudio, '音频'),
        if (!_trash && _folder.isNotEmpty)
          _Pill(
            label: '含子文件夹',
            on: _recursive,
            onTap: () {
              _recursive = !_recursive;
              _load();
            },
          ),
      ],
    );
  }

  Widget _body() {
    final node = _trash ? null : _nodeAt(_folder);
    final skipped = node == null
        ? 0
        : _recursive || _folder.isEmpty
            ? node.totalSkipped
            : node.ownSkipped;
    const small = TextStyle(color: PbColors.text3, fontSize: 12);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _filters(),
        const SizedBox(height: 10),
        Text(_title,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(color: PbColors.text2, fontSize: 13)),
        if (_uploading case final uploading?)
          Padding(
            padding: const EdgeInsets.only(top: 4),
            child: Text(uploading,
                maxLines: 1, overflow: TextOverflow.ellipsis, style: small),
          ),
        if (skipped > 0)
          Padding(
            padding: const EdgeInsets.only(top: 4),
            child: Text('这个文件夹里有 $skipped 个文件不是素材，没有显示', style: small),
          ),
        const SizedBox(height: 10),
        Expanded(child: _grid()),
      ],
    );
  }

  Widget _grid() {
    if (_loading && _items.isEmpty) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    const said = TextStyle(color: PbColors.text2, fontSize: 13);
    if (_error case final error?) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(error, textAlign: TextAlign.center, style: said),
            const SizedBox(height: 8),
            TextButton(onPressed: _load, child: const Text('重试')),
          ],
        ),
      );
    }
    if (_items.isEmpty) {
      return Center(
        child: Text(
          _trash
              ? '回收站是空的'
              : _query.isNotEmpty || _kind.isNotEmpty
                  ? '没有找到'
                  : '这里还没有素材。点「上传」，或者点「打开文件夹」把文件夹直接拖进去，再点「刷新」。',
          textAlign: TextAlign.center,
          style: said,
        ),
      );
    }
    return GridView.builder(
      controller: _scroll,
      padding: const EdgeInsets.only(bottom: 48),
      gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
        maxCrossAxisExtent: 210,
        mainAxisExtent: 172,
        crossAxisSpacing: 12,
        mainAxisSpacing: 12,
      ),
      itemCount: _items.length,
      itemBuilder: (_, i) => _MaterialTile(
        key: ValueKey('material-tile-${_items[i].id}'),
        api: widget.api,
        item: _items[i],
        onChanged: _replace,
        onTap: _trash ? null : () => _open(i),
        onMenu: _trash ? null : (at) => _menu(i, at),
        onRestore: _trash ? () => _restore(_items[i]) : null,
      ),
    );
  }
}

/// A menu at [at] (a place on the screen); the key of what was picked.
Future<String?> showMaterialMenu(
    BuildContext context, Offset at, Map<String, String> entries) {
  final screen = Overlay.of(context).context.findRenderObject()! as RenderBox;
  return showMenu<String>(
    context: context,
    position: RelativeRect.fromSize(at & Size.zero, screen.size),
    items: [
      for (final e in entries.entries)
        PopupMenuItem(value: e.key, height: 38, child: Text(e.value)),
    ],
  );
}

class _Pill extends StatelessWidget {
  final String label;
  final bool on;
  final VoidCallback onTap;

  const _Pill({required this.label, required this.on, required this.onTap});

  @override
  Widget build(BuildContext context) => Material(
        color: on ? PbColors.amberTint : PbColors.surface,
        shape: StadiumBorder(
          side: BorderSide(
              color: on ? PbColors.amberTintBorder : PbColors.hairline),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
            child: Text(
              label,
              style: TextStyle(
                color: on ? PbColors.amber : PbColors.text2,
                fontSize: 13,
              ),
            ),
          ),
        ),
      );
}

class _MaterialTile extends StatelessWidget {
  final ApiService api;
  final MaterialItem item;
  final ValueChanged<MaterialItem> onChanged;
  final VoidCallback? onTap;
  final ValueChanged<Offset>? onMenu;
  final VoidCallback? onRestore;

  const _MaterialTile({
    super.key,
    required this.api,
    required this.item,
    required this.onChanged,
    this.onTap,
    this.onMenu,
    this.onRestore,
  });

  @override
  Widget build(BuildContext context) {
    final length =
        item.durationMs > 0 ? formatMediaLength(item.durationMs) : '';
    return Tooltip(
      message: '${item.place}/${item.name}',
      waitDuration: const Duration(milliseconds: 700),
      child: GestureDetector(
        onTap: onTap,
        onSecondaryTapUp:
            onMenu == null ? null : (d) => onMenu!(d.globalPosition),
        child: MouseRegion(
          cursor: onTap == null ? MouseCursor.defer : SystemMouseCursors.click,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Expanded(
                child: ClipRRect(
                  borderRadius: BorderRadius.circular(PbRadii.thumb),
                  child: Stack(
                    fit: StackFit.expand,
                    children: [
                      MaterialThumb(api: api, item: item, onChanged: onChanged),
                      if (!item.isImage)
                        Positioned(
                          left: 6,
                          bottom: 6,
                          child: _Badge(
                            icon: item.isAudio
                                ? Icons.music_note_rounded
                                : Icons.play_arrow_rounded,
                            label: length,
                          ),
                        ),
                    ],
                  ),
                ),
              ),
              const SizedBox(height: 6),
              if (onRestore != null)
                Row(
                  children: [
                    Expanded(child: _name()),
                    TextButton(
                      onPressed: item.restorable ? onRestore : null,
                      style: TextButton.styleFrom(
                        padding: const EdgeInsets.symmetric(horizontal: 8),
                        minimumSize: const Size(0, 26),
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      ),
                      child: Text(item.restorable ? '恢复' : '已不在磁盘'),
                    ),
                  ],
                )
              else
                _name(),
            ],
          ),
        ),
      ),
    );
  }

  Widget _name() => Text(
        item.name,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style:
            const TextStyle(color: PbColors.text2, fontSize: 12, height: 1.5),
      );
}

/// A dark pill over a cover: what it is and how long.
class _Badge extends StatelessWidget {
  final IconData icon;
  final String label;

  const _Badge({required this.icon, required this.label});

  @override
  Widget build(BuildContext context) => Container(
        height: 20,
        padding: EdgeInsets.symmetric(horizontal: label.isEmpty ? 4 : 7),
        decoration: BoxDecoration(
          color: PbColors.overlay,
          borderRadius: BorderRadius.circular(10),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 13, color: PbColors.text),
            if (label.isNotEmpty) ...[
              const SizedBox(width: 4),
              Text(
                label,
                style: const TextStyle(
                  color: PbColors.text,
                  fontFamily: PbFonts.mono,
                  fontFamilyFallback: PbFonts.monoFallback,
                  fontSize: 11,
                  height: 1.2,
                ),
              ),
            ],
          ],
        ),
      );
}
