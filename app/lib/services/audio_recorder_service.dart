import 'dart:io';

import 'package:record/record.dart';

import 'app_logger.dart';

/// The microphone, reduced to what the segmented recorder needs.
abstract class RecorderBackend {
  Future<bool> hasPermission();

  /// Opens the microphone and records into [path]. Called in the foreground:
  /// when a meeting starts, and when the camera hands the microphone back.
  Future<void> start(String path);

  /// Records into [path] from now on and closes the file being recorded.
  /// Throws if [path] could not be started; the current file then keeps
  /// recording, as if nothing had happened.
  Future<void> roll(String path);

  Future<void> stop();
  Future<void> dispose();
}

/// Records with the `record` plugin, tuned for meetings.
///
/// Mono AAC at 64 kbps is about 29 MB an hour and plenty for speech — for
/// listening back and for any transcription tool the person points at it.
/// After a phone call the plugin resumes on its own (pauseResume); the app's
/// background audio mode keeps it running with the screen locked.
///
/// iOS lets a backgrounded app keep recording but not start: once the
/// microphone stops, nothing can open it again until the app is in front.
/// So on iOS a segment is rolled by starting the next file on a second
/// recorder before the first one stops — the microphone never goes idle —
/// and the audio session is set up once, in the foreground, rather than by
/// the plugin on every start.
class RecordBackend implements RecorderBackend {
  final List<AudioRecorder> _recs = [AudioRecorder(), AudioRecorder()];

  /// Which of [_recs] is recording.
  int _live = 0;

  static const config = RecordConfig(
    encoder: AudioEncoder.aacLc,
    bitRate: 64000,
    sampleRate: 44100,
    numChannels: 1,
    audioInterruption: AudioInterruptionMode.pauseResume,
  );

  @override
  Future<bool> hasPermission() => _recs[_live].hasPermission();

  @override
  Future<void> start(String path) async {
    if (Platform.isIOS) await _openSession();
    await _recs[_live].start(config, path: path);
  }

  /// The plugin's own session handling, done once: the category it would
  /// set (its default options), then active.
  Future<void> _openSession() async {
    for (final r in _recs) {
      await r.ios?.manageAudioSession(false);
    }
    final ios = _recs[_live].ios!;
    await ios.setAudioSessionCategory(options: const [
      IosAudioCategoryOptions.defaultToSpeaker,
      IosAudioCategoryOptions.allowBluetooth,
      IosAudioCategoryOptions.allowBluetoothA2DP,
    ]);
    await ios.setAudioSessionActive(true);
  }

  @override
  Future<void> roll(String path) async {
    if (!Platform.isIOS) {
      // Android takes one capture at a time; its foreground service lets a
      // backgrounded app open the microphone again.
      await _recs[_live].stop();
      await _recs[_live].start(config, path: path);
      return;
    }
    final next = 1 - _live;
    await _recs[next].start(config, path: path);
    // The plugin reports a start even when AVAudioRecorder refused to
    // record; only the meter tells. Keep the old file going if it's silent.
    if (!await _hearing(_recs[next])) {
      await _recs[next].cancel();
      throw StateError('the next segment took in no sound');
    }
    final old = _live;
    _live = next;
    try {
      await _recs[old].stop();
    } catch (e) {
      // The new file is recording; the old one is as finished as it gets.
      appLog('recorder', '上一段没能正常关闭: $e');
    }
  }

  /// Whether [rec] is taking in sound. One that isn't sits at the meter's
  /// floor, -160 dB; even a silent room reads well above it. The first
  /// readings can be at the floor too, so this gives it a second.
  static Future<bool> _hearing(AudioRecorder rec) async {
    for (var i = 0; i < 20; i++) {
      if ((await rec.getAmplitude()).current > -160) return true;
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    return false;
  }

  @override
  Future<void> stop() async {
    await _recs[_live].stop();
  }

  @override
  Future<void> dispose() async {
    for (final r in _recs) {
      await r.dispose();
    }
  }
}
