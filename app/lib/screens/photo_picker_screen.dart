import 'package:flutter/material.dart';
import '../models/photo.dart';
import '../services/api_service.dart';
import '../services/timeline_pager.dart';
import '../theme/pb_theme.dart';

class PhotoPickerScreen extends StatefulWidget {
  final ApiService api;
  const PhotoPickerScreen({super.key, required this.api});

  @override
  State<PhotoPickerScreen> createState() => _PhotoPickerScreenState();
}

class _PhotoPickerScreenState extends State<PhotoPickerScreen> {
  // This account's own photos, from all its devices: without 'all' the node
  // gives a phone only what that phone uploaded.
  late final TimelinePager _pager =
      TimelinePager(widget.api, pageSize: 200, scope: 'all');
  List<Photo> get _photos => _pager.photos;
  final Set<String> _selected = {};
  bool _loading = true;
  bool _loadingMore = false;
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
    setState(() => _loading = true);
    try {
      await _pager.loadMore();
    } catch (_) {}
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _loadMore() async {
    if (_loadingMore || _photos.isEmpty || !_pager.hasMore) return;
    _loadingMore = true;
    try {
      final more = await _pager.loadMore();
      if (more.isNotEmpty && mounted) setState(() {});
    } catch (_) {}
    _loadingMore = false;
  }

  void _toggle(String id) {
    setState(() {
      if (_selected.contains(id)) {
        _selected.remove(id);
      } else {
        _selected.add(id);
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text(_selected.isEmpty ? '选择照片' : '已选 ${_selected.length} 张'),
        actions: [
          if (_selected.isNotEmpty)
            TextButton(
              onPressed: () => Navigator.pop(context, _selected.toList()),
              child: const Text('完成',
                  style: TextStyle(fontWeight: FontWeight.w600)),
            ),
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _photos.isEmpty
              ? Center(
                  child: Text('没有照片', style: TextStyle(color: PbColors.text2)))
              : GridView.builder(
                  controller: _scroll,
                  padding: const EdgeInsets.all(2),
                  gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
                    maxCrossAxisExtent: 130,
                    mainAxisSpacing: 2,
                    crossAxisSpacing: 2,
                  ),
                  itemCount: _photos.length,
                  itemBuilder: (ctx, i) {
                    final photo = _photos[i];
                    final isSelected = _selected.contains(photo.id);
                    return GestureDetector(
                      onTap: () => _toggle(photo.id),
                      child: Stack(
                        fit: StackFit.expand,
                        children: [
                          Image.network(
                            widget.api.thumbUrl(photo.id, 'small'),
                            headers: widget.api.mediaHeaders,
                            fit: BoxFit.cover,
                            errorBuilder: (_, __, ___) => Container(
                              color: PbColors.surface2,
                              child: const Icon(Icons.broken_image,
                                  color: PbColors.text3),
                            ),
                          ),
                          if (isSelected)
                            Container(
                              color: PbColors.amber.withValues(alpha: 0.3),
                              alignment: Alignment.topRight,
                              padding: const EdgeInsets.all(4),
                              child: const Icon(Icons.check_circle_rounded,
                                  color: PbColors.amber, size: 24),
                            )
                          else
                            Positioned(
                              top: 4,
                              right: 4,
                              child: Container(
                                width: 22,
                                height: 22,
                                decoration: BoxDecoration(
                                  shape: BoxShape.circle,
                                  border:
                                      Border.all(color: Colors.white, width: 2),
                                ),
                              ),
                            ),
                        ],
                      ),
                    );
                  },
                ),
    );
  }
}
