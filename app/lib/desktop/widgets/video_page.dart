import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:video_player/video_player.dart';

import '../../documents/document_models.dart' show DocsException;
import '../../theme/pb_theme.dart';
import 'viewer_chrome.dart';

/// Whether video_player has a player on this system: not on Windows or Linux.
bool get videoPlaysHere =>
    defaultTargetPlatform != TargetPlatform.windows &&
    defaultTargetPlatform != TargetPlatform.linux;

/// A single video (or sound) in a viewer: shows the poster, then streams on
/// demand with a play/pause + scrubber overlay. The node serves byte ranges,
/// so seeking works.
class VideoPage extends StatefulWidget {
  final String url;

  /// The still under it; with [poster] given instead, that stays up while it
  /// plays (a sound has no picture).
  final String posterUrl;
  final Widget? poster;

  /// Waits until [url] can be played, saying how far that is in percent.
  final Future<void> Function(ValueChanged<int> onProgress)? prepare;

  /// Opens it in another program: the way to play it where the app has no
  /// player (Windows), and the way out when it will not play.
  final VoidCallback? onOpenElsewhere;

  /// Credentials for the poster and the video; neither request has its own.
  final Map<String, String> headers;
  final bool controlsVisible;
  final VoidCallback onTap;

  const VideoPage({
    super.key,
    required this.url,
    this.posterUrl = '',
    this.poster,
    this.prepare,
    this.onOpenElsewhere,
    this.headers = const {},
    required this.controlsVisible,
    required this.onTap,
  });

  @override
  State<VideoPage> createState() => _VideoPageState();
}

class _VideoPageState extends State<VideoPage> {
  VideoPlayerController? _controller;
  bool _loading = false;
  bool _failed = false;
  String _why = '';
  int? _percent;

  Future<void> _start() async {
    if (_controller != null || _loading) return;
    if (!videoPlaysHere && widget.onOpenElsewhere != null) {
      widget.onOpenElsewhere!();
      return;
    }
    setState(() => _loading = true);
    if (widget.prepare case final prepare?) {
      try {
        await prepare((percent) {
          if (mounted) setState(() => _percent = percent);
        });
      } catch (e) {
        if (!mounted) return;
        setState(() {
          _failed = true;
          _why = e is DocsException ? e.message : '';
          _loading = false;
        });
        return;
      }
      if (!mounted) return;
      setState(() => _percent = null);
    }
    final c = VideoPlayerController.networkUrl(Uri.parse(widget.url),
        httpHeaders: widget.headers);
    try {
      await c.initialize();
      if (!mounted) {
        await c.dispose();
        return;
      }
      c.addListener(_onTick);
      setState(() {
        _controller = c;
        _loading = false;
      });
      await c.play();
    } catch (_) {
      await c.dispose();
      if (!mounted) return;
      setState(() {
        _failed = true;
        _loading = false;
      });
    }
  }

  void _onTick() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _controller?.removeListener(_onTick);
    _controller?.dispose();
    super.dispose();
  }

  void _togglePlay() {
    final c = _controller;
    if (c == null) {
      _start();
      return;
    }
    c.value.isPlaying ? c.pause() : c.play();
    setState(() {});
  }

  static String _fmt(Duration d) {
    final m = d.inMinutes.remainder(60).toString().padLeft(2, '0');
    final s = d.inSeconds.remainder(60).toString().padLeft(2, '0');
    final h = d.inHours;
    return h > 0 ? '$h:$m:$s' : '$m:$s';
  }

  @override
  Widget build(BuildContext context) {
    final c = _controller;
    final ready = c != null && c.value.isInitialized;

    return GestureDetector(
      onTap: widget.onTap,
      behavior: HitTestBehavior.opaque,
      child: Stack(
        alignment: Alignment.center,
        children: [
          // Poster frame under everything until the video is ready.
          if (widget.poster != null)
            Center(child: widget.poster)
          else if (!ready)
            Center(
              child: Image.network(
                widget.posterUrl,
                headers: widget.headers,
                fit: BoxFit.contain,
                errorBuilder: (_, __, ___) => const SizedBox.shrink(),
              ),
            ),
          if (ready && widget.poster == null)
            Center(
              child: AspectRatio(
                aspectRatio:
                    c.value.aspectRatio == 0 ? 16 / 9 : c.value.aspectRatio,
                child: VideoPlayer(c),
              ),
            ),

          if (_loading)
            Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                const CircularProgressIndicator(
                    color: PbColors.cyan, strokeWidth: 2),
                if (_percent case final percent?) ...[
                  const SizedBox(height: 14),
                  Container(
                    padding:
                        const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
                    decoration: BoxDecoration(
                      color: kViewerChrome,
                      borderRadius: BorderRadius.circular(14),
                    ),
                    child: Text('正在转成能播放的格式 $percent%',
                        style: const TextStyle(
                            color: PbColors.text, fontSize: 13)),
                  ),
                ],
              ],
            ),

          if (_failed)
            Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                const Icon(Icons.videocam_off_rounded,
                    color: PbColors.text3, size: 56),
                const SizedBox(height: 8),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 480),
                  child: Text(_why.isEmpty ? '无法播放' : _why,
                      maxLines: 4,
                      overflow: TextOverflow.ellipsis,
                      textAlign: TextAlign.center,
                      style:
                          const TextStyle(color: PbColors.text2, fontSize: 13)),
                ),
                if (widget.onOpenElsewhere case final open?)
                  TextButton(onPressed: open, child: const Text('用默认程序打开')),
              ],
            ),

          // Big center play/pause button: shown when paused/not-started, or
          // whenever the info chrome is visible.
          if (!_loading &&
              !_failed &&
              (!ready || !c.value.isPlaying || widget.controlsVisible))
            _CenterButton(
              icon: (ready && c.value.isPlaying)
                  ? Icons.pause_rounded
                  : Icons.play_arrow_rounded,
              onTap: _togglePlay,
            ),

          // Scrubber, shown together with the viewer's info chrome.
          if (ready && widget.controlsVisible)
            Positioned(
              left: 24,
              right: 24,
              bottom: 72,
              child: Row(
                children: [
                  Text(_fmt(c.value.position),
                      style: kViewerInfoText.copyWith(color: PbColors.text)),
                  Expanded(
                    child: SliderTheme(
                      data: SliderThemeData(
                        trackHeight: 3,
                        overlayShape: SliderComponentShape.noOverlay,
                        thumbShape:
                            const RoundSliderThumbShape(enabledThumbRadius: 6),
                      ),
                      child: Slider(
                        min: 0,
                        max: c.value.duration.inMilliseconds.toDouble(),
                        value: c.value.position.inMilliseconds
                            .clamp(0, c.value.duration.inMilliseconds)
                            .toDouble(),
                        activeColor: PbColors.amber,
                        inactiveColor: PbColors.border,
                        thumbColor: PbColors.amber,
                        onChanged: (v) {
                          c.seekTo(Duration(milliseconds: v.round()));
                        },
                      ),
                    ),
                  ),
                  Text(_fmt(c.value.duration),
                      style: kViewerInfoText.copyWith(color: PbColors.text)),
                  const SizedBox(width: 8),
                  IconButton(
                    icon: Icon(
                      c.value.volume == 0
                          ? Icons.volume_off_rounded
                          : Icons.volume_up_rounded,
                      color: PbColors.text,
                    ),
                    onPressed: () {
                      c.setVolume(c.value.volume == 0 ? 1 : 0);
                      setState(() {});
                    },
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
}

class _CenterButton extends StatelessWidget {
  final IconData icon;
  final VoidCallback onTap;
  const _CenterButton({required this.icon, required this.onTap});

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      child: Container(
        width: 68,
        height: 68,
        decoration: kViewerChromeCircle,
        child: Icon(icon, color: PbColors.text, size: 40),
      ),
    );
  }
}
