import 'dart:io';

import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/meeting_camera.dart';
import 'package:rwc_app/services/meeting_capture.dart';
import 'package:rwc_app/services/recording_store.dart';
import 'package:rwc_app/services/segmented_recorder.dart';

import 'segmented_recorder_test.dart'
    show FakeBackend, FakeMerger, FakeKeepAlive;

/// A camera that writes small files where the plugin would leave its clips
/// and photos, and can be told to fail.
class FakeCamera implements MeetingCamera {
  FakeCamera(this.tmp);
  final Directory tmp;
  final List<String> calls = [];
  bool _open = false;
  bool failStart = false;
  bool failStop = false;
  int _n = 0;

  @override
  bool get isOpen => _open;

  @override
  Future<void> open() async {
    calls.add('open');
    _open = true;
  }

  @override
  Widget preview() => const SizedBox();

  @override
  Future<void> startVideo() async {
    calls.add('startVideo');
    if (failStart) throw StateError('camera busy');
  }

  @override
  Future<String> stopVideo() async {
    calls.add('stopVideo');
    if (failStop) throw StateError('clip lost');
    return _write('REC_${_n++}.MOV', 'video');
  }

  @override
  Future<String> takePhoto() async {
    calls.add('takePhoto');
    return _write('CAP_${_n++}.jpg', 'photo');
  }

  @override
  Future<void> close() async {
    calls.add('close');
    _open = false;
  }

  String _write(String name, String body) =>
      (File(p.join(tmp.path, name))..writeAsStringSync(body)).path;
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory root;
  late Directory cameraTmp;
  late RecordingStore store;
  late FakeBackend backend;
  late FakeMerger merger;
  late FakeCamera camera;
  late SegmentedRecorder recorder;
  late MeetingCapture capture;
  var clock = DateTime.utc(2026, 10, 20, 6, 41);

  setUp(() async {
    SharedPreferences.setMockInitialValues({});
    root = await Directory.systemTemp.createTemp('capture');
    cameraTmp = await Directory.systemTemp.createTemp('camtmp');
    store = RecordingStore();
    await store.load();
    backend = FakeBackend();
    merger = FakeMerger();
    camera = FakeCamera(cameraTmp);
    clock = DateTime.utc(2026, 10, 20, 6, 41);
    recorder = SegmentedRecorder(
      backend: backend,
      merger: merger,
      store: store,
      keepAlive: FakeKeepAlive(),
      root: () async => root,
      segmentLength: const Duration(hours: 1),
      now: () => clock,
    );
    capture =
        MeetingCapture(recorder: recorder, camera: camera, now: () => clock);
  });
  tearDown(() async {
    await root.delete(recursive: true);
    await cameraTmp.delete(recursive: true);
  });

  test('a video takes the microphone and gives it back in a new segment',
      () async {
    await recorder.start();
    clock = clock.add(const Duration(minutes: 5));
    await capture.startVideo();

    expect(recorder.isAudioPaused, isTrue);
    expect(backend.live, isFalse);
    expect(capture.isRecordingVideo, isTrue);
    expect(camera.calls, ['open', 'startVideo']);

    clock = clock.add(const Duration(seconds: 30));
    final video = (await capture.stopVideo())!;

    expect(recorder.isAudioPaused, isFalse);
    expect(backend.live, isTrue);
    expect(backend.started.map(p.basename), ['seg-000.m4a', 'seg-001.m4a']);
    expect(video.id, 'vid-000');
    expect(video.kind, CaptureKind.video);
    expect(video.durationMs, 30000);
    expect(video.startedAt, DateTime.utc(2026, 10, 20, 6, 46));
    expect(video.checksum, hasLength(64));
    // Moved out of the camera's temporary folder, named by its item.
    expect(p.basename(video.path), 'vid-000.mov');
    expect(File(video.path).readAsStringSync(), 'video');
    expect(cameraTmp.listSync(), isEmpty);

    final items = store.byId(recorder.current!.id)!.items;
    expect(items.map((i) => i.id), ['aud-000', 'vid-000', 'aud-001']);
    expect(items.first.durationMs, 5 * 60000);
    expect(items.last.startedAt, DateTime.utc(2026, 10, 20, 6, 46, 30));
  });

  test('a camera that will not record leaves the audio going', () async {
    await recorder.start();
    camera.failStart = true;
    await expectLater(capture.startVideo(), throwsStateError);

    expect(capture.isRecordingVideo, isFalse);
    expect(recorder.isAudioPaused, isFalse);
    expect(backend.live, isTrue);
  });

  test('a clip the camera loses still gives the microphone back', () async {
    await recorder.start();
    await capture.startVideo();
    camera.failStop = true;
    await expectLater(capture.stopVideo(), throwsStateError);

    expect(capture.isRecordingVideo, isFalse);
    expect(backend.live, isTrue);
    expect(recorder.current!.countOf(CaptureKind.video), 0);
  });

  test('a photo is kept with the meeting and the audio never stops', () async {
    await recorder.start();
    clock = clock.add(const Duration(minutes: 2));
    final photo = (await capture.takePhoto())!;
    final second = (await capture.takePhoto())!;

    expect(backend.stops, 0);
    expect(photo.id, 'pic-000');
    expect(second.id, 'pic-001');
    expect(photo.startedAt, DateTime.utc(2026, 10, 20, 6, 43));
    expect(p.basename(photo.path), 'pic-000.jpg');
    expect(recorder.current!.countOf(CaptureKind.photo), 2);
  });

  test('ending the meeting mid-video keeps the clip and the audio around it',
      () async {
    await recorder.start();
    clock = clock.add(const Duration(minutes: 1));
    await capture.takePhoto();
    clock = clock.add(const Duration(minutes: 1));
    await capture.startVideo();
    clock = clock.add(const Duration(seconds: 20));
    final stopped = (await capture.stop())!;
    expect(camera.calls.last, 'close');
    expect(stopped.status, UploadStatus.processing);

    final done = (await recorder.finishOne(stopped))!;
    expect(done.status, UploadStatus.pending);
    // One stretch of audio (the photo did not break it), then the video; the
    // empty segment opened after the video is part of the join.
    expect(done.items.map((i) => '${i.id}:${i.kind.name}'),
        ['aud-000:audio', 'pic-000:photo', 'vid-000:video', 'aud-001:audio']);
    expect(done.items.first.durationMs, 2 * 60000);
    expect(done.items.first.path, done.path);
    expect(File(done.items[2].path).existsSync(), isTrue);
  });
}
