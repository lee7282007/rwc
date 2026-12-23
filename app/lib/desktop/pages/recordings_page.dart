import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:intl/intl.dart';
import 'package:just_audio/just_audio.dart';
import 'package:window_manager/window_manager.dart';

import '../../models/node_recording.dart';
import '../../screens/recordings_screen.dart' show formatRecordingDuration;
import '../../services/api_service.dart';
import '../reveal.dart';
import '../../theme/pb_theme.dart';

/// Meeting recordings stored on this computer's node.
///
/// The folder is the point: the page shows where recordings live so the
/// person can point their own AI tools at it, and every row can be found in
/// the file manager or have its path copied.
class RecordingsDesktopPage extends StatefulWidget {
  final ApiService api;
  const RecordingsDesktopPage({super.key, required this.api});

  @override
  State<RecordingsDesktopPage> createState() => _RecordingsDesktopPageState();
}

class _RecordingsDesktopPageState extends State<RecordingsDesktopPage> {
  RecordingList? _list;
  String? _error;
  bool _loading = true;

  AudioPlayer? _player;
  StreamSubscription<PlayerState>? _playerSub;
  String? _playingId;

  AudioPlayer get _audio {
    if (_player == null) {
      _player = AudioPlayer();
      _playerSub = _player!.playerStateStream.listen((s) {
        if (s.processingState == ProcessingState.completed && mounted) {
          setState(() => _playingId = null);
        }
      });
    }
    return _player!;
  }

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _playerSub?.cancel();
    _player?.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      _list = await widget.api.listRecordings();
    } catch (e) {
      _error = '读取录音列表失败';
    }
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _togglePlay(NodeRecording r) async {
    if (_playingId == r.id) {
      await _audio.stop();
      setState(() => _playingId = null);
      return;
    }
    await _audio.stop();
    try {
      await _audio.setFilePath(r.path);
      setState(() => _playingId = r.id);
      await _audio.play();
    } catch (_) {
      if (mounted) {
        setState(() => _playingId = null);
        _toast('播放失败,文件可能已被移走');
      }
    }
  }

  Future<void> _copy(String text, String what) async {
    await Clipboard.setData(ClipboardData(text: text));
    _toast('已复制$what');
  }

  void _toast(String msg) => ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(content: Text(msg), duration: const Duration(seconds: 2)));

  Future<void> _rename(NodeRecording r) async {
    final controller = TextEditingController(text: r.title)
      ..selection = TextSelection(baseOffset: 0, extentOffset: r.title.length);
    final title = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('重命名'),
        content: SizedBox(
          width: 360,
          child: TextField(
            controller: controller,
            autofocus: true,
            onSubmitted: (v) => Navigator.pop(ctx, v.trim()),
          ),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, controller.text.trim()),
              child: const Text('保存')),
        ],
      ),
    );
    if (title == null || title.isEmpty || title == r.title) return;
    try {
      if (_playingId == r.id) {
        await _audio.stop();
        _playingId = null;
      }
      await widget.api.renameRecording(r.id, title);
      await _load();
    } catch (_) {
      _toast('重命名失败');
    }
  }

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _header(),
          Expanded(child: _body()),
        ],
      ),
    );
  }

  Widget _header() {
    final folder = _list?.folder ?? '';
    return Padding(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 22),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            height: 60,
            child: Row(
              children: [
                const Text('录音', maxLines: 1, style: _pageTitle),
                const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
                IconButton(
                  tooltip: '刷新',
                  icon: const Icon(Icons.refresh_rounded, size: 20),
                  onPressed: _load,
                  style: IconButton.styleFrom(
                    foregroundColor: PbColors.text,
                    backgroundColor: PbColors.surface,
                    fixedSize: const Size(44, 44),
                    side: const BorderSide(color: PbColors.hairline),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(height: 18),
          Container(
            padding: const EdgeInsets.all(18),
            decoration: BoxDecoration(
              color: PbColors.surface,
              borderRadius: BorderRadius.circular(PbRadii.card),
              border: Border.all(color: PbColors.hairline),
            ),
            child: Row(
              children: [
                const _IconSquare(
                  child: Icon(Icons.folder_rounded,
                      size: 20, color: PbColors.amber),
                ),
                const SizedBox(width: 14),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      SelectableText(
                        folder.isEmpty ? '存储节点未返回文件夹位置' : folder,
                        style: TextStyle(
                          color: PbColors.text,
                          fontFamily: folder.isEmpty ? null : PbFonts.mono,
                          fontFamilyFallback: PbFonts.fallback,
                          fontSize: folder.isEmpty ? 14 : 12.5,
                          height: 20 / 13,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      const SizedBox(height: 4),
                      const Text(
                        '所有录音都存在这个文件夹里,按年份分目录。把你的 AI 工具指向这里就能转写、整理。',
                        style: TextStyle(
                            fontSize: 12.5,
                            height: 18 / 12.5,
                            color: PbColors.text2),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 16),
                OutlinedButton(
                  onPressed:
                      folder.isEmpty ? null : () => _copy(folder, '文件夹路径'),
                  child: const Text('复制路径'),
                ),
                const SizedBox(width: 10),
                FilledButton.icon(
                  onPressed: folder.isEmpty ? null : () => openFolder(folder),
                  icon: const Icon(Icons.open_in_new_rounded, size: 16),
                  label: const Text('打开录音文件夹'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _body() {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_error != null) {
      return Center(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          Text(_error!,
              style: const TextStyle(color: PbColors.text, fontSize: 14)),
          const SizedBox(height: 8),
          TextButton(onPressed: _load, child: const Text('重试')),
        ]),
      );
    }
    final items = _list?.items ?? const [];
    if (items.isEmpty) {
      return const Center(
        child: Text('还没有录音。在手机上的「音频」页录音,录完会自动存到这里。',
            style: TextStyle(color: PbColors.text2, fontSize: 13)),
      );
    }
    final fmt = DateFormat('yyyy年M月d日 HH:mm');
    return ListView.separated(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 0, _kSidePadding, 48),
      itemCount: items.length,
      separatorBuilder: (_, __) => const SizedBox(height: 6),
      itemBuilder: (_, i) {
        final r = items[i];
        final playing = _playingId == r.id;
        // The row being played is the one the design shows as selected.
        return Container(
          padding: const EdgeInsets.fromLTRB(11, 9, 10, 9),
          decoration: BoxDecoration(
            color: playing ? PbColors.surface2 : PbColors.surface,
            borderRadius: BorderRadius.circular(PbRadii.row),
            border: Border.all(
                color: playing ? _selectedBorder : PbColors.hairline),
          ),
          child: Row(
            children: [
              _PlayButton(
                playing: playing,
                onPressed: r.path.isEmpty ? null : () => _togglePlay(r),
              ),
              const SizedBox(width: 9),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(r.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                            color: PbColors.text,
                            fontSize: 14,
                            height: 20 / 14,
                            fontWeight: FontWeight.w600)),
                    const SizedBox(height: 2),
                    Text(
                      '${fmt.format(r.recordedAtLocal)} · '
                      '${formatRecordingDuration(r.durationMs)} · '
                      '${(r.size / 1024 / 1024).toStringAsFixed(1)} MB',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          color: PbColors.text2,
                          fontFamily: PbFonts.mono,
                          fontFamilyFallback: PbFonts.monoFallback,
                          fontSize: 11.5,
                          height: 16 / 11.5),
                    ),
                  ],
                ),
              ),
              const SizedBox(width: 12),
              TextButton.icon(
                onPressed:
                    r.path.isEmpty ? null : () => revealInFileManager(r.path),
                icon: const Icon(Icons.folder_open_rounded, size: 16),
                label: Text(revealLabel()),
                style: TextButton.styleFrom(
                  foregroundColor: PbColors.text2,
                  minimumSize: const Size(64, 40),
                  padding: const EdgeInsets.symmetric(horizontal: 14),
                ),
              ),
              IconButton(
                tooltip: '复制路径',
                icon: const Icon(Icons.copy_rounded, size: 18),
                onPressed: r.path.isEmpty ? null : () => _copy(r.path, '路径'),
              ),
              IconButton(
                tooltip: '重命名',
                icon: const Icon(Icons.edit_outlined, size: 18),
                onPressed: () => _rename(r),
              ),
            ],
          ),
        );
      },
    );
  }
}

/// The page's side padding, as on the other pages.
const double _kSidePadding = 36;

/// The playing row's border: amber at 35%, from the design.
const _selectedBorder = Color(0x59FFB454);

const _pageTitle = TextStyle(
  color: PbColors.text,
  fontSize: 30,
  height: 38 / 30,
  letterSpacing: 0.5,
  fontWeight: FontWeight.w700,
);

/// The design's 38×38 surface2 square that a row's icon sits in.
class _IconSquare extends StatelessWidget {
  final Widget child;
  const _IconSquare({required this.child});

  @override
  Widget build(BuildContext context) {
    return Container(
      width: 38,
      height: 38,
      decoration: BoxDecoration(
        color: PbColors.surface2,
        borderRadius: BorderRadius.circular(12),
      ),
      alignment: Alignment.center,
      child: child,
    );
  }
}

/// A row's play/pause control: the icon square, amber while playing, in a
/// 44×44 hit area.
class _PlayButton extends StatelessWidget {
  final bool playing;
  final VoidCallback? onPressed;

  const _PlayButton({required this.playing, required this.onPressed});

  @override
  Widget build(BuildContext context) {
    final color = onPressed == null
        ? PbColors.text3
        : playing
            ? PbColors.amber
            : PbColors.text2;
    return SizedBox(
      width: 44,
      height: 44,
      child: InkResponse(
        onTap: onPressed,
        radius: 24,
        child: Center(
          child: _IconSquare(
            child: Icon(
              playing ? Icons.pause_rounded : Icons.play_arrow_rounded,
              size: 22,
              color: color,
            ),
          ),
        ),
      ),
    );
  }
}
