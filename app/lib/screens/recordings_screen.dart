import 'dart:async';
import 'dart:io';
import 'dart:math' as math;

import 'package:camera/camera.dart' show CameraException;
import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:intl/intl.dart';
import 'package:just_audio/just_audio.dart';
import 'package:path/path.dart' as p;
import '../models/recording.dart';
import '../services/photo_selection.dart' show formatBytes;
import '../services/recording_cleanup.dart';
import '../services/recording_merger.dart';
import '../services/segmented_recorder.dart';
import '../services/connection_service.dart';
import '../services/launch_actions.dart';
import '../services/meeting_camera.dart';
import '../services/meeting_capture.dart';
import '../services/recording_store.dart';
import '../services/recording_sync.dart';
import '../services/recording_upload_client.dart';
import '../services/recording_uploader.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_glyph.dart';
import '../widgets/pb_phone.dart';

/// "1:35:07" or "12:05": how long a recording runs.
String formatRecordingDuration(int ms) {
  final total = Duration(milliseconds: ms);
  final h = total.inHours;
  final m = total.inMinutes.remainder(60);
  final s = total.inSeconds.remainder(60).toString().padLeft(2, '0');
  return h > 0 ? '$h:${m.toString().padLeft(2, '0')}:$s' : '$m:$s';
}

/// Where a recording is, in words. [uploading]: it is on its way to the node
/// right now. A failed upload is retried on its own, so it only waits.
String recordingStatusLabel(Recording r,
    {bool live = false, bool uploading = false}) {
  switch (r.status) {
    case UploadStatus.recording:
      return live ? '录音中' : '等待恢复';
    case UploadStatus.processing:
      return '已存在手机 · 正在处理';
    case UploadStatus.pending:
      return uploading ? '正在上传' : '等待上传';
    case UploadStatus.failed:
      return uploading ? '正在上传' : '等待重试';
    case UploadStatus.uploaded:
      return r.freed ? '已上传 · 手机上已清理' : '已上传';
  }
}

/// "视频 2 · 照片 5" for a meeting with videos or photos; null otherwise.
String? meetingSummaryLabel(Recording r) {
  final videos = r.countOf(CaptureKind.video);
  final photos = r.countOf(CaptureKind.photo);
  final parts = [
    if (videos > 0) '视频 $videos',
    if (photos > 0) '照片 $photos',
  ];
  return parts.isEmpty ? null : parts.join(' · ');
}

/// How long a recording runs: the joined file's length, or before it is
/// joined, its segments' together.
int _shownDurationMs(Recording r) => r.durationMs > 0
    ? r.durationMs
    : r.items
        .where((i) => i.kind == CaptureKind.audio)
        .fold(0, (sum, i) => sum + i.durationMs);

/// The time the recording began, as the phone showed it.
String _recordedAtLabel(Recording r) {
  final local = r.createdAt.toUtc().add(Duration(minutes: r.tzOffsetMin));
  return DateFormat('M月d日 HH:mm').format(local);
}

class RecordingsScreen extends StatefulWidget {
  /// Injectable for tests; defaults to a fresh store in production.
  final RecordingStore? store;

  /// Injectable for tests; must record into [store].
  final SegmentedRecorder? recorder;

  /// Injectable for tests; defaults to the device's back camera.
  final MeetingCamera? camera;
  const RecordingsScreen({super.key, this.store, this.recorder, this.camera});

  @override
  State<RecordingsScreen> createState() => _RecordingsScreenState();
}

class _RecordingsScreenState extends State<RecordingsScreen>
    with WidgetsBindingObserver {
  late final RecordingStore _store;
  late final SegmentedRecorder _recorder = widget.recorder ??
      SegmentedRecorder(
        backend: RecordBackend(),
        merger: ChannelSegmentMerger(),
        store: _store,
      );
  late final MeetingCapture _capture = MeetingCapture(
    recorder: _recorder,
    camera: widget.camera ?? PluginMeetingCamera(),
  );

  /// The viewfinder is showing: for a video, or to aim a photo.
  bool _cameraOpen = false;

  late final RecordingCleanup _cleanup = RecordingCleanup(_store);

  /// 同步完自动清理手机上的文件.
  bool _autoFree = false;

  /// Lazily initialized to avoid constructing AudioPlayer in the test VM
  /// where platform plugin channels are not registered. On-device behavior
  /// is unchanged: the player is created on the first tap of the play button.
  AudioPlayer? _player;
  StreamSubscription<PlayerState>? _playerStateSub;

  /// Returns the shared player, creating it (and subscribing to completion
  /// events) exactly once.
  AudioPlayer get _audioPlayer {
    if (_player == null) {
      _player = AudioPlayer();
      _playerStateSub = _player!.playerStateStream.listen((state) {
        if (state.processingState == ProcessingState.completed) {
          if (mounted) {
            setState(() {
              _playingId = null;
              _musicPlaying = false;
            });
          }
        }
      });
    }
    return _player!;
  }

  ResumableRecordingUploadClient? _client;

  /// Joins, checksums and uploads in the background, retrying on its own.
  late final RecordingSync _sync =
      RecordingSync(store: _store, recorder: _recorder);
  bool _busy = false;
  Timer? _ticker;
  String? _playingId;
  String? _musicPath;
  String? _musicName;
  bool _musicPlaying = false;

  @override
  void initState() {
    super.initState();
    _store = widget.store ?? RecordingStore();
    _sync.addListener(_onSyncChanged);
    WidgetsBinding.instance.addObserver(this);
    LaunchActions.startRecording.addListener(_startFromHome);
    _init();
  }

  /// The list is loaded and any interrupted meeting joined: safe to start.
  bool _loaded = false;

  /// 开始录音 from the home screen widget or the icon menu: start right
  /// away, unless a meeting is already recording.
  void _startFromHome() {
    if (!_loaded || !mounted || !LaunchActions.startRecording.value) return;
    LaunchActions.done();
    if (!_recorder.isRecording) unawaited(_toggleRecord());
  }

  Future<void> _init() async {
    // Skip load() when a store was injected by the caller/test: it is already
    // loaded. Only load when we created our own store.
    if (widget.store == null) await _store.load();
    _autoFree = await RecordingCleanup.autoFree();
    // Joining and uploads run behind: a meeting starts at once.
    _loaded = true;
    _startFromHome();
    // A meeting the app died in, or one stopped before it was joined.
    unawaited(_sync.run());
    final conn = ConnectionService();
    final serverUrl = await conn.getSavedServer();
    final deviceId = await conn.getDeviceId();
    if (serverUrl != null && serverUrl.isNotEmpty && mounted) {
      final client =
          ResumableRecordingUploadClient(serverUrl, deviceId: deviceId);
      _client = client;
      _sync.attach(
        RecordingUploader(_store, client),
        probe: client.reachable,
        renameRemote: (r) async {
          await client.renameRemote(r.remoteId!, r.title);
        },
        onUploaded: (_) async {
          final freed = await _cleanup.freeAfterSync();
          if (freed > 0) _say('已清理手机上已同步的录音,释放 ${formatBytes(freed)}');
        },
      );
    }
    if (mounted) setState(() {});
  }

  void _onSyncChanged() {
    if (mounted) setState(() {});
  }

  /// The screen usually outlives the meeting that was interrupted: iOS
  /// suspends the app rather than relaunching it. Coming back joins what
  /// waits (等待恢复) and retries waiting uploads at once.
  ///
  /// A video only records in the foreground: leaving the app (or locking the
  /// screen) ends it and hands the microphone back, and the meeting goes on
  /// as audio.
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.paused && _cameraOpen) {
      // The system takes the camera from a backgrounded app anyway.
      unawaited(_capture.isRecordingVideo ? _endVideo() : _closeViewfinder());
      return;
    }
    if (state != AppLifecycleState.resumed) return;
    unawaited(_sync.kick());
  }

  Future<void> _toggleRecord() async {
    if (_busy) return;
    _busy = true;
    try {
      if (!_recorder.isRecording) {
        if (!await _recorder.hasPermission()) {
          if (mounted) {
            ScaffoldMessenger.of(context).showSnackBar(
              const SnackBar(content: Text('需要麦克风权限,请到系统设置开启')),
            );
          }
          return;
        }
        await _recorder.start();
        _ticker = Timer.periodic(const Duration(seconds: 1), (_) {
          if (mounted) setState(() {});
        });
        if (mounted) setState(() {});
      } else {
        _ticker?.cancel();
        _ticker = null;
        // Only stops and saves the segments: quick.
        final rec = await _capture.stop();
        _cameraOpen = false;
        if (rec == null) {
          if (mounted) setState(() {});
          return;
        }
        // Joining starts behind the name prompt; the upload waits for the
        // name so the node files it under it.
        _sync.hold(rec.id);
        unawaited(_sync.run());
        if (mounted) setState(() {});
        unawaited(_nameAfterStop(rec));
      }
    } finally {
      _busy = false;
    }
  }

  /// Asks for the name of the meeting that just ended, then lets it upload.
  Future<void> _nameAfterStop(Recording rec) async {
    try {
      final title =
          mounted ? await _askTitle(rec.title, heading: '给这次录音起个名字') : null;
      if (title != null) await _store.rename(rec.id, title);
    } finally {
      _sync.release(rec.id);
    }
    if (mounted) setState(() {});
  }

  void _say(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  /// One camera action at a time, with the camera's failures in words.
  Future<void> _cameraAction(
      Future<void> Function() action, String failure) async {
    if (_busy) return;
    _busy = true;
    try {
      await action();
    } on CameraException catch (e) {
      _say(e.code.startsWith('CameraAccessDenied')
          ? '需要相机权限,请到系统设置开启'
          : '$failure(${e.description ?? e.code})');
    } catch (_) {
      _say(failure);
    } finally {
      _busy = false;
      if (mounted) setState(() {});
    }
  }

  /// 录像: hands the microphone to the camera; again to hand it back.
  Future<void> _toggleVideo() => _cameraAction(() async {
        if (_capture.isRecordingVideo) {
          await _capture.stopVideo();
        } else {
          await _capture.startVideo();
          _cameraOpen = true;
        }
      }, '录像没有成功,录音在继续');

  Future<void> _endVideo() => _cameraAction(() async {
        await _capture.stopVideo();
      }, '录像没能保存,录音在继续');

  /// 拍照: the first tap opens the viewfinder to aim; then each tap shoots.
  Future<void> _photo() => _cameraAction(() async {
        if (!_cameraOpen) {
          await _capture.openCamera();
          _cameraOpen = true;
          return;
        }
        await _capture.takePhoto();
        _say('已拍照,放进这次会议里了');
      }, '拍照没有成功,录音在继续');

  Future<void> _closeViewfinder() => _cameraAction(() async {
        await _capture.closeCamera();
        _cameraOpen = false;
      }, '相机没能关闭');

  Future<String?> _askTitle(String current, {required String heading}) {
    final controller = TextEditingController(text: current)
      ..selection = TextSelection(baseOffset: 0, extentOffset: current.length);
    return showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(heading),
        content: TextField(
          controller: controller,
          autofocus: true,
          decoration: const InputDecoration(hintText: '例如:周会、客户沟通'),
          onSubmitted: (v) => Navigator.of(ctx).pop(v),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(ctx).pop(),
              child: const Text('跳过')),
          FilledButton(
              onPressed: () => Navigator.of(ctx).pop(controller.text),
              child: const Text('保存')),
        ],
      ),
    ).then((v) {
      final t = v?.trim();
      return (t == null || t.isEmpty) ? null : t;
    });
  }

  Future<void> _rename(Recording r) async {
    final title = await _askTitle(r.title, heading: '重命名');
    if (title == null || title == r.title) return;
    await _store.rename(r.id, title);
    if (mounted) setState(() {});
    // Already on the node: rename the file there too, so the folder matches.
    final remoteId = r.remoteId;
    if (r.status == UploadStatus.uploaded && remoteId != null) {
      final ok = await _client?.renameRemote(remoteId, title) ?? false;
      if (!ok && mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
            const SnackBar(content: Text('手机上已改名;存储节点暂时连不上,节点上的文件名没有变')));
      }
    }
  }

  Future<void> _play(Recording r) async {
    // Toggle: tapping the currently-playing row stops it.
    if (_playingId == r.id) {
      await _audioPlayer.stop();
      setState(() => _playingId = null);
      return;
    }
    // A different track is playing — stop it first so the old row's icon
    // updates immediately before we load the new file.
    if (_playingId != null) {
      await _audioPlayer.stop();
      setState(() => _playingId = null);
    }
    if (r.freed) {
      // Only the node has it now: stream it from there.
      final client = _client;
      final remoteId = r.remoteId;
      if (client == null || remoteId == null) {
        _say('存储节点暂时连不上,这条录音手机上已清理');
        return;
      }
      final (url, headers) = await client.playbackSource(remoteId);
      try {
        await _audioPlayer.setUrl(url.toString(), headers: headers);
      } catch (_) {
        _say('存储节点暂时连不上,这条录音手机上已清理');
        return;
      }
    } else if (r.path.isEmpty) {
      // Not joined yet: play its segments back to back.
      final segments = [
        for (final s in r.segments)
          if (await File(s).exists()) s
      ];
      try {
        if (segments.isEmpty) throw StateError('no segments');
        await _audioPlayer.setAudioSource(ConcatenatingAudioSource(children: [
          for (final s in segments) AudioSource.file(s),
        ]));
      } catch (_) {
        _say('这条录音还在处理,暂时放不了,稍后再试');
        return;
      }
    } else {
      await _audioPlayer.setFilePath(r.path);
    }
    await _audioPlayer.play();
    setState(() {
      _playingId = r.id;
      _musicPlaying = false;
    });
  }

  Future<void> _pickMusic() async {
    final result = await FilePicker.platform.pickFiles(type: FileType.audio);
    final file = result?.files.single;
    final path = file?.path;
    if (file == null || path == null) return;
    setState(() {
      _musicPath = path;
      _musicName = file.name.isNotEmpty ? file.name : p.basename(path);
      _playingId = null;
      _musicPlaying = false;
    });
  }

  Future<void> _toggleMusic() async {
    if (_musicPath == null || _musicPath!.isEmpty) {
      await _pickMusic();
      if (_musicPath == null || _musicPath!.isEmpty) return;
    }
    if (_musicPlaying) {
      await _audioPlayer.pause();
      setState(() => _musicPlaying = false);
      return;
    }
    await _audioPlayer.stop();
    await _audioPlayer.setFilePath(_musicPath!);
    await _audioPlayer.play();
    setState(() {
      _playingId = null;
      _musicPlaying = true;
    });
  }

  /// Deletes the phone's copy. One the node does not fully hold is gone for
  /// good afterwards, so that asks first.
  Future<void> _delete(Recording r) async {
    if (!r.safeToFree) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: const Text('删除这条录音?'),
          content: Text(r.status != UploadStatus.uploaded
              ? '它还没有存到存储节点,删除后就找不回来了。'
              : '这次会议的视频或照片还没有确认存到存储节点,删除后可能找不回来。'),
          actions: [
            TextButton(
                onPressed: () => Navigator.of(ctx).pop(false),
                child: const Text('取消')),
            FilledButton(
                style: FilledButton.styleFrom(
                    backgroundColor: PbColors.coral,
                    foregroundColor: const Color(0xFF2B0B04)),
                onPressed: () => Navigator.of(ctx).pop(true),
                child: const Text('删除')),
          ],
        ),
      );
      if (ok != true) return;
    }
    if (_playingId == r.id) await _audioPlayer.stop();
    await _store.remove(r.id);
    // The meeting's audio — joined, or still its segments — and its videos
    // and photos with it.
    for (final path in {r.path, for (final i in r.items) i.path}) {
      try {
        if (path.isNotEmpty) await File(path).delete();
      } catch (_) {}
    }
    if (mounted) setState(() {});
  }

  /// 从手机清理: deletes the phone's files of a meeting the node holds; the
  /// meeting stays listed and plays from the node.
  Future<void> _free(Recording r) async {
    if (_playingId == r.id) {
      await _audioPlayer.stop();
      _playingId = null;
    }
    final bytes = await _cleanup.free(r);
    _say(bytes > 0 ? '已从手机清理,释放 ${formatBytes(bytes)}' : '存储节点还没确认收全,先不清理');
    if (mounted) setState(() {});
  }

  /// 清理全部已同步.
  Future<void> _freeAll() async {
    if (_playingId != null) {
      await _audioPlayer.stop();
      _playingId = null;
    }
    final bytes = await _cleanup.freeAll();
    _say('已清理手机上已同步的录音,释放 ${formatBytes(bytes)}');
    if (mounted) setState(() {});
  }

  Future<void> _setAutoFree(bool on) async {
    await RecordingCleanup.setAutoFree(on);
    setState(() => _autoFree = on);
    if (on) await _freeAll();
  }

  /// What sits right of a row's text: a spinner while it is being joined or
  /// uploaded. Failed uploads retry on their own, so there is no button.
  /// The chip under the title says the rest.
  Widget? _statusAction(Recording r) {
    if (_sync.activeId != r.id) return null;
    return const SizedBox(
      width: 44,
      height: 44,
      child: Center(
        child: SizedBox(
            width: 18,
            height: 18,
            child: CircularProgressIndicator(strokeWidth: 2)),
      ),
    );
  }

  /// Being sent to the node right now.
  bool _uploading(Recording r) =>
      _sync.activeId == r.id &&
      (r.status == UploadStatus.pending || r.status == UploadStatus.failed);

  @override
  void dispose() {
    _sync.removeListener(_onSyncChanged);
    _sync.dispose();
    WidgetsBinding.instance.removeObserver(this);
    LaunchActions.startRecording.removeListener(_startFromHome);
    _ticker?.cancel();
    unawaited(_capture.camera.close());
    _recorder.dispose();
    _playerStateSub?.cancel();
    _player?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final live = _recorder.current;
    final items = _store.all;
    return Scaffold(
      body: SafeArea(
        bottom: false,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const PbPhoneHeader(title: '音频'),
            Expanded(
              child: live != null && _cameraOpen
                  // The camera fills the page, its controls on the picture:
                  // nothing to scroll to while filming or aiming.
                  ? Padding(
                      // Clear of the floating tab bar.
                      padding: const EdgeInsets.fromLTRB(16, 10, 16, 118),
                      child: _Viewfinder(
                        preview: _capture.camera.preview(),
                        status: _capture.isRecordingVideo
                            ? '录像 ${formatRecordingDuration(DateTime.now().difference(_capture.videoStartedAt!).inMilliseconds)}'
                                ' · 会议 ${formatRecordingDuration(_recorder.elapsed.inMilliseconds)}'
                            : '录音中 ${formatRecordingDuration(_recorder.elapsed.inMilliseconds)}',
                        recordingVideo: _capture.isRecordingVideo,
                        controls: _CaptureControls(
                          recordingVideo: _capture.isRecordingVideo,
                          onVideo: _toggleVideo,
                          onPhoto: _photo,
                        ),
                        onStopMeeting: _toggleRecord,
                        onClose:
                            _capture.isRecordingVideo ? null : _closeViewfinder,
                      ),
                    )
                  : CustomScrollView(
                      slivers: [
                        SliverPadding(
                          padding: const EdgeInsets.fromLTRB(16, 10, 16, 0),
                          sliver: SliverList.list(
                            children: [
                              _MeetingCard(
                                title: live == null
                                    ? '会议录音'
                                    : _capture.isRecordingVideo
                                        ? '录像中'
                                        : '录音中',
                                subtitle: live == null
                                    ? '默认只录音;录音时可以随时录像、拍照'
                                    : _capture.isRecordingVideo
                                        ? '视频自带声音;停止录像后接着录音'
                                        : _recorder.problem ??
                                            '锁屏、切到别的 App 都会继续录',
                                alert:
                                    live != null && _recorder.problem != null,
                                elapsed: formatRecordingDuration(live != null
                                    ? _recorder.elapsed.inMilliseconds
                                    : 0),
                                recording: live != null,
                                buttonLabel: live != null ? '停止' : '录音',
                                onToggle: _toggleRecord,
                                controls: live == null
                                    ? null
                                    : _CaptureControls(
                                        recordingVideo:
                                            _capture.isRecordingVideo,
                                        onVideo: _toggleVideo,
                                        onPhoto: _photo,
                                      ),
                                timeline:
                                    live == null || live.visualItems.isEmpty
                                        ? null
                                        : _CaptureTimeline(meeting: live),
                              ),
                              const SizedBox(height: 12),
                              _MusicRow(
                                subtitle: _musicName ?? '选择本地音频文件播放',
                                playing: _musicPlaying,
                                onPick: _pickMusic,
                                onToggle: _toggleMusic,
                              ),
                            ],
                          ),
                        ),
                        SliverToBoxAdapter(
                          child: Padding(
                            padding: const EdgeInsets.fromLTRB(20, 20, 8, 10),
                            child: Row(
                              children: [
                                const Expanded(
                                  child: Text(
                                    '录音',
                                    style: TextStyle(
                                      color: PbColors.text,
                                      fontSize: 17,
                                      height: 24 / 17,
                                      fontWeight: FontWeight.w700,
                                    ),
                                  ),
                                ),
                                if (items.isNotEmpty)
                                  Text('${items.length} 段',
                                      style:
                                          pbPhoneMono(color: PbColors.text3)),
                                PopupMenuButton<String>(
                                  tooltip: '录音设置',
                                  icon: const Icon(Icons.tune_rounded,
                                      color: PbColors.text2, size: 20),
                                  onSelected: (v) {
                                    if (v == 'auto') _setAutoFree(!_autoFree);
                                  },
                                  itemBuilder: (_) => [
                                    CheckedPopupMenuItem(
                                      value: 'auto',
                                      checked: _autoFree,
                                      child: const Text('同步完自动清理手机上的文件'),
                                    ),
                                  ],
                                ),
                              ],
                            ),
                          ),
                        ),
                        if (_cleanup.freeable() case (final list, final bytes)
                            when list.isNotEmpty)
                          SliverToBoxAdapter(
                            child: Padding(
                              padding: const EdgeInsets.fromLTRB(16, 0, 16, 10),
                              child: _FreeSpaceBar(
                                text: '${list.length} 条已同步,手机上还占 '
                                    '${formatBytes(bytes)}',
                                onFree: _freeAll,
                              ),
                            ),
                          ),
                        if (items.isEmpty)
                          const SliverToBoxAdapter(
                            child: Padding(
                              padding: EdgeInsets.fromLTRB(16, 28, 16, 0),
                              child: Center(
                                child: Text(
                                  '还没有录音',
                                  style: TextStyle(
                                      color: PbColors.text2, fontSize: 14),
                                ),
                              ),
                            ),
                          )
                        else
                          SliverPadding(
                            padding: const EdgeInsets.symmetric(horizontal: 16),
                            sliver: SliverList.separated(
                              itemCount: items.length,
                              separatorBuilder: (_, __) =>
                                  const SizedBox(height: 8),
                              itemBuilder: (_, i) {
                                final r = items[i];
                                final isLive = live?.id == r.id;
                                return _RecordingRow(
                                  title: r.title,
                                  detail: [
                                    _recordedAtLabel(r),
                                    if (r.status != UploadStatus.recording)
                                      formatRecordingDuration(
                                          _shownDurationMs(r)),
                                    if (meetingSummaryLabel(r) case final s?) s,
                                    if (r.recovered) '已恢复',
                                  ].join(' · '),
                                  status: recordingStatusLabel(r,
                                      live: isLive, uploading: _uploading(r)),
                                  tone: _tone(r, live: isLive),
                                  playing: _playingId == r.id,
                                  onPlay: isLive ? null : () => _play(r),
                                  action: _statusAction(r),
                                  menu: isLive
                                      ? null
                                      : PopupMenuButton<String>(
                                          icon: const Icon(Icons.more_horiz,
                                              color: PbColors.text2),
                                          onSelected: (v) {
                                            if (v == 'rename') _rename(r);
                                            if (v == 'free') _free(r);
                                            if (v == 'delete') _delete(r);
                                          },
                                          itemBuilder: (_) => [
                                            const PopupMenuItem(
                                                value: 'rename',
                                                child: Text('重命名')),
                                            if (r.safeToFree && !r.freed)
                                              const PopupMenuItem(
                                                  value: 'free',
                                                  child: Text('从手机清理(已同步)')),
                                            PopupMenuItem(
                                                value: 'delete',
                                                child: Text(r.freed
                                                    ? '从列表移除'
                                                    : '删除手机上的录音')),
                                          ],
                                        ),
                                );
                              },
                            ),
                          ),
                        // Clear of the floating tab bar.
                        const SliverToBoxAdapter(child: SizedBox(height: 118)),
                      ],
                    ),
            ),
          ],
        ),
      ),
    );
  }

  static _ChipTone _tone(Recording r, {required bool live}) {
    switch (r.status) {
      case UploadStatus.uploaded:
        return _ChipTone.done;
      case UploadStatus.processing:
      case UploadStatus.pending:
      // Retried on its own: waiting, not an error to act on.
      case UploadStatus.failed:
        return _ChipTone.waiting;
      case UploadStatus.recording:
        return live ? _ChipTone.live : _ChipTone.waiting;
    }
  }
}

enum _ChipTone { done, waiting, failed, live }

/// 会议录音 (PhoneAudio board): title and hint, the running time in big mono,
/// a strip of level bars and the round amber record button.
class _MeetingCard extends StatelessWidget {
  const _MeetingCard({
    required this.title,
    required this.subtitle,
    required this.elapsed,
    required this.recording,
    required this.buttonLabel,
    required this.onToggle,
    this.alert = false,
    this.controls,
    this.timeline,
  });

  final String title;
  final String subtitle;

  /// The subtitle says something is wrong with the recording.
  final bool alert;
  final String elapsed;
  final bool recording;
  final String buttonLabel;
  final VoidCallback onToggle;

  /// 录像 and 拍照 on either side of the record button, while recording.
  final _CaptureControls? controls;

  /// What the meeting has captured so far, under the button.
  final Widget? timeline;

  @override
  Widget build(BuildContext context) {
    final radius = BorderRadius.circular(26);
    return Container(
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: radius,
        border: Border.all(color: PbColors.amberTintBorder),
      ),
      child: DecoratedBox(
        // radial-gradient(90% 70% at 50% 100%): amber rising from the
        // bottom edge, under the button.
        decoration: BoxDecoration(
          borderRadius: radius,
          gradient: RadialGradient(
            center: Alignment.bottomCenter,
            radius: 0.9,
            colors: [
              PbColors.amber.withValues(alpha: 0.18),
              PbColors.amber.withValues(alpha: 0),
            ],
            stops: const [0, 0.7],
          ),
        ),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(20, 20, 20, 22),
          child: Column(
            children: [
              Align(
                alignment: Alignment.centerLeft,
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      title,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 16,
                        height: 22 / 16,
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                    const SizedBox(height: 3),
                    Text(
                      subtitle,
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        color: alert ? PbColors.coral : PbColors.text2,
                        fontSize: 12.5,
                        height: 18 / 12.5,
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 18),
              Text(
                elapsed,
                style: pbPhoneMono(
                  size: 44,
                  height: 52 / 44,
                  color: PbColors.text,
                  weight: FontWeight.w500,
                ),
              ),
              const SizedBox(height: 16),
              _LevelBars(lit: recording),
              const SizedBox(height: 20),
              Row(
                mainAxisAlignment: MainAxisAlignment.center,
                children: [
                  if (controls case final c?) ...[
                    c.videoButton(),
                    const SizedBox(width: 28),
                  ],
                  Semantics(
                    button: true,
                    label: buttonLabel,
                    excludeSemantics: true,
                    child: _RecordButton(recording: recording, onTap: onToggle),
                  ),
                  if (controls case final c?) ...[
                    const SizedBox(width: 28),
                    c.photoButton(),
                  ],
                ],
              ),
              if (timeline case final t?) ...[
                const SizedBox(height: 18),
                t,
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// The board's strip of 48 thin bars: low and grey at rest, amber while a
/// meeting records.
class _LevelBars extends StatelessWidget {
  const _LevelBars({required this.lit});

  final bool lit;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      height: 56,
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          for (var i = 0; i < 48; i++) ...[
            if (i > 0) const SizedBox(width: 3),
            Container(
              width: 3,
              height: lit
                  ? 6 + 46 * (math.sin(i * 0.7) * math.sin(i * 0.23)).abs()
                  : 4 + 6 * math.sin(i * 0.9).abs(),
              decoration: BoxDecoration(
                color:
                    lit ? PbColors.amber : Colors.white.withValues(alpha: 0.24),
                borderRadius: BorderRadius.circular(2),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class _RecordButton extends StatelessWidget {
  const _RecordButton({required this.recording, required this.onTap});

  final bool recording;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        boxShadow: [
          // An 8 pt amber ring, then a soft glow below.
          BoxShadow(
            color: PbColors.amber.withValues(alpha: 0.14),
            spreadRadius: 8,
          ),
          BoxShadow(
            color: PbColors.amber.withValues(alpha: 0.35),
            blurRadius: 30,
            offset: const Offset(0, 10),
          ),
        ],
      ),
      child: Material(
        color: PbColors.amber,
        shape: const CircleBorder(),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          child: SizedBox.square(
            dimension: 76,
            child: Center(
              child: recording
                  ? Container(
                      width: 20,
                      height: 20,
                      decoration: BoxDecoration(
                        color: PbColors.onAmber,
                        borderRadius: BorderRadius.circular(5),
                      ),
                    )
                  : const PbGlyph(PbGlyphShape.mic,
                      size: 30, color: PbColors.onAmber, strokeWidth: 2),
            ),
          ),
        ),
      ),
    );
  }
}

/// 音乐: a local audio file, with 选择 and a round play button.
class _MusicRow extends StatelessWidget {
  const _MusicRow({
    required this.subtitle,
    required this.playing,
    required this.onPick,
    required this.onToggle,
  });

  final String subtitle;
  final bool playing;
  final VoidCallback onPick;
  final VoidCallback onToggle;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        children: [
          Container(
            width: 44,
            height: 44,
            decoration: BoxDecoration(
              color: PbColors.surface2,
              borderRadius: BorderRadius.circular(14),
            ),
            child: const Icon(Icons.music_note_rounded,
                color: PbColors.text, size: 22),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const Text(
                  '音乐',
                  style: TextStyle(
                    color: PbColors.text,
                    fontSize: 15,
                    height: 21 / 15,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  subtitle,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    color: PbColors.text2,
                    fontSize: 12.5,
                    height: 18 / 12.5,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          OutlinedButton(
            onPressed: onPick,
            style: OutlinedButton.styleFrom(
              padding: const EdgeInsets.symmetric(horizontal: 16),
              minimumSize: const Size(0, 44),
            ),
            child: const Text('选择'),
          ),
          const SizedBox(width: 8),
          Semantics(
            button: true,
            label: playing ? '暂停' : '播放',
            excludeSemantics: true,
            child: PbCircleButton(
              icon: Icon(
                  playing ? Icons.pause_rounded : Icons.play_arrow_rounded),
              iconSize: 22,
              background: PbColors.surface2,
              border: null,
              onTap: onToggle,
            ),
          ),
        ],
      ),
    );
  }
}

/// One recording: play button, title, mono time · length, its state as a
/// chip, then retry and the menu.
class _RecordingRow extends StatelessWidget {
  const _RecordingRow({
    required this.title,
    required this.detail,
    required this.status,
    required this.tone,
    required this.playing,
    required this.onPlay,
    required this.action,
    required this.menu,
  });

  final String title;
  final String detail;
  final String status;
  final _ChipTone tone;
  final bool playing;
  final VoidCallback? onPlay;
  final Widget? action;
  final Widget? menu;

  @override
  Widget build(BuildContext context) {
    final (color, icon) = switch (tone) {
      _ChipTone.done => (PbColors.green, Icons.check_rounded),
      _ChipTone.waiting => (PbColors.cyan, Icons.arrow_upward_rounded),
      _ChipTone.failed => (PbColors.coral, Icons.error_outline_rounded),
      _ChipTone.live => (PbColors.coral, null),
    };
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 12, 6, 12),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        children: [
          PbCircleButton(
            icon:
                Icon(playing ? Icons.pause_rounded : Icons.play_arrow_rounded),
            iconSize: 22,
            background: PbColors.surface2,
            foreground: onPlay == null ? PbColors.text3 : PbColors.text,
            border: null,
            onTap: onPlay,
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 15,
                    height: 21 / 15,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  detail,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: pbPhoneMono(height: 18 / 12),
                ),
                const SizedBox(height: 6),
                PbChip(
                  label: status,
                  color: color,
                  icon: icon,
                  dot: tone == _ChipTone.live,
                  glow: tone == _ChipTone.live,
                  height: 22,
                ),
              ],
            ),
          ),
          if (action != null) action!,
          if (menu != null) menu!,
        ],
      ),
    );
  }
}

/// 清理全部已同步: how much space synced meetings still take on the phone,
/// with the button that frees it.
class _FreeSpaceBar extends StatelessWidget {
  const _FreeSpaceBar({required this.text, required this.onFree});

  final String text;
  final VoidCallback onFree;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 8, 8, 8),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        children: [
          const Icon(Icons.cleaning_services_rounded,
              color: PbColors.green, size: 20),
          const SizedBox(width: 10),
          Expanded(
            child: Text(text,
                style: const TextStyle(color: PbColors.text2, fontSize: 13)),
          ),
          TextButton(onPressed: onFree, child: const Text('全部清理')),
        ],
      ),
    );
  }
}

/// 录像 and 拍照: the round buttons beside the record button while a meeting
/// records.
class _CaptureControls {
  const _CaptureControls({
    required this.recordingVideo,
    required this.onVideo,
    required this.onPhoto,
  });

  final bool recordingVideo;
  final VoidCallback onVideo;
  final VoidCallback onPhoto;

  Widget videoButton() => _SideButton(
        icon: recordingVideo ? Icons.stop_rounded : Icons.videocam_rounded,
        label: recordingVideo ? '停止录像' : '录像',
        color: recordingVideo ? PbColors.coral : PbColors.text,
        onTap: onVideo,
      );

  Widget photoButton() => _SideButton(
        icon: Icons.photo_camera_rounded,
        label: '拍照',
        color: PbColors.text,
        onTap: onPhoto,
      );
}

class _SideButton extends StatelessWidget {
  const _SideButton({
    required this.icon,
    required this.label,
    required this.color,
    required this.onTap,
  });

  final IconData icon;
  final String label;
  final Color color;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return Semantics(
      button: true,
      label: label,
      excludeSemantics: true,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Material(
            color: PbColors.surface2,
            shape: const CircleBorder(),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              onTap: onTap,
              child: SizedBox.square(
                dimension: 52,
                child: Icon(icon, color: color, size: 24),
              ),
            ),
          ),
          const SizedBox(height: 6),
          Text(label,
              style: const TextStyle(color: PbColors.text2, fontSize: 12)),
        ],
      ),
    );
  }
}

/// The camera filling the page while a meeting films or aims a photo, with
/// everything needed on the picture itself: the running times at the top,
/// and 录像 / stop the meeting / 拍照 along the bottom, as a camera app has
/// them.
class _Viewfinder extends StatelessWidget {
  const _Viewfinder({
    required this.preview,
    required this.status,
    required this.recordingVideo,
    required this.controls,
    required this.onStopMeeting,
    required this.onClose,
  });

  final Widget preview;

  /// "录像 0:12 · 会议 15:30" or "录音中 15:30".
  final String status;
  final bool recordingVideo;
  final _CaptureControls controls;
  final VoidCallback onStopMeeting;

  /// 收起相机, back to the page; null while a video records (stop it first).
  final VoidCallback? onClose;

  @override
  Widget build(BuildContext context) {
    final close = onClose;
    return ClipRRect(
      borderRadius: BorderRadius.circular(PbRadii.card),
      child: Stack(
        fit: StackFit.expand,
        children: [
          ColoredBox(color: Colors.black, child: Center(child: preview)),
          Positioned(
            left: 12,
            top: 12,
            child: PbChip(
              label: status,
              color: recordingVideo ? PbColors.coral : PbColors.amber,
              dot: true,
              glow: true,
              height: 24,
            ),
          ),
          if (close != null)
            Positioned(
              right: 4,
              top: 4,
              child: IconButton(
                tooltip: '收起相机',
                icon: const Icon(Icons.close_rounded, color: Colors.white),
                onPressed: close,
              ),
            ),
          Positioned(
            left: 0,
            right: 0,
            bottom: 0,
            child: DecoratedBox(
              // Darkens the bottom of the picture so the buttons read on it.
              decoration: BoxDecoration(
                gradient: LinearGradient(
                  begin: Alignment.topCenter,
                  end: Alignment.bottomCenter,
                  colors: [
                    Colors.black.withValues(alpha: 0),
                    Colors.black.withValues(alpha: 0.55),
                  ],
                ),
              ),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(12, 28, 12, 16),
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.spaceEvenly,
                  children: [
                    controls.videoButton(),
                    Semantics(
                      button: true,
                      label: '停止会议',
                      excludeSemantics: true,
                      child:
                          _RecordButton(recording: true, onTap: onStopMeeting),
                    ),
                    controls.photoButton(),
                  ],
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// What a meeting has captured so far, in order: "14:46 视频 0:30",
/// "14:47 照片".
class _CaptureTimeline extends StatelessWidget {
  const _CaptureTimeline({required this.meeting});

  final Recording meeting;

  @override
  Widget build(BuildContext context) {
    final offset = Duration(minutes: meeting.tzOffsetMin);
    return Align(
      alignment: Alignment.centerLeft,
      child: Wrap(
        spacing: 6,
        runSpacing: 6,
        children: [
          for (final i in meeting.visualItems)
            PbChip(
              label: [
                DateFormat('HH:mm').format(i.startedAt.toUtc().add(offset)),
                if (i.kind == CaptureKind.video)
                  '视频 ${formatRecordingDuration(i.durationMs)}'
                else
                  '照片',
              ].join(' '),
              color: PbColors.cyan,
              icon: i.kind == CaptureKind.video
                  ? Icons.videocam_rounded
                  : Icons.photo_camera_rounded,
              height: 22,
            ),
        ],
      ),
    );
  }
}
