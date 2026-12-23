import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';
import '../../models/photo.dart';
import '../../models/shared_album.dart';
import '../../services/api_service.dart';
import '../../screens/photo_picker_screen.dart';
import '../../theme/pb_theme.dart';
import '../../widgets/album_sharing.dart';
import '../widgets/server_photo_viewer.dart';

/// The page's side padding, the album cards' minimum width and gap, and the
/// album photo grid's tile size and gap (as on 图片).
const double _kSidePadding = 36;
const double _kCardMin = 220;
const double _kCardGap = 16;
const double _kTileMin = 132;
const double _kTileGap = 6;

const _pageTitle = TextStyle(
  color: PbColors.text,
  fontSize: 30,
  height: 38 / 30,
  letterSpacing: 0.5,
  fontWeight: FontWeight.w700,
);
const _pageSubtitle =
    TextStyle(color: PbColors.text2, fontSize: 13, height: 18 / 13);
const _sectionTitle = TextStyle(
  color: PbColors.text,
  fontSize: 18,
  height: 26 / 18,
  fontWeight: FontWeight.w700,
);
const _mono = TextStyle(
    color: PbColors.text2,
    fontFamily: PbFonts.mono,
    fontFamilyFallback: PbFonts.monoFallback,
    fontSize: 12);

class AlbumsDesktopPage extends StatefulWidget {
  final ApiService api;
  const AlbumsDesktopPage({super.key, required this.api});

  @override
  State<AlbumsDesktopPage> createState() => _AlbumsDesktopPageState();
}

class _AlbumsDesktopPageState extends State<AlbumsDesktopPage> {
  List<SharedAlbum> _albums = [];
  bool _loading = true;
  String? _error;

  // Detail view state
  SharedAlbum? _selectedAlbum;
  List<Photo> _albumPhotos = [];
  bool _loadingPhotos = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      _albums = await widget.api.getAlbums();
    } catch (e) {
      _error = '相册加载失败';
    }
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _selectAlbum(SharedAlbum album) async {
    setState(() {
      _selectedAlbum = album;
      _loadingPhotos = true;
    });
    try {
      final data = await widget.api.getAlbumDetail(album.id, limit: 200);
      final photoList = data['photos'] as List<dynamic>? ?? [];
      _albumPhotos = photoList
          .map((j) => Photo.fromJson(j as Map<String, dynamic>))
          .toList();
    } catch (_) {
      _albumPhotos = [];
    }
    if (mounted) setState(() => _loadingPhotos = false);
  }

  /// Back from an album to all of them.
  void _closeAlbum() {
    setState(() {
      _selectedAlbum = null;
      _albumPhotos = [];
    });
  }

  Future<void> _createAlbum() async {
    final name = await askAlbumName(context);
    if (name == null) return;

    try {
      await widget.api.createAlbum(name);
      _load();
    } catch (_) {
      _toast('创建失败');
    }
  }

  void _toast(String text) {
    if (mounted) {
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));
    }
  }

  /// Reads the albums again and stays in the open one, with what it became.
  Future<void> _refreshOpen() async {
    final id = _selectedAlbum?.id;
    await _load();
    if (!mounted || id == null || _selectedAlbum?.id != id) return;
    final now = _albums.where((a) => a.id == id).firstOrNull;
    now == null ? _closeAlbum() : await _selectAlbum(now);
  }

  Future<void> _share(SharedAlbum album) async {
    final left = await showAlbumSharing(context, api: widget.api, album: album);
    if (left) _closeAlbum();
    await _refreshOpen();
  }

  Future<void> _rename(SharedAlbum album) async {
    final name = await askAlbumName(context,
        title: '改名', action: '改名', initial: album.name);
    if (name == null || name == album.name) return;
    try {
      await widget.api.updateAlbum(album.id, name);
      await _refreshOpen();
    } catch (_) {
      _toast('改名失败');
    }
  }

  Future<void> _addPhotos(SharedAlbum album) async {
    final ids = await Navigator.of(context).push<List<String>>(
        MaterialPageRoute(builder: (_) => PhotoPickerScreen(api: widget.api)));
    if (ids == null || ids.isEmpty) return;
    try {
      await widget.api.addPhotosToAlbum(album.id, ids);
      await _refreshOpen();
    } catch (_) {
      _toast('添加失败');
    }
  }

  Future<void> _removePhoto(SharedAlbum album, Photo photo) async {
    try {
      await widget.api.removePhotoFromAlbum(album.id, photo.id);
      await _refreshOpen();
      _toast('已移出相册，原图还在');
    } catch (_) {
      _toast('移出失败');
    }
  }

  Future<void> _deleteAlbum(SharedAlbum album) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('删除相册'),
        content: Text('删除「${album.name}」？相册里的照片不会被删除。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: PbColors.coral,
              foregroundColor: const Color(0xFF2B0B04),
            ),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true) return;

    try {
      await widget.api.deleteAlbum(album.id);
      if (_selectedAlbum?.id == album.id) {
        _selectedAlbum = null;
        _albumPhotos = [];
      }
      _load();
    } catch (_) {}
  }

  void _openPhoto(int idx) {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => ServerPhotoViewer(
        photos: _albumPhotos,
        initialIndex: idx,
        api: widget.api,
      ),
    ));
  }

  @override
  Widget build(BuildContext context) {
    final album = _selectedAlbum;
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          album == null ? _overviewHeader() : _albumHeader(album),
          Expanded(
            child: album == null ? _buildAlbumGrid() : _buildPhotoGrid(),
          ),
        ],
      ),
    );
  }

  Widget _overviewHeader() {
    return _Header(
      title: '相册',
      subtitle: '你建的，和别人共享给你的',
      actions: [
        _CircleIconButton(
          icon: Icons.refresh_rounded,
          tooltip: '刷新',
          onPressed: _load,
        ),
        const SizedBox(width: 10),
        Tooltip(
          message: '新建相册',
          child: FilledButton.icon(
            onPressed: _createAlbum,
            icon: const Icon(Icons.add_rounded, size: 18),
            label: const Text('新建相册'),
            style: FilledButton.styleFrom(
              backgroundColor: PbColors.amber,
              foregroundColor: PbColors.onAmber,
              minimumSize: const Size(64, 44),
              padding: const EdgeInsets.symmetric(horizontal: 20),
              shape: const StadiumBorder(),
              textStyle: const TextStyle(
                  fontFamily: PbFonts.text,
                  fontFamilyFallback: PbFonts.fallback,
                  fontSize: 14,
                  fontWeight: FontWeight.w700),
            ),
          ),
        ),
      ],
    );
  }

  Widget _albumHeader(SharedAlbum album) {
    return _Header(
      leading: _CircleIconButton(
        icon: Icons.arrow_back_rounded,
        tooltip: '返回',
        onPressed: _closeAlbum,
      ),
      title: album.name,
      subtitle: _loadingPhotos
          ? ''
          : [
              '${album.photoCount} 项',
              if (album.sharingLabel.isNotEmpty) album.sharingLabel,
            ].join(' · '),
      monoSubtitle: true,
      actions: [
        if (album.canAdd) ...[
          _CircleIconButton(
            icon: Icons.add_photo_alternate_outlined,
            tooltip: '添加照片',
            onPressed: () => _addPhotos(album),
          ),
          const SizedBox(width: 10),
        ],
        _CircleIconButton(
          icon: Icons.group_add_outlined,
          tooltip: album.canManage ? '共享给…' : '谁能看',
          onPressed: () => _share(album),
        ),
        if (album.canManage) ...[
          const SizedBox(width: 10),
          _CircleIconButton(
            icon: Icons.edit_outlined,
            tooltip: '改名',
            onPressed: () => _rename(album),
          ),
          const SizedBox(width: 10),
          _CircleIconButton(
            icon: Icons.delete_outline_rounded,
            tooltip: '删除相册',
            color: PbColors.coral,
            onPressed: () => _deleteAlbum(album),
          ),
        ],
      ],
    );
  }

  Widget _buildAlbumGrid() {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_error != null) {
      return _EmptyState(
        icon: Icons.error_outline_rounded,
        title: _error!,
        action: FilledButton(onPressed: _load, child: const Text('重试')),
      );
    }

    return ListView(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 4, _kSidePadding, 48),
      children: [
        Row(
          crossAxisAlignment: CrossAxisAlignment.baseline,
          textBaseline: TextBaseline.alphabetic,
          children: [
            const Text('全部相册', style: _sectionTitle),
            const Spacer(),
            Text('${_albums.length} 个',
                style: const TextStyle(color: PbColors.text3, fontSize: 13)),
          ],
        ),
        const SizedBox(height: 14),
        if (_albums.isEmpty)
          const _EmptyState(
            icon: Icons.photo_album_outlined,
            title: '还没有相册',
          )
        else
          LayoutBuilder(builder: (context, constraints) {
            final width = constraints.maxWidth;
            final columns = ((width + _kCardGap) / (_kCardMin + _kCardGap))
                .floor()
                .clamp(1, 99);
            final cardWidth = (width - (columns - 1) * _kCardGap) / columns;
            return Wrap(
              spacing: _kCardGap,
              runSpacing: 22,
              children: [
                for (final album in _albums)
                  SizedBox(
                    width: cardWidth,
                    child: _AlbumCard(
                      album: album,
                      api: widget.api,
                      onTap: () => _selectAlbum(album),
                      onDelete:
                          album.canManage ? () => _deleteAlbum(album) : null,
                    ),
                  ),
              ],
            );
          }),
      ],
    );
  }

  Widget _buildPhotoGrid() {
    if (_loadingPhotos) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }

    if (_albumPhotos.isEmpty) {
      return const _EmptyState(
        icon: Icons.add_photo_alternate_outlined,
        title: '这个相册里还没有照片',
      );
    }

    return LayoutBuilder(builder: (context, constraints) {
      // As on 图片: as many columns as fit tiles of at least _kTileMin.
      final width = constraints.maxWidth - 2 * _kSidePadding;
      final columns =
          ((width + _kTileGap) / (_kTileMin + _kTileGap)).floor().clamp(1, 99);
      return GridView.builder(
        padding: const EdgeInsets.fromLTRB(_kSidePadding, 4, _kSidePadding, 48),
        gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
          crossAxisCount: columns,
          mainAxisSpacing: _kTileGap,
          crossAxisSpacing: _kTileGap,
        ),
        itemCount: _albumPhotos.length,
        itemBuilder: (ctx, i) {
          final photo = _albumPhotos[i];
          return _DesktopPhotoTile(
            photo: photo,
            api: widget.api,
            onTap: () => _openPhoto(i),
            onRemove: !photo.isOthers || _selectedAlbum!.canManage
                ? () => _removePhoto(_selectedAlbum!, photo)
                : null,
          );
        },
      );
    });
  }
}

/// The page header: an optional back button, the title (30 bold) over a
/// line of text2, a drag area, and [actions] on the right.
class _Header extends StatelessWidget {
  final Widget? leading;
  final String title;
  final String subtitle;
  final bool monoSubtitle;
  final List<Widget> actions;

  const _Header({
    this.leading,
    required this.title,
    required this.subtitle,
    this.monoSubtitle = false,
    this.actions = const [],
  });

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 22),
      child: SizedBox(
        height: 60,
        child: Row(
          children: [
            if (leading != null) ...[leading!, const SizedBox(width: 14)],
            // Not flexible: the drag area takes the rest, so the actions
            // sit at the right.
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 560),
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(title,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: _pageTitle),
                  const SizedBox(height: 4),
                  Text(subtitle,
                      maxLines: 1, style: monoSubtitle ? _mono : _pageSubtitle),
                ],
              ),
            ),
            const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
            ...actions,
          ],
        ),
      ),
    );
  }
}

/// A 44×44 circle on the surface, as in the 图片 toolbar.
class _CircleIconButton extends StatelessWidget {
  final IconData icon;
  final String tooltip;
  final VoidCallback onPressed;
  final Color color;

  const _CircleIconButton({
    required this.icon,
    required this.tooltip,
    required this.onPressed,
    this.color = PbColors.text,
  });

  @override
  Widget build(BuildContext context) {
    return IconButton(
      tooltip: tooltip,
      onPressed: onPressed,
      icon: Icon(icon, size: 20),
      style: IconButton.styleFrom(
        foregroundColor: color,
        backgroundColor: PbColors.surface,
        fixedSize: const Size(44, 44),
        side: const BorderSide(color: PbColors.hairline),
      ),
    );
  }
}

/// One album: its cover (4:3, radius 18), the name in bold and the count in
/// mono. Hovering shows the delete button over the cover.
class _AlbumCard extends StatefulWidget {
  final SharedAlbum album;
  final ApiService api;
  final VoidCallback onTap;
  final VoidCallback? onDelete;

  const _AlbumCard({
    required this.album,
    required this.api,
    required this.onTap,
    required this.onDelete,
  });

  @override
  State<_AlbumCard> createState() => _AlbumCardState();
}

class _AlbumCardState extends State<_AlbumCard> {
  bool _hovering = false;

  @override
  Widget build(BuildContext context) {
    final album = widget.album;
    const radius = BorderRadius.all(Radius.circular(18));
    final empty = Container(
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: radius,
        border: Border.all(color: PbColors.border, width: 1.5),
      ),
      child: const Icon(Icons.photo_album_outlined,
          color: PbColors.text3, size: 34),
    );
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      onEnter: (_) => setState(() => _hovering = true),
      onExit: (_) => setState(() => _hovering = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            AspectRatio(
              aspectRatio: 4 / 3,
              child: Stack(
                fit: StackFit.expand,
                children: [
                  album.coverPhotoId.isNotEmpty
                      ? ClipRRect(
                          borderRadius: radius,
                          child: Image.network(
                            widget.api.thumbUrl(album.coverPhotoId, 'medium'),
                            headers: widget.api.mediaHeaders,
                            fit: BoxFit.cover,
                            errorBuilder: (_, __, ___) => empty,
                          ),
                        )
                      : empty,
                  if (_hovering && widget.onDelete != null)
                    Positioned(
                      top: 8,
                      right: 8,
                      child: IconButton(
                        icon: const Icon(Icons.delete_outline_rounded),
                        onPressed: widget.onDelete,
                        iconSize: 18,
                        style: IconButton.styleFrom(
                          foregroundColor: PbColors.coral,
                          backgroundColor: PbColors.overlay,
                          fixedSize: const Size(36, 36),
                          minimumSize: const Size(36, 36),
                          padding: EdgeInsets.zero,
                        ),
                      ),
                    ),
                ],
              ),
            ),
            const SizedBox(height: 10),
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 4),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(album.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 15,
                        height: 21 / 15,
                        fontWeight: FontWeight.w700,
                      )),
                  const SizedBox(height: 2),
                  Text(
                    [
                      album.photoCount == 0 ? '还是空的' : '${album.photoCount} 项',
                      if (album.sharingLabel.isNotEmpty) album.sharingLabel,
                    ].join(' · '),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: _mono,
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _DesktopPhotoTile extends StatefulWidget {
  final Photo photo;
  final ApiService api;
  final VoidCallback onTap;
  final VoidCallback? onRemove;

  const _DesktopPhotoTile(
      {required this.photo,
      required this.api,
      required this.onTap,
      this.onRemove});

  @override
  State<_DesktopPhotoTile> createState() => _DesktopPhotoTileState();
}

class _DesktopPhotoTileState extends State<_DesktopPhotoTile> {
  bool _hovering = false;

  @override
  Widget build(BuildContext context) {
    return MouseRegion(
      onEnter: (_) => setState(() => _hovering = true),
      onExit: (_) => setState(() => _hovering = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: ClipRRect(
          borderRadius: BorderRadius.circular(PbRadii.thumb),
          child: Stack(
            fit: StackFit.expand,
            children: [
              const ColoredBox(color: PbColors.surface),
              Image.network(
                widget.api.thumbUrl(widget.photo.id, 'small'),
                headers: widget.api.mediaHeaders,
                fit: BoxFit.cover,
                errorBuilder: (_, __, ___) => const ColoredBox(
                  color: PbColors.surface2,
                  child: Icon(Icons.broken_image_rounded,
                      color: PbColors.text3, size: 32),
                ),
              ),
              AnimatedContainer(
                duration: const Duration(milliseconds: 150),
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(PbRadii.thumb),
                  border: Border.all(
                    color: _hovering ? PbColors.amber : Colors.transparent,
                    width: 2,
                  ),
                ),
              ),
              if (widget.photo.isVideo)
                const Center(
                  child: Icon(Icons.play_circle_fill_rounded,
                      color: Colors.white70, size: 34),
                ),
              if (widget.photo.isOthers)
                Positioned(
                    left: 6,
                    bottom: 6,
                    child: PhotoOwnerTag(widget.photo.ownerName)),
              if (_hovering && widget.onRemove != null)
                Positioned(
                  top: 4,
                  right: 4,
                  child: IconButton(
                    tooltip: '移出相册',
                    icon: const Icon(Icons.close_rounded, size: 16),
                    onPressed: widget.onRemove,
                    style: IconButton.styleFrom(
                      foregroundColor: PbColors.text,
                      backgroundColor: PbColors.overlay,
                      fixedSize: const Size(28, 28),
                      minimumSize: const Size(28, 28),
                      padding: EdgeInsets.zero,
                    ),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

class _EmptyState extends StatelessWidget {
  final IconData icon;
  final String title;
  final Widget? action;

  const _EmptyState({required this.icon, required this.title, this.action});

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 48),
      child: Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 62, color: PbColors.text3),
            const SizedBox(height: 14),
            Text(title,
                style: const TextStyle(fontSize: 16, color: PbColors.text2)),
            if (action != null) ...[
              const SizedBox(height: 16),
              action!,
            ],
          ],
        ),
      ),
    );
  }
}
