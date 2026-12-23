import 'package:flutter/material.dart';
import '../models/photo.dart';
import '../models/shared_album.dart';
import '../desktop/widgets/server_photo_viewer.dart';
import '../services/api_service.dart';
import '../widgets/album_sharing.dart';
import 'photo_picker_screen.dart';
import '../theme/pb_theme.dart';

class AlbumDetailScreen extends StatefulWidget {
  final ApiService api;
  final String albumId;
  const AlbumDetailScreen(
      {super.key, required this.api, required this.albumId});

  @override
  State<AlbumDetailScreen> createState() => _AlbumDetailScreenState();
}

class _AlbumDetailScreenState extends State<AlbumDetailScreen> {
  SharedAlbum? _album;
  List<Photo> _photos = [];
  bool _loading = true;
  bool _loadingMore = false;
  String? _error;
  String? _nextCursor;
  // The photo the last page ended on, so the next one resumes right after it
  // even inside a batch added in one go (one second). Old nodes send none.
  String? _nextBeforeId;
  final ScrollController _scroll = ScrollController();

  @override
  void initState() {
    super.initState();
    _load();
    _scroll.addListener(_onScroll);
  }

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  void _onScroll() {
    if (_scroll.position.pixels >= _scroll.position.maxScrollExtent - 200) {
      _loadMore();
    }
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final data = await widget.api.getAlbumDetail(widget.albumId, limit: 100);
      final albumData = data['album'] as Map<String, dynamic>;
      _album = SharedAlbum.fromJson(albumData);
      final photoList = data['photos'] as List<dynamic>? ?? [];
      _photos = photoList.map((j) {
        final m = j as Map<String, dynamic>;
        return Photo.fromJson(m);
      }).toList();
      _nextCursor = data['next_cursor'] as String?;
      _nextBeforeId = data['next_before_id'] as String?;
    } catch (e) {
      _error = '加载失败';
    }
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _loadMore() async {
    if (_loadingMore || _nextCursor == null || _nextCursor!.isEmpty) return;
    _loadingMore = true;
    try {
      final cursor = DateTime.parse(_nextCursor!);
      final data = await widget.api.getAlbumDetail(widget.albumId,
          before: cursor, beforeId: _nextBeforeId, limit: 100);
      final photoList = data['photos'] as List<dynamic>? ?? [];
      final more = photoList
          .map((j) => Photo.fromJson(j as Map<String, dynamic>))
          .toList();
      if (more.isNotEmpty) {
        setState(() {
          _photos.addAll(more);
          _nextCursor = data['next_cursor'] as String?;
          _nextBeforeId = data['next_before_id'] as String?;
        });
      } else {
        _nextCursor = null;
      }
    } catch (_) {}
    _loadingMore = false;
  }

  Future<void> _addPhotos() async {
    final selected = await Navigator.of(context).push<List<String>>(
      MaterialPageRoute(builder: (_) => PhotoPickerScreen(api: widget.api)),
    );
    if (selected == null || selected.isEmpty) return;

    try {
      await widget.api.addPhotosToAlbum(widget.albumId, selected);
      _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('添加失败')),
        );
      }
    }
  }

  Future<void> _removePhoto(String photoId) async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('移除照片'),
        content: const Text('确定从相册中移除这张照片？（不会删除原图）'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('移除')),
        ],
      ),
    );
    if (confirm != true) return;

    try {
      await widget.api.removePhotoFromAlbum(widget.albumId, photoId);
      _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('移除失败')),
        );
      }
    }
  }

  Future<void> _deleteAlbum() async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('删除相册'),
        content: const Text('确定删除这个共享相册？（相册中的照片不会被删除）'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: PbColors.coral),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (confirm != true) return;

    try {
      await widget.api.deleteAlbum(widget.albumId);
      if (mounted) Navigator.pop(context);
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('删除失败')),
        );
      }
    }
  }

  Future<void> _rename() async {
    final name = await askAlbumName(context,
        title: '改名', action: '改名', initial: _album?.name ?? '');
    if (name == null || name == _album?.name) return;
    try {
      await widget.api.updateAlbum(widget.albumId, name);
      _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('改名失败')),
        );
      }
    }
  }

  Future<void> _share() async {
    final left =
        await showAlbumSharing(context, api: widget.api, album: _album!);
    if (!mounted) return;
    if (left) {
      Navigator.pop(context);
    } else {
      _load();
    }
  }

  void _open(int index) {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => ServerPhotoViewer(
          photos: _photos, initialIndex: index, api: widget.api),
    ));
  }

  @override
  Widget build(BuildContext context) {
    final album = _album;
    return Scaffold(
      appBar: AppBar(
        title: Text(_album?.name ?? '...',
            style: const TextStyle(fontWeight: FontWeight.w600)),
        actions: [
          if (album != null)
            IconButton(
              key: const ValueKey('album-share'),
              tooltip: album.canManage ? '共享给…' : '谁能看',
              icon: const Icon(Icons.group_add_outlined),
              onPressed: _share,
            ),
          if (album?.canManage ?? false)
            PopupMenuButton<String>(
              onSelected: (v) => v == 'delete' ? _deleteAlbum() : _rename(),
              itemBuilder: (_) => const [
                PopupMenuItem(value: 'rename', child: Text('改名')),
                PopupMenuItem(
                    value: 'delete',
                    child:
                        Text('删除相册', style: TextStyle(color: PbColors.coral))),
              ],
            ),
        ],
      ),
      floatingActionButton: album?.canAdd ?? false
          ? FloatingActionButton(
              onPressed: _addPhotos,
              child: const Icon(Icons.add_photo_alternate_rounded),
            )
          : null,
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? Center(child: Text(_error!))
              : _photos.isEmpty
                  ? _buildEmpty()
                  : _buildGrid(),
    );
  }

  Widget _buildEmpty() {
    return Center(
        child: Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.add_photo_alternate_outlined,
            size: 72, color: PbColors.text3),
        const SizedBox(height: 16),
        Text('相册中还没有照片', style: TextStyle(fontSize: 18, color: PbColors.text2)),
        const SizedBox(height: 8),
        if (_album?.canAdd ?? false)
          Text('点击右下角按钮添加照片',
              style: TextStyle(fontSize: 14, color: PbColors.text3)),
      ],
    ));
  }

  Widget _buildGrid() {
    return RefreshIndicator(
      onRefresh: _load,
      child: GridView.builder(
        controller: _scroll,
        padding: const EdgeInsets.all(2),
        gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
          crossAxisCount: 3,
          mainAxisSpacing: 2,
          crossAxisSpacing: 2,
        ),
        itemCount: _photos.length,
        itemBuilder: (ctx, i) {
          final photo = _photos[i];
          // Anyone takes out their own; the album's owner, anything.
          final removable = !photo.isOthers || (_album?.canManage ?? false);
          return GestureDetector(
            onTap: () => _open(i),
            onLongPress: removable ? () => _removePhoto(photo.id) : null,
            child: Stack(
              fit: StackFit.expand,
              children: [
                Image.network(
                  widget.api.thumbUrl(photo.id, 'small'),
                  headers: widget.api.mediaHeaders,
                  fit: BoxFit.cover,
                  errorBuilder: (_, __, ___) => Container(
                    color: PbColors.surface2,
                    child:
                        const Icon(Icons.broken_image, color: PbColors.text3),
                  ),
                ),
                if (photo.isVideo)
                  const Center(
                    child: Icon(Icons.play_circle_fill_rounded,
                        color: Colors.white70, size: 30),
                  ),
                if (photo.isOthers)
                  Positioned(
                      left: 5,
                      bottom: 5,
                      child: PhotoOwnerTag(photo.ownerName)),
              ],
            ),
          );
        },
      ),
    );
  }
}
