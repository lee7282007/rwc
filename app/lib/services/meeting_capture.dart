import 'dart:io';

import 'package:path/path.dart' as p;

import '../models/recording.dart';
import 'file_hash.dart';
import 'meeting_camera.dart';
import 'segmented_recorder.dart';

/// A meeting that records audio and, when asked, a video or a photo.
///
/// The microphone cannot serve the recorder and the camera at once, so a
/// video takes over from the audio: the segment closes, the camera records
/// with sound, and when the video stops a new segment begins. Photos leave
/// the audio running. Every piece keeps the moment it began, which is all the
/// node needs to put the meeting back together in order.
class MeetingCapture {
  MeetingCapture({
    required this.recorder,
    required this.camera,
    DateTime Function()? now,
  }) : _now = now ?? DateTime.now;

  final SegmentedRecorder recorder;
  final MeetingCamera camera;
  final DateTime Function() _now;

  DateTime? _videoStartedAt;

  bool get isRecordingVideo => _videoStartedAt != null;

  /// When the current video began; null when none is recording.
  DateTime? get videoStartedAt => _videoStartedAt;

  /// Opens the viewfinder without taking anything yet.
  Future<void> openCamera() => camera.open();

  /// Closes the viewfinder; not while a video records.
  Future<void> closeCamera() async {
    if (!isRecordingVideo) await camera.close();
  }

  /// Hands the microphone to the camera and starts a video. If the camera
  /// cannot start, the audio carries on as before.
  Future<void> startVideo() async {
    if (recorder.current == null || isRecordingVideo) return;
    await camera.open();
    await recorder.pauseAudio();
    final at = _now();
    try {
      await camera.startVideo();
    } catch (_) {
      await recorder.resumeAudio();
      rethrow;
    }
    _videoStartedAt = at;
  }

  /// Ends the video, keeps it with the meeting and gives the microphone back
  /// to the recorder — even when the camera fails to finish the clip.
  Future<CaptureItem?> stopVideo() async {
    final started = _videoStartedAt;
    if (started == null || recorder.current == null) return null;
    _videoStartedAt = null;
    try {
      final raw = await camera.stopVideo();
      final ms = _now().toUtc().difference(started.toUtc()).inMilliseconds;
      return await _keep(raw, CaptureKind.video, started, ms);
    } finally {
      await recorder.resumeAudio();
    }
  }

  /// Takes a photo; the audio keeps recording.
  Future<CaptureItem?> takePhoto() async {
    if (recorder.current == null) return null;
    await camera.open();
    final at = _now();
    final raw = await camera.takePhoto();
    return _keep(raw, CaptureKind.photo, at, 0);
  }

  /// Ends the meeting: a running video is finished and kept first.
  Future<Recording?> stop() async {
    try {
      if (isRecordingVideo) await stopVideo();
    } catch (_) {
      // The clip is lost; the meeting's audio is not.
    } finally {
      await camera.close();
    }
    return recorder.stop();
  }

  /// Moves a finished file into the meeting's media folder, named by its
  /// item id, and adds it to the meeting.
  Future<CaptureItem> _keep(
      String raw, CaptureKind kind, DateTime at, int durationMs) async {
    final session = recorder.current!;
    final id = Recording.itemId(kind, session.countOf(kind));
    final dir = await recorder.mediaDir(session.id);
    final dest = p.join(dir.path, '$id${p.extension(raw).toLowerCase()}');
    await _move(raw, dest);
    final item = CaptureItem(
      id: id,
      kind: kind,
      path: dest,
      startedAt: at.toUtc(),
      durationMs: durationMs,
      checksum: await sha256OfFile(dest),
    );
    await recorder.addItem(item);
    return item;
  }

  static Future<void> _move(String from, String to) async {
    try {
      await File(from).rename(to);
    } on FileSystemException {
      // The plugin's temporary folder can be on another volume.
      await File(from).copy(to);
      await File(from).delete();
    }
  }
}
