import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';

import '../models/recording.dart';
import 'app_logger.dart';
import 'audio_recorder_service.dart';
import 'file_hash.dart';
import 'recording_keep_alive.dart';
import 'recording_merger.dart';
import 'recording_store.dart';

export 'audio_recorder_service.dart' show RecorderBackend, RecordBackend;

/// Records a meeting in short segments so a crash can't take the whole thing.
///
/// An m4a file is only readable once the recorder writes its index at the
/// end. If the app dies mid-meeting — a crash, iOS reclaiming memory, the
/// battery — a single long file is lost entirely. Here each segment is closed
/// every few minutes, the list of segments is saved as it grows, and on stop
/// (or on the next launch after a crash) the segments are joined into one
/// file. The most a crash costs is the segment in progress.
///
/// Each roll is written to the 运行日志 with the size of the segment it
/// closed. A roll that fails never ends the meeting: the segment in progress
/// keeps recording and the roll is tried again.
class SegmentedRecorder {
  SegmentedRecorder({
    required this.backend,
    required this.merger,
    required this.store,
    RecordingKeepAlive? keepAlive,
    Future<Directory> Function()? root,
    this.segmentLength = const Duration(minutes: 5),
    this.retryDelay = const Duration(seconds: 15),
    DateTime Function()? now,
  })  : keepAlive = keepAlive ?? RecordingKeepAlive.forPlatform(),
        _root = root ?? getApplicationDocumentsDirectory,
        _now = now ?? DateTime.now;

  final RecorderBackend backend;
  final SegmentMerger merger;
  final RecordingStore store;
  final RecordingKeepAlive keepAlive;
  final Duration segmentLength;

  /// How soon a roll that failed is tried again; longer after each failure,
  /// up to [segmentLength].
  final Duration retryDelay;
  final Future<Directory> Function() _root;
  final DateTime Function() _now;

  Recording? _session;
  Timer? _timer;
  bool _paused = false;
  int _rollFailures = 0;
  String? _problem;

  /// Serialises segment rolls with stop: the timer can fire while stop runs.
  Future<void> _busy = Future.value();

  bool get isRecording => _session != null;
  Recording? get current => _session;

  /// The microphone is handed to the camera for a video.
  bool get isAudioPaused => _paused;

  /// What is wrong with the recording in progress, in words; null when
  /// nothing is. Set while the next segment won't start.
  String? get problem => _problem;

  Duration get elapsed => _session == null
      ? Duration.zero
      : _now().toUtc().difference(_session!.createdAt);

  Future<Directory> _recordingsDir() async {
    final dir = Directory(p.join((await _root()).path, 'recordings'));
    await dir.create(recursive: true);
    return dir;
  }

  Future<Directory> _segmentDir(String id) async =>
      Directory(p.join((await _recordingsDir()).path, id));

  String _segmentPath(Directory dir, int n) =>
      p.join(dir.path, 'seg-${n.toString().padLeft(3, '0')}.m4a');

  /// Where a meeting's videos and photos are kept: beside its segments but
  /// not among them, so joining the audio leaves them alone.
  Future<Directory> mediaDir(String id) async {
    final dir = Directory(p.join((await _recordingsDir()).path, '$id-media'));
    await dir.create(recursive: true);
    return dir;
  }

  Future<bool> hasPermission() => backend.hasPermission();

  Future<Recording> start() async {
    if (_session != null) return _session!;
    final started = _now();
    final id = 'rec-${started.toUtc().millisecondsSinceEpoch}';
    final dir = await _segmentDir(id);
    await dir.create(recursive: true);
    final first = _segmentPath(dir, 0);

    // Before the microphone opens: Android refuses a microphone foreground
    // service started from the background, so it has to start now.
    await keepAlive.begin();
    try {
      await backend.start(first);
    } catch (e) {
      appLog('recorder', '录音没能开始: $e');
      await keepAlive.end();
      rethrow;
    }
    final session = Recording(
      id: id,
      filename: '',
      path: '',
      durationMs: 0,
      createdAt: started.toUtc(),
      status: UploadStatus.recording,
      checksum: '',
      items: [_audioItem(0, first, started)],
      tzOffsetMin: started.timeZoneOffset.inMinutes,
    );
    _session = session;
    _rollFailures = 0;
    _problem = null;
    await store.upsert(session);
    appLog('recorder', '开始录音 $id');
    _scheduleRoll(segmentLength);
    return session;
  }

  /// Rolls to the next segment after [after]. One timer at a time, set again
  /// after each roll: a failed roll is retried sooner than the next is due.
  void _scheduleRoll(Duration after) {
    _timer?.cancel();
    _timer = Timer(after, () {
      unawaited(rollSegment().catchError((Object e) {
        appLog('recorder', '分段出错: $e');
        _scheduleRoll(_retryAfter());
        return false;
      }));
    });
  }

  Duration _retryAfter() {
    final d = retryDelay * (_rollFailures < 1 ? 1 : _rollFailures);
    return d < segmentLength ? d : segmentLength;
  }

  /// Closes the current segment and opens the next. When the next won't
  /// start, the current one keeps recording, the roll is tried again soon
  /// and [problem] says so; false then.
  @visibleForTesting
  Future<bool> rollSegment() => _serial(() async {
        final session = _session;
        if (session == null || _paused) return false;
        final dir = await _segmentDir(session.id);
        final n = session.segments.length;
        final next = _segmentPath(dir, n);
        final at = _now();
        try {
          await backend.roll(next);
        } catch (e) {
          _rollFailures++;
          _problem = '下一段没能开始,这一段继续录(已重试 $_rollFailures 次)';
          appLog('recorder',
              '${Recording.audioItemId(n)} 没能开始(第 $_rollFailures 次),上一段继续录: $e');
          _scheduleRoll(_retryAfter());
          return false;
        }
        final closed = _closeAudio(session, at);
        final updated =
            closed.copyWith(items: [...closed.items, _audioItem(n, next, at)]);
        _session = updated;
        await store.upsert(updated);
        await _noteClosed(closed);
        if (_rollFailures > 0) {
          appLog('recorder',
              '${Recording.audioItemId(n)} 重试 $_rollFailures 次后开始了');
        }
        _rollFailures = 0;
        _problem = null;
        _scheduleRoll(segmentLength);
        return true;
      });

  /// Logs how much the segment [session] last closed holds. Minutes of
  /// segment with next to nothing in the file mean the microphone wasn't
  /// recording: at 64 kbps a second is about 8 KB.
  Future<void> _noteClosed(Recording session) async {
    final at = session.items.lastIndexWhere((i) => i.kind == CaptureKind.audio);
    if (at < 0) return;
    final i = session.items[at];
    final f = File(i.path);
    final bytes = await f.exists() ? await f.length() : 0;
    final empty = i.durationMs >= 20000 && bytes < i.durationMs;
    appLog(
        'recorder',
        '${i.id} 结束: ${(i.durationMs / 1000).round()} 秒, '
            '${(bytes / 1024).round()} KB'
            '${empty ? ',几乎没有声音数据,麦克风可能没在录' : ''}');
  }

  /// Starts the next audio segment of [session] and makes it current.
  Future<void> _openSegment(Recording session) async {
    final dir = await _segmentDir(session.id);
    final n = session.segments.length;
    final next = _segmentPath(dir, n);
    final at = _now();
    await backend.start(next);
    final updated =
        session.copyWith(items: [...session.items, _audioItem(n, next, at)]);
    _session = updated;
    await store.upsert(updated);
  }

  CaptureItem _audioItem(int n, String path, DateTime startedAt) => CaptureItem(
        id: Recording.audioItemId(n),
        kind: CaptureKind.audio,
        path: path,
        startedAt: startedAt.toUtc(),
      );

  /// [session] with its open audio segment given its length, ending [at].
  static Recording _closeAudio(Recording session, DateTime at) {
    final items = [...session.items];
    final i = items.lastIndexWhere((i) => i.kind == CaptureKind.audio);
    if (i >= 0 && items[i].durationMs == 0) {
      final ms = at.toUtc().difference(items[i].startedAt).inMilliseconds;
      items[i] = items[i].copyWith(durationMs: ms < 0 ? 0 : ms);
    }
    return session.copyWith(items: items);
  }

  /// Hands the microphone over for a video: the current segment is closed
  /// and no new one opens until [resumeAudio].
  Future<void> pauseAudio() => _serial(() async {
        final session = _session;
        if (session == null || _paused) return;
        _timer?.cancel();
        _timer = null;
        await backend.stop();
        _paused = true;
        _rollFailures = 0;
        _problem = null;
        _session = _closeAudio(session, _now());
        await store.upsert(_session!);
        await _noteClosed(_session!);
      });

  /// Takes the microphone back after a video, in a new segment.
  Future<void> resumeAudio() => _serial(() async {
        final session = _session;
        if (session == null || !_paused) return;
        try {
          await _openSegment(session);
        } catch (e) {
          appLog('recorder', '录像后没能接着录音: $e');
          rethrow;
        }
        _paused = false;
        _scheduleRoll(segmentLength);
      });

  /// Adds a video or photo taken during the meeting. Saved at once, like a
  /// segment: a crash after this keeps it with the meeting.
  Future<void> addItem(CaptureItem item) => _serial(() async {
        final session = _session;
        if (session == null) return;
        final updated = session.copyWith(items: [...session.items, item]);
        _session = updated;
        await store.upsert(updated);
      });

  /// Stops and saves the meeting as it stands: its segments, marked
  /// [UploadStatus.processing]. Nothing slow happens here — joining the
  /// segments and the checksum are [finishOne]'s, run in the background —
  /// so the person can name the meeting the moment it ends. Null when
  /// nothing was recording.
  Future<Recording?> stop() {
    _timer?.cancel();
    _timer = null;
    return _serial(() async {
      // A roll queued ahead of this one may have set the timer again.
      _timer?.cancel();
      _timer = null;
      final session = _session;
      if (session == null) return null;
      try {
        if (!_paused) await backend.stop();
      } finally {
        await keepAlive.end();
      }
      final closed = _closeAudio(session, _now());
      if (!_paused) await _noteClosed(closed);
      _paused = false;
      _rollFailures = 0;
      _problem = null;
      _session = null;
      appLog('recorder', '停止录音 ${session.id},共 ${closed.segments.length} 段');
      // The title may have changed while recording (it can't from the UI
      // today, but the store is the truth): keep what it holds.
      final latest = store.byId(session.id);
      final saved = closed.copyWith(
          status: UploadStatus.processing, title: latest?.title);
      await store.upsert(saved);
      return saved;
    });
  }

  /// A meeting that is not recording now but still has to be joined: one
  /// just stopped ([UploadStatus.processing]), or one the app died in or
  /// whose join failed ([UploadStatus.recording]).
  bool needsFinishing(Recording r) =>
      _session?.id != r.id &&
      (r.status == UploadStatus.processing ||
          r.status == UploadStatus.recording);

  /// Joins every meeting [needsFinishing] says is waiting. The app runs
  /// these one at a time through RecordingSync; this is the same, in one go.
  Future<List<Recording>> recoverInterrupted() async {
    final out = <Recording>[];
    for (final r in store.all) {
      if (!needsFinishing(r)) continue;
      final done = await finishOne(r);
      if (done != null) out.add(done);
    }
    return out;
  }

  /// Joins one stopped or interrupted meeting's segments into one file and
  /// checksums it, which makes it [UploadStatus.pending]. Null when there
  /// was nothing to join or joining failed; a failed join keeps the
  /// segments for another try.
  Future<Recording?> finishOne(Recording r) async {
    if (!needsFinishing(r)) return null;
    final present = [
      for (final i in r.items)
        if (await File(i.path).exists()) i
    ];
    if (!present.any((i) => i.kind == CaptureKind.audio)) {
      // Nothing left to join. Keep a meeting that still has its videos or
      // photos, minus what is gone; one with nothing at all is gone.
      if (present.isEmpty) {
        await store.remove(r.id);
      } else if (present.length != r.items.length) {
        await store.upsert(r.copyWith(items: present));
      }
      return null;
    }
    // A meeting the app died in was never stopped: it was recovered. One
    // stopped normally is [UploadStatus.processing].
    return _finish(r.copyWith(items: present),
        recovered: r.status == UploadStatus.recording || r.recovered);
  }

  Future<Recording?> _finish(Recording session,
      {required bool recovered}) async {
    final outPath = p.join((await _recordingsDir()).path, '${session.id}.m4a');
    final result = await merger.merge(session.segments, outPath);
    if (!result.ok) {
      appLog('recorder', '${session.id} 合并没有成功,片段留着,稍后再试');
      return null;
    }
    final checksum = await sha256OfFile(outPath);
    // Read the store again: while the join ran the meeting may have been
    // renamed (keep the name) or deleted (then drop what was joined).
    final latest = store.byId(session.id);
    final dir = await _segmentDir(session.id);
    if (latest == null) {
      try {
        await File(outPath).delete();
      } catch (_) {}
      if (await dir.exists()) await dir.delete(recursive: true);
      return null;
    }
    final done = session.copyWith(
      status: UploadStatus.pending,
      path: outPath,
      filename: p.basename(outPath),
      durationMs: result.durationMs,
      checksum: checksum,
      title: latest.title,
      items: stretches(session.items, outPath),
      recovered: recovered,
    );
    await store.upsert(done);
    if (await dir.exists()) await dir.delete(recursive: true);
    return done;
  }

  /// Once the segments are joined into [path], the audio items become one per
  /// stretch of unbroken audio — a video ends a stretch, a photo does not —
  /// which is how the node lays the meeting out. A stretch's length is its
  /// segments' together; 0 (unknown) if any of theirs is, as after a crash.
  @visibleForTesting
  static List<CaptureItem> stretches(List<CaptureItem> items, String path) {
    final out = <CaptureItem>[];
    CaptureItem? run;
    var unknown = false;
    void flush() {
      final r = run;
      if (r != null) out.add(unknown ? r.copyWith(durationMs: 0) : r);
      run = null;
      unknown = false;
    }

    for (final i in items) {
      switch (i.kind) {
        case CaptureKind.audio:
          final r = run;
          run = r == null
              ? i.copyWith(path: path)
              : r.copyWith(durationMs: r.durationMs + i.durationMs);
          unknown = unknown || i.durationMs == 0;
        case CaptureKind.video:
          flush();
          out.add(i);
        case CaptureKind.photo:
          out.add(i);
      }
    }
    flush();
    // A photo is added before the stretch it falls in is complete; put it
    // back after it. Items that began together keep their order.
    final indexed = out.indexed.toList()
      ..sort((a, b) {
        final c = a.$2.startedAt.compareTo(b.$2.startedAt);
        return c != 0 ? c : a.$1.compareTo(b.$1);
      });
    return [for (final e in indexed) e.$2];
  }

  Future<T> _serial<T>(Future<T> Function() task) {
    final next = _busy.then((_) => task());
    _busy = next.then((_) {}, onError: (_) {});
    return next;
  }

  Future<void> dispose() async {
    _timer?.cancel();
    await backend.dispose();
  }
}
