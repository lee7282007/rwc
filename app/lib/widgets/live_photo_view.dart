import 'package:flutter/material.dart';
import 'package:video_player/video_player.dart';

import '../models/photo.dart';
import '../services/api_service.dart';

/// A still that plays its Live Photo motion clip on long press, the way iOS
/// Photos does.
///
/// The clip is only fetched when the user first presses — a grid of Live Photos
/// would otherwise pull a video for every visible tile.
class LivePhotoView extends StatefulWidget {
  final Photo photo;
  final ApiService api;

  /// Built when the motion isn't playing. Kept as a builder so the caller owns
  /// how the still is loaded (placeholders, fit, zoom).
  final WidgetBuilder stillBuilder;

  /// Whether to draw the LIVE chip over the still. Off when the surrounding
  /// screen shows its own indicator.
  final bool showBadge;

  const LivePhotoView({
    super.key,
    required this.photo,
    required this.api,
    required this.stillBuilder,
    this.showBadge = true,
  });

  @override
  State<LivePhotoView> createState() => _LivePhotoViewState();
}

class _LivePhotoViewState extends State<LivePhotoView> {
  VideoPlayerController? _controller;
  bool _playing = false;
  bool _loading = false;

  @override
  void initState() {
    super.initState();
    // Warm the clip up front. Only one photo is on screen in the viewer, so
    // this is a single fetch — and it's what makes the first press feel
    // instant instead of showing a spinner.
    if (widget.photo.isLivePhoto) _prepare();
  }

  @override
  void dispose() {
    _controller?.dispose();
    super.dispose();
  }

  Future<VideoPlayerController?> _prepare() async {
    if (_controller != null) return _controller;
    try {
      final c = VideoPlayerController.networkUrl(
        Uri.parse(widget.api.originalUrl(widget.photo.livePhotoId)),
        httpHeaders: widget.api.mediaHeaders,
      );
      await c.initialize();
      if (!mounted) {
        c.dispose();
        return null;
      }
      setState(() => _controller = c);
      return c;
    } catch (_) {
      return null;
    }
  }

  Future<void> _start() async {
    if (!widget.photo.isLivePhoto || _loading || _playing) return;
    setState(() => _loading = true);

    try {
      final controller = await _prepare();
      if (controller == null || !mounted) {
        if (mounted) setState(() => _loading = false);
        return;
      }
      await controller.seekTo(Duration.zero);
      await controller.play();
      if (!mounted) return;
      setState(() {
        _loading = false;
        _playing = true;
      });
      // The clip is about a second; drop back to the still when it ends rather
      // than leaving a frozen last frame.
      controller.addListener(_stopWhenFinished);
    } catch (_) {
      if (mounted) setState(() => _loading = false);
    }
  }

  void _stopWhenFinished() {
    final c = _controller;
    if (c == null || !mounted) return;
    if (c.value.position >= c.value.duration && !c.value.isPlaying) {
      _stop();
    }
  }

  void _stop() {
    _controller?.removeListener(_stopWhenFinished);
    _controller?.pause();
    if (mounted && _playing) setState(() => _playing = false);
  }

  @override
  Widget build(BuildContext context) {
    if (!widget.photo.isLivePhoto) return widget.stillBuilder(context);

    final controller = _controller;
    final ready = controller != null && controller.value.isInitialized;

    return GestureDetector(
      onLongPressStart: (_) => _start(),
      onLongPressEnd: (_) => _stop(),
      onLongPressCancel: _stop,
      // Loose so the stack hugs the still instead of filling the screen —
      // otherwise the badge floats out in the letterbox rather than sitting on
      // the photo.
      child: Stack(
        fit: StackFit.loose,
        alignment: Alignment.center,
        children: [
          // The still stays mounted underneath, so the swap is a fade rather
          // than a rebuild, and there is no gap while the first frame arrives.
          widget.stillBuilder(context),
          if (ready)
            Positioned.fill(
              child: IgnorePointer(
                child: AnimatedOpacity(
                  opacity: _playing ? 1 : 0,
                  duration: const Duration(milliseconds: 180),
                  curve: Curves.easeOut,
                  // Same box and same fit as the still, so starting playback
                  // doesn't resize or shift the picture.
                  child: FittedBox(
                    fit: BoxFit.contain,
                    child: SizedBox(
                      width: controller.value.size.width,
                      height: controller.value.size.height,
                      child: VideoPlayer(controller),
                    ),
                  ),
                ),
              ),
            ),
          if (widget.showBadge)
            Positioned(
              top: 10,
              left: 10,
              child: AnimatedOpacity(
                opacity: _playing ? 0 : 1,
                duration: const Duration(milliseconds: 180),
                child: _LiveBadge(loading: _loading),
              ),
            ),
        ],
      ),
    );
  }
}

/// The LIVE chip, so it's discoverable that this photo can animate.
class _LiveBadge extends StatelessWidget {
  final bool loading;
  const _LiveBadge({this.loading = false});

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      decoration: BoxDecoration(
        color: Colors.black.withValues(alpha: 0.45),
        borderRadius: BorderRadius.circular(999),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (loading)
            const SizedBox(
              width: 11,
              height: 11,
              child: CircularProgressIndicator(
                strokeWidth: 1.6,
                valueColor: AlwaysStoppedAnimation(Colors.white),
              ),
            )
          else
            const Icon(Icons.motion_photos_on_rounded,
                size: 13, color: Colors.white),
          const SizedBox(width: 4),
          const Text('LIVE',
              style: TextStyle(
                  color: Colors.white,
                  fontSize: 10,
                  fontWeight: FontWeight.w700,
                  letterSpacing: 0.5)),
        ],
      ),
    );
  }
}

/// Small corner marker for grid tiles that can animate.
class LivePhotoTileBadge extends StatelessWidget {
  const LivePhotoTileBadge({super.key});

  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.all(3),
        decoration: BoxDecoration(
          color: Colors.black.withValues(alpha: 0.4),
          borderRadius: BorderRadius.circular(999),
        ),
        child: const Icon(Icons.motion_photos_on_rounded,
            size: 12, color: Colors.white),
      );
}
