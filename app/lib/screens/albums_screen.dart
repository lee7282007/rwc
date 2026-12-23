import 'package:flutter/material.dart';
import '../models/shared_album.dart';
import '../services/api_service.dart';
import '../widgets/album_sharing.dart';
import 'album_detail_screen.dart';
import '../theme/pb_theme.dart';

class AlbumsScreen extends StatefulWidget {
  final ApiService api;
  const AlbumsScreen({super.key, required this.api});

  @override
  State<AlbumsScreen> createState() => _AlbumsScreenState();
}

class _AlbumsScreenState extends State<AlbumsScreen> {
  List<SharedAlbum> _albums = [];
  bool _loading = true;
  String? _error;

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
      _error = '加载失败';
    }
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _createAlbum() async {
    final name = await askAlbumName(context, title: '新建共享相册');
    if (name == null) return;

    try {
      await widget.api.createAlbum(name);
      _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('创建失败')),
        );
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('共享相册',
            style: TextStyle(fontWeight: FontWeight.w700, fontSize: 24)),
        actions: [
          IconButton(icon: const Icon(Icons.refresh_rounded), onPressed: _load),
        ],
      ),
      floatingActionButton: FloatingActionButton(
        onPressed: _createAlbum,
        child: const Icon(Icons.add),
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? Center(
                  child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(_error!, style: TextStyle(color: PbColors.text2)),
                    const SizedBox(height: 12),
                    FilledButton.tonal(
                        onPressed: _load, child: const Text('重试')),
                  ],
                ))
              : _albums.isEmpty
                  ? _buildEmpty()
                  : _buildGrid(),
    );
  }

  Widget _buildEmpty() {
    return Center(
        child: Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.photo_album_outlined, size: 72, color: PbColors.text3),
        const SizedBox(height: 16),
        Text('还没有共享相册', style: TextStyle(fontSize: 18, color: PbColors.text2)),
        const SizedBox(height: 8),
        Text('点击右下角 + 创建一个',
            style: TextStyle(fontSize: 14, color: PbColors.text3)),
      ],
    ));
  }

  Widget _buildGrid() {
    return RefreshIndicator(
      onRefresh: _load,
      child: GridView.builder(
        padding: const EdgeInsets.all(16),
        gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
          crossAxisCount: 2,
          mainAxisSpacing: 12,
          crossAxisSpacing: 12,
          childAspectRatio: 1.0,
        ),
        itemCount: _albums.length,
        itemBuilder: (ctx, i) => _AlbumCard(
          album: _albums[i],
          api: widget.api,
          onTap: () async {
            await Navigator.of(context).push(MaterialPageRoute(
              builder: (_) =>
                  AlbumDetailScreen(api: widget.api, albumId: _albums[i].id),
            ));
            _load(); // refresh after returning
          },
        ),
      ),
    );
  }
}

class _AlbumCard extends StatelessWidget {
  final SharedAlbum album;
  final ApiService api;
  final VoidCallback onTap;

  const _AlbumCard(
      {required this.album, required this.api, required this.onTap});

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      child: Container(
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(14),
          color: PbColors.surface2,
          border: Border.all(color: PbColors.hairline),
        ),
        clipBehavior: Clip.antiAlias,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            // Cover
            Expanded(
              child: album.coverPhotoId.isNotEmpty
                  ? Image.network(
                      api.thumbUrl(album.coverPhotoId, 'small'),
                      headers: api.mediaHeaders,
                      fit: BoxFit.cover,
                      errorBuilder: (_, __, ___) => _placeholder(),
                    )
                  : _placeholder(),
            ),
            // Info
            Padding(
              padding: const EdgeInsets.all(10),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(album.name,
                      style: const TextStyle(
                          fontSize: 15, fontWeight: FontWeight.w600),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis),
                  const SizedBox(height: 2),
                  Text(
                    [
                      '${album.photoCount} 张',
                      if (album.sharingLabel.isNotEmpty) album.sharingLabel,
                    ].join(' · '),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: PbColors.text2),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _placeholder() {
    return Container(
      color: PbColors.surface2,
      child: Icon(Icons.photo_album_outlined, size: 40, color: PbColors.text3),
    );
  }
}
