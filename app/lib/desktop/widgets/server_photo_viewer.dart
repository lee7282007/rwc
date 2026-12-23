import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import '../../models/home_zone.dart';
import '../../models/photo.dart';
import '../../widgets/album_sharing.dart';
import '../../widgets/live_photo_view.dart';
import '../../services/api_service.dart';
import '../photo_time.dart';
import '../../theme/pb_theme.dart';
import 'video_page.dart';
import 'viewer_chrome.dart';

/// Full-screen photo viewer with keyboard navigation for desktop.
class ServerPhotoViewer extends StatefulWidget {
  final List<Photo> photos;
  final int initialIndex;
  final ApiService api;

  /// The node's home zone, which capture times show in. Fetched from [api]
  /// when not given.
  final HomeZone? zone;

  const ServerPhotoViewer({
    super.key,
    required this.photos,
    required this.initialIndex,
    required this.api,
    this.zone,
  });

  @override
  State<ServerPhotoViewer> createState() => _ServerPhotoViewerState();
}

class _ServerPhotoViewerState extends State<ServerPhotoViewer> {
  late int _index;
  late final PageController _pageController;
  final FocusNode _focusNode = FocusNode();
  bool _showInfo = true;
  HomeZone? _zone;

  @override
  void initState() {
    super.initState();
    _index = widget.initialIndex;
    _pageController = PageController(initialPage: _index);
    _zone = widget.zone;
    if (_zone == null) {
      widget.api.homeZone().then((zone) {
        if (mounted && zone != null) setState(() => _zone = zone);
      });
    }
  }

  @override
  void dispose() {
    _pageController.dispose();
    _focusNode.dispose();
    super.dispose();
  }

  Photo get _current => widget.photos[_index];

  void _goTo(int idx) {
    if (idx < 0 || idx >= widget.photos.length) return;
    _pageController.animateToPage(idx,
        duration: const Duration(milliseconds: 200), curve: Curves.easeInOut);
  }

  void _handleKey(KeyEvent event) {
    if (event is! KeyDownEvent) return;
    switch (event.logicalKey) {
      case LogicalKeyboardKey.arrowLeft:
        _goTo(_index - 1);
        break;
      case LogicalKeyboardKey.arrowRight:
        _goTo(_index + 1);
        break;
      case LogicalKeyboardKey.escape:
        Navigator.of(context).pop();
        break;
    }
  }

  String _formatSize(int bytes) {
    if (bytes < 1024) return '$bytes B';
    if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      body: KeyboardListener(
        focusNode: _focusNode,
        autofocus: true,
        onKeyEvent: _handleKey,
        child: Stack(
          children: [
            // Photo pages
            PageView.builder(
              controller: _pageController,
              itemCount: widget.photos.length,
              onPageChanged: (i) => setState(() => _index = i),
              itemBuilder: (_, i) {
                final photo = widget.photos[i];
                if (photo.isVideo) {
                  return VideoPage(
                    // A ValueKey keeps each video's controller bound to its own
                    // page as the PageView recycles item states while swiping.
                    key: ValueKey('video-${photo.id}'),
                    url: widget.api.playUrl(photo.id),
                    posterUrl: widget.api.thumbUrl(photo.id, 'medium'),
                    headers: widget.api.mediaHeaders,
                    controlsVisible: _showInfo,
                    onTap: () => setState(() => _showInfo = !_showInfo),
                  );
                }
                return GestureDetector(
                  onTap: () => setState(() => _showInfo = !_showInfo),
                  child: InteractiveViewer(
                    minScale: 1,
                    maxScale: 5,
                    child: Center(
                      child: LivePhotoView(
                        photo: photo,
                        api: widget.api,
                        stillBuilder: (_) => Image.network(
                          widget.api.originalUrl(photo.id),
                          headers: widget.api.mediaHeaders,
                          fit: BoxFit.contain,
                          loadingBuilder: (_, child, progress) {
                            if (progress == null) return child;
                            // Show thumbnail while loading original
                            return Stack(
                              alignment: Alignment.center,
                              children: [
                                Image.network(
                                  widget.api.thumbUrl(photo.id, 'medium'),
                                  headers: widget.api.mediaHeaders,
                                  fit: BoxFit.contain,
                                ),
                                CircularProgressIndicator(
                                  value: progress.expectedTotalBytes != null
                                      ? progress.cumulativeBytesLoaded /
                                          progress.expectedTotalBytes!
                                      : null,
                                  color: PbColors.cyan,
                                  strokeWidth: 2,
                                ),
                              ],
                            );
                          },
                          errorBuilder: (_, __, ___) => const Icon(
                            Icons.broken_image_rounded,
                            color: PbColors.text3,
                            size: 64,
                          ),
                        ),
                      ),
                    ),
                  ),
                );
              },
            ),

            // Top bar
            if (_showInfo)
              Positioned(
                top: 0,
                left: 0,
                right: 0,
                child: Container(
                  decoration: BoxDecoration(
                    gradient: LinearGradient(
                      begin: Alignment.topCenter,
                      end: Alignment.bottomCenter,
                      colors: [viewerFade(0.8), viewerFade(0)],
                    ),
                  ),
                  padding: EdgeInsets.fromLTRB(
                      20, 16 + MediaQuery.paddingOf(context).top, 20, 32),
                  child: Row(
                    children: [
                      IconButton(
                        style: IconButton.styleFrom(
                          fixedSize: const Size(44, 44),
                          backgroundColor: kViewerChrome,
                          side: const BorderSide(color: PbColors.hairline),
                        ),
                        icon: const Icon(Icons.arrow_back_rounded,
                            color: PbColors.text, size: 20),
                        onPressed: () => Navigator.of(context).pop(),
                      ),
                      const SizedBox(width: 14),
                      Expanded(
                        child: Text(
                          _current.filename,
                          style: const TextStyle(
                              color: PbColors.text,
                              fontSize: 14,
                              fontWeight: FontWeight.w600),
                          overflow: TextOverflow.ellipsis,
                        ),
                      ),
                      const SizedBox(width: 10),
                      if (_current.isOthers)
                        Padding(
                          padding: const EdgeInsets.only(right: 10),
                          child: PhotoOwnerTag('来自 ${_current.ownerName}'),
                        )
                      else
                        IconButton(
                          key: const ValueKey('viewer-add-to-album'),
                          tooltip: '加到相册',
                          icon: const Icon(Icons.add_photo_alternate_outlined,
                              color: PbColors.text, size: 20),
                          onPressed: () => showAddToAlbum(context,
                              api: widget.api, photoIds: [_current.id]),
                        ),
                      Container(
                        height: 28,
                        alignment: Alignment.center,
                        padding: const EdgeInsets.symmetric(horizontal: 12),
                        decoration: BoxDecoration(
                          color: kViewerChrome,
                          borderRadius: BorderRadius.circular(14),
                          border: Border.all(color: PbColors.hairline),
                        ),
                        child: Text(
                          '${_index + 1} / ${widget.photos.length}',
                          style: kViewerInfoText,
                        ),
                      ),
                    ],
                  ),
                ),
              ),

            // Bottom info bar
            if (_showInfo)
              Positioned(
                bottom: 0,
                left: 0,
                right: 0,
                child: Container(
                  decoration: BoxDecoration(
                    gradient: LinearGradient(
                      begin: Alignment.bottomCenter,
                      end: Alignment.topCenter,
                      colors: [viewerFade(0.9), viewerFade(0)],
                    ),
                  ),
                  padding: EdgeInsets.fromLTRB(
                      28, 40, 28, 20 + MediaQuery.paddingOf(context).bottom),
                  child: Row(
                    children: [
                      if (_current.width > 0)
                        Text(
                          '${_current.width} x ${_current.height}',
                          style: kViewerInfoText,
                        ),
                      const SizedBox(width: 16),
                      Text(
                        _formatSize(_current.size),
                        style: kViewerInfoText,
                      ),
                      const Spacer(),
                      if (_current.takenAt != null)
                        Text(
                          photoTimeText(_current.takenAt!, _zone),
                          style: kViewerInfoText,
                        ),
                    ],
                  ),
                ),
              ),

            // Left/Right arrow buttons
            if (_showInfo && _index > 0)
              Positioned(
                left: 12,
                top: 0,
                bottom: 0,
                child: Center(
                  child: ViewerArrowButton(
                    icon: Icons.chevron_left_rounded,
                    onTap: () => _goTo(_index - 1),
                  ),
                ),
              ),
            if (_showInfo && _index < widget.photos.length - 1)
              Positioned(
                right: 12,
                top: 0,
                bottom: 0,
                child: Center(
                  child: ViewerArrowButton(
                    icon: Icons.chevron_right_rounded,
                    onTap: () => _goTo(_index + 1),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}
