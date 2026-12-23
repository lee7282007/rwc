import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart';

import '../models/recording.dart';
import 'app_logger.dart';
import 'recording_store.dart';
import 'recording_uploader.dart';
import 'segmented_recorder.dart';

/// How long to wait before trying a failed upload (or join) again: the n-th
/// failure waits the n-th entry, and the last entry after that.
const List<Duration> defaultRetryDelays = [
  Duration(seconds: 5),
  Duration(seconds: 15),
  Duration(seconds: 30),
  Duration(minutes: 1),
  Duration(minutes: 2),
  Duration(minutes: 5),
];

/// The slow half of a meeting, done in the background: joining its segments
/// and checksumming the file (SegmentedRecorder.finishOne), then uploading it
/// in resumable chunks (RecordingUploader).
///
/// The person never waits on any of it, and never has to press retry: a
/// failure is tried again after a growing wait ([retryDelays]), at once when
/// the app comes back to the foreground ([kick]), and at once when the node
/// answers again after it could not be reached (the probe given to
/// [attach]). Each try continues from the bytes the node already holds —
/// the node keeps a partial upload under the phone's device id and the
/// file's checksum.
///
/// One recording at a time; overlapping [run] calls share one pass, and a
/// call during a pass makes another pass follow it.
class RecordingSync extends ChangeNotifier {
  RecordingSync({
    required this.store,
    required this.recorder,
    this.retryDelays = defaultRetryDelays,
    this.probeInterval = const Duration(seconds: 20),
    DateTime Function()? now,
  }) : _now = now ?? DateTime.now;

  final RecordingStore store;
  final SegmentedRecorder recorder;
  final List<Duration> retryDelays;

  /// While the node can't be reached, how often to ask whether it can again.
  final Duration probeInterval;
  final DateTime Function() _now;

  RecordingUploader? _uploader;
  Future<bool> Function()? _probe;
  Future<void> Function(Recording r)? _renameRemote;
  Future<void> Function(Recording r)? _onUploaded;

  /// Recordings not to upload yet: the one being named right after it
  /// stopped, so the node files it under its name.
  final Set<String> _held = {};
  final Map<String, int> _failures = {};
  final Map<String, DateTime> _retryAt = {};
  String? _active;
  bool _offline = false;

  Timer? _retryTimer;
  Timer? _probeTimer;
  Future<void>? _running;
  bool _again = false;
  bool _disposed = false;

  /// Uploads can start: the node's address is known.
  ///
  /// [probe] says whether the node answers at all; [renameRemote] renames a
  /// recording on the node that was renamed on the phone while it uploaded;
  /// [onUploaded] runs after each recording the node now has.
  void attach(
    RecordingUploader uploader, {
    Future<bool> Function()? probe,
    Future<void> Function(Recording r)? renameRemote,
    Future<void> Function(Recording r)? onUploaded,
  }) {
    _uploader = uploader;
    _probe = probe;
    _renameRemote = renameRemote;
    _onUploaded = onUploaded;
    unawaited(run());
  }

  bool get canUpload => _uploader != null;

  /// The recording being joined or uploaded right now, if any.
  String? get activeId => _active;

  /// When the next try of [id] is due, after it failed; null when it hasn't.
  DateTime? retryAt(String id) => _retryAt[id];

  /// Tries of [id] that failed in a row.
  int failures(String id) => _failures[id] ?? 0;

  /// The last failure came with the node not answering at all.
  bool get offline => _offline;

  void hold(String id) => _held.add(id);

  void release(String id) {
    if (_held.remove(id)) unawaited(run());
  }

  /// Tries everything waiting now, without waiting out the retry delays:
  /// the app came back to the foreground, or the network did.
  Future<void> kick() {
    _retryAt.clear();
    return run();
  }

  Future<void> run() {
    if (_disposed) return Future.value();
    final running = _running;
    if (running != null) {
      _again = true;
      return running;
    }
    final next = _loop();
    _running = next;
    return next.whenComplete(() => _running = null);
  }

  Future<void> _loop() async {
    try {
      do {
        _again = false;
        await _pass();
      } while (_again && !_disposed);
    } finally {
      _setActive(null);
      _schedule();
    }
  }

  bool _due(String id) {
    final at = _retryAt[id];
    return at == null || !_now().isBefore(at);
  }

  bool _waitingUpload(Recording r) =>
      (r.status == UploadStatus.pending || r.status == UploadStatus.failed) &&
      !_held.contains(r.id);

  Future<void> _pass() async {
    for (final r in store.all) {
      if (_disposed) return;
      if (!recorder.needsFinishing(r) || !_due(r.id)) continue;
      _setActive(r.id);
      try {
        await recorder.finishOne(r);
      } catch (e) {
        appLog('recorder', '${r.id} 合并出错: $e');
      }
      final after = store.byId(r.id);
      if (after != null && recorder.needsFinishing(after)) {
        _failed(r.id, '合并');
      } else {
        _succeeded(r.id);
      }
    }

    final up = _uploader;
    if (up == null) return;
    for (final r in store.all) {
      if (_disposed) return;
      if (!_waitingUpload(r) || !_due(r.id)) continue;
      _setActive(r.id);
      final sentTitle = r.title;
      var ok = false;
      try {
        ok = await up.uploadOne(r.id);
      } catch (e) {
        appLog('recorder', '${r.id} 上传出错: $e');
      }
      if (!ok) {
        _failed(r.id, '上传');
        await _checkNetwork();
        continue;
      }
      _succeeded(r.id);
      _offline = false;
      final latest = store.byId(r.id);
      if (latest == null) continue;
      try {
        // Renamed on the phone while it was on its way: the node filed it
        // under the old name.
        if (latest.title != sentTitle && latest.remoteId != null) {
          await _renameRemote?.call(latest);
        }
        await _onUploaded?.call(latest);
      } catch (e) {
        appLog('recorder', '${r.id} 上传后续处理出错: $e');
      }
    }
  }

  void _failed(String id, String what) {
    final n = (_failures[id] ?? 0) + 1;
    _failures[id] = n;
    final wait = retryDelays[math.min(n, retryDelays.length) - 1];
    _retryAt[id] = _now().add(wait);
    appLog('recorder', '$id $what没有成功(连续第 $n 次),${wait.inSeconds} 秒后自动重试');
    _notify();
  }

  void _succeeded(String id) {
    _failures.remove(id);
    _retryAt.remove(id);
  }

  Future<void> _checkNetwork() async {
    final probe = _probe;
    if (probe == null) return;
    var up = false;
    try {
      up = await probe();
    } catch (_) {}
    if (!up) _offline = true;
  }

  Future<void> _probeOnce() async {
    final probe = _probe;
    if (probe == null || !_offline || _disposed) return;
    var up = false;
    try {
      up = await probe();
    } catch (_) {}
    if (!up || _disposed || !_offline) return;
    appLog('recorder', '存储节点又连得上了,马上重试上传');
    _offline = false;
    // A fresh start: the waits grew while the network was gone.
    _failures.clear();
    await kick();
  }

  /// Sets the timer for the soonest retry due, and, while the node can't be
  /// reached, the probe that notices it can again.
  void _schedule() {
    _retryTimer?.cancel();
    _retryTimer = null;
    if (_disposed) return;
    DateTime? soonest;
    var waiting = false;
    for (final r in store.all) {
      final finishing = recorder.needsFinishing(r);
      final uploading = _uploader != null && _waitingUpload(r);
      if (!finishing && !uploading) continue;
      waiting = waiting || uploading;
      final at = _retryAt[r.id];
      if (at != null && (soonest == null || at.isBefore(soonest))) {
        soonest = at;
      }
    }
    if (soonest != null) {
      final wait = soonest.difference(_now());
      _retryTimer = Timer(wait.isNegative ? Duration.zero : wait, () {
        unawaited(run());
      });
    }
    final probing = _offline && waiting && _probe != null;
    if (probing && _probeTimer == null) {
      _probeTimer =
          Timer.periodic(probeInterval, (_) => unawaited(_probeOnce()));
    } else if (!probing) {
      _probeTimer?.cancel();
      _probeTimer = null;
    }
    _notify();
  }

  void _setActive(String? id) {
    if (_active == id) return;
    _active = id;
    _notify();
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _retryTimer?.cancel();
    _probeTimer?.cancel();
    super.dispose();
  }
}
