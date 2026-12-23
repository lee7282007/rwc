import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_keep_alive.dart';
import 'package:rwc_app/services/recording_merger.dart';
import 'package:rwc_app/services/recording_store.dart';
import 'package:rwc_app/services/segmented_recorder.dart';

/// Writes a little audio into each segment it is asked to record, the way
/// the real recorder leaves a file behind.
class FakeBackend implements RecorderBackend {
  final List<String> started = [];
  int stops = 0;
  String? _current;

  @override
  Future<bool> hasPermission() async => true;

  @override
  Future<void> start(String path) async {
    started.add(path);
    _current = path;
    await File(path).writeAsString('audio:${p.basename(path)};');
  }

  /// Rolls that fail before one works, as on a locked iPhone that won't let
  /// the next segment start. The segment being recorded carries on.
  int failRolls = 0;
  int failedRolls = 0;

  /// The next segment starts before the current one stops.
  @override
  Future<void> roll(String path) async {
    if (failRolls > 0) {
      failRolls--;
      failedRolls++;
      throw StateError('the next segment took in no sound');
    }
    await start(path);
    stops++;
  }

  @override
  Future<void> stop() async {
    stops++;
    _current = null;
  }

  bool get live => _current != null;
  String? get current => _current;

  @override
  Future<void> dispose() async {}
}

/// Concatenates segments, one second of "audio" each; can be told to fail.
class FakeMerger implements SegmentMerger {
  bool fail = false;
  final List<List<String>> calls = [];

  @override
  Future<MergeResult> merge(List<String> segments, String outPath) async {
    calls.add(List.of(segments));
    if (fail) return const MergeResult(ok: false);
    final present = [
      for (final s in segments)
        if (File(s).existsSync()) s
    ];
    final out = StringBuffer();
    for (final s in present) {
      out.write(File(s).readAsStringSync());
    }
    File(outPath).writeAsStringSync(out.toString());
    return MergeResult(
        ok: present.isNotEmpty,
        durationMs: present.length * 1000,
        usedSegments: present.length);
  }
}

/// Records when the recorder asks to be kept alive in the background.
class FakeKeepAlive implements RecordingKeepAlive {
  final List<String> calls = [];
  @override
  Future<void> begin() async => calls.add('begin');
  @override
  Future<void> end() async => calls.add('end');
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory root;
  late RecordingStore store;
  late FakeBackend backend;
  late FakeMerger merger;
  late FakeKeepAlive keepAlive;
  var clock = DateTime.utc(2026, 9, 24, 6, 30);

  SegmentedRecorder recorder({
    Duration segmentLength = const Duration(hours: 1), // tests roll by hand
    Duration retryDelay = const Duration(hours: 1),
  }) =>
      SegmentedRecorder(
        backend: backend,
        merger: merger,
        store: store,
        keepAlive: keepAlive,
        root: () async => root,
        segmentLength: segmentLength,
        retryDelay: retryDelay,
        now: () => clock,
      );

  setUp(() async {
    SharedPreferences.setMockInitialValues({});
    root = await Directory.systemTemp.createTemp('segrec');
    store = RecordingStore();
    await store.load();
    backend = FakeBackend();
    merger = FakeMerger();
    keepAlive = FakeKeepAlive();
    clock = DateTime.utc(2026, 9, 24, 6, 30);
  });
  tearDown(() => root.delete(recursive: true));

  test('starting records the session before any audio is lost', () async {
    final rec = recorder();
    final session = await rec.start();

    expect(rec.isRecording, isTrue);
    expect(backend.started.single, endsWith('seg-000.m4a'));
    // On disk already: a crash from here on is recoverable.
    final again = RecordingStore();
    await again.load();
    final saved = again.byId(session.id)!;
    expect(saved.status, UploadStatus.recording);
    expect(saved.segments, [backend.started.single]);
    expect(saved.createdAt, clock);
  });

  test('each roll starts a new segment and saves the list', () async {
    final rec = recorder();
    final session = await rec.start();
    await rec.rollSegment();
    await rec.rollSegment();

    expect(backend.started.map(p.basename),
        ['seg-000.m4a', 'seg-001.m4a', 'seg-002.m4a']);
    expect(backend.stops, 2);
    expect(store.byId(session.id)!.segments.length, 3);
  });

  test('each segment remembers when it began', () async {
    final start = clock;
    final rec = recorder();
    final session = await rec.start();
    clock = clock.add(const Duration(minutes: 5));
    await rec.rollSegment();

    final items = store.byId(session.id)!.items;
    expect(items.map((i) => i.id), ['aud-000', 'aud-001']);
    expect(items.map((i) => i.kind), everyElement(CaptureKind.audio));
    expect(items.map((i) => i.startedAt),
        [start, start.add(const Duration(minutes: 5))]);
  });

  // 2026-12-07: stopping used to join and checksum before the name prompt
  // showed, so a long meeting kept the person waiting.
  test('stopping only saves the segments; nothing slow runs', () async {
    final rec = recorder();
    final session = await rec.start();
    await rec.rollSegment();
    clock = clock.add(const Duration(minutes: 7));
    final saved = (await rec.stop())!;

    expect(rec.isRecording, isFalse);
    expect(merger.calls, isEmpty);
    expect(saved.status, UploadStatus.processing);
    expect(saved.path, isEmpty);
    expect(saved.segments.map(p.basename), ['seg-000.m4a', 'seg-001.m4a']);
    expect(
        saved.items.last.durationMs, const Duration(minutes: 7).inMilliseconds);
    expect(store.byId(session.id)!.status, UploadStatus.processing);
    expect(saved.recovered, isFalse);
    expect(rec.needsFinishing(saved), isTrue);
  });

  test('finishing a stopped meeting joins it and queues it for upload',
      () async {
    final rec = recorder();
    final session = await rec.start();
    await rec.rollSegment();
    clock = clock.add(const Duration(minutes: 7));
    final saved = (await rec.stop())!;
    final done = (await rec.finishOne(saved))!;

    expect(done.status, UploadStatus.pending);
    expect(done.recovered, isFalse);
    expect(done.durationMs, 2000);
    // The segments became one stretch of audio, read from the joined file.
    expect(done.items.single.kind, CaptureKind.audio);
    expect(done.items.single.path, done.path);
    expect(File(done.path).readAsStringSync(),
        'audio:seg-000.m4a;audio:seg-001.m4a;');
    expect(done.checksum, hasLength(64));
    expect(done.filename, p.basename(done.path));
    // The segments are gone; only the merged file remains.
    expect(Directory(p.join(root.path, 'recordings', session.id)).existsSync(),
        isFalse);
    expect(store.byId(session.id)!.status, UploadStatus.pending);
  });

  test('a failed merge keeps the segments for another try', () async {
    final rec = recorder();
    final session = await rec.start();
    merger.fail = true;
    final stopped = (await rec.stop())!;
    expect(await rec.finishOne(stopped), isNull);

    final saved = store.byId(session.id)!;
    expect(saved.status, UploadStatus.processing);
    expect(File(saved.segments.single).existsSync(), isTrue);

    merger.fail = false;
    final done = (await rec.recoverInterrupted()).single;
    expect(done.status, UploadStatus.pending);
  });

  test('a meeting renamed while it is joined keeps its new name', () async {
    final rec = recorder();
    final session = await rec.start();
    final stopped = (await rec.stop())!;
    await store.rename(session.id, '周会');
    final done = (await rec.finishOne(stopped))!;
    expect(done.title, '周会');
    expect(store.byId(session.id)!.title, '周会');
  });

  test('a meeting deleted while it is joined stays deleted', () async {
    final rec = recorder();
    final session = await rec.start();
    final stopped = (await rec.stop())!;
    await store.remove(session.id);
    expect(await rec.finishOne(stopped), isNull);
    expect(store.byId(session.id), isNull);
    expect(
        File(p.join(root.path, 'recordings', '${session.id}.m4a')).existsSync(),
        isFalse);
  });

  test('a session the app died in is put back together on the next launch',
      () async {
    // First run: recording, then the app is killed — no stop().
    final first = recorder();
    final session = await first.start();
    await first.rollSegment();

    // Next launch: a fresh recorder, nothing live.
    backend = FakeBackend();
    final second = recorder();
    final recovered = await second.recoverInterrupted();

    expect(recovered.single.id, session.id);
    expect(recovered.single.recovered, isTrue);
    expect(recovered.single.status, UploadStatus.pending);
    expect(recovered.single.durationMs, 2000);
    expect(File(recovered.single.path).existsSync(), isTrue);
  });

  test('recovery leaves the recording in progress alone', () async {
    final rec = recorder();
    await rec.start();
    expect(await rec.recoverInterrupted(), isEmpty);
    expect(merger.calls, isEmpty);
  });

  test('a session whose segments are all gone is dropped', () async {
    final first = recorder();
    final session = await first.start();
    await Directory(p.join(root.path, 'recordings', session.id))
        .delete(recursive: true);

    final second = recorder();
    expect(await second.recoverInterrupted(), isEmpty);
    expect(store.byId(session.id), isNull);
  });

  // Videos and photos taken during a meeting are whole files of their own:
  // joining the audio must leave them, in place and in order.
  test('recovery joins the audio and keeps the videos and photos', () async {
    final first = recorder();
    final session = await first.start();
    await first.rollSegment();
    final media = Directory(p.join(root.path, 'media'))..createSync();
    final video = CaptureItem(
      id: 'vid-000',
      kind: CaptureKind.video,
      path: (File(p.join(media.path, 'vid-000.mov'))..writeAsStringSync('v'))
          .path,
      startedAt: clock.add(const Duration(minutes: 2)),
      durationMs: 30000,
    );
    final photo = CaptureItem(
      id: 'pic-000',
      kind: CaptureKind.photo,
      path: (File(p.join(media.path, 'pic-000.jpg'))..writeAsStringSync('p'))
          .path,
      startedAt: clock.add(const Duration(minutes: 3)),
    );
    final live = store.byId(session.id)!;
    await store.upsert(live.copyWith(items: [...live.items, video, photo]));

    final done = (await recorder().recoverInterrupted()).single;

    expect(done.status, UploadStatus.pending);
    expect(merger.calls.single.map(p.basename), ['seg-000.m4a', 'seg-001.m4a']);
    expect(done.items.first.kind, CaptureKind.audio);
    expect(done.items.first.path, done.path);
    expect(done.items.skip(1), [video, photo]);
    expect(File(video.path).existsSync(), isTrue);
    expect(File(photo.path).existsSync(), isTrue);
  });

  test('a meeting with only its photos left is not thrown away', () async {
    final first = recorder();
    final session = await first.start();
    final photo = CaptureItem(
      id: 'pic-000',
      kind: CaptureKind.photo,
      path:
          (File(p.join(root.path, 'pic-000.jpg'))..writeAsStringSync('p')).path,
      startedAt: clock,
    );
    final live = store.byId(session.id)!;
    await store.upsert(live.copyWith(items: [...live.items, photo]));
    await Directory(p.join(root.path, 'recordings', session.id))
        .delete(recursive: true);

    expect(await recorder().recoverInterrupted(), isEmpty);
    expect(store.byId(session.id)!.items, [photo]);
  });

  group('stretches', () {
    final t0 = DateTime.utc(2026, 10, 20, 6, 41);
    CaptureItem item(String id, CaptureKind kind, int sec, int ms) =>
        CaptureItem(
            id: id,
            kind: kind,
            path: '/r/$id',
            startedAt: t0.add(Duration(seconds: sec)),
            durationMs: ms);

    test('a video ends a stretch; a photo does not', () {
      final out = SegmentedRecorder.stretches([
        item('aud-000', CaptureKind.audio, 0, 300000),
        item('aud-001', CaptureKind.audio, 300, 100000),
        item('pic-000', CaptureKind.photo, 350, 0),
        item('vid-000', CaptureKind.video, 400, 30000),
        item('aud-002', CaptureKind.audio, 431, 60000),
      ], '/r/joined.m4a');

      expect(
          out.map((i) => i.id), ['aud-000', 'pic-000', 'vid-000', 'aud-002']);
      expect(out[0].durationMs, 400000);
      expect(out[0].path, '/r/joined.m4a');
      expect(out[0].startedAt, t0);
      expect(out[2].path, '/r/vid-000');
      expect(out[3].durationMs, 60000);
      expect(out[3].path, '/r/joined.m4a');
    });

    // After a crash the last segment's length was never written down: the
    // node then works the stretch out from the audio itself.
    test('a stretch with a segment of unknown length is unknown', () {
      final out = SegmentedRecorder.stretches([
        item('aud-000', CaptureKind.audio, 0, 300000),
        item('aud-001', CaptureKind.audio, 300, 0),
      ], '/r/joined.m4a');
      expect(out.single.durationMs, 0);
    });
  });

  test('a paused recorder does not roll and stops cleanly', () async {
    final rec = recorder();
    await rec.start();
    await rec.pauseAudio();
    await rec.rollSegment();
    expect(backend.started.length, 1);
    expect(backend.stops, 1);

    final done = (await rec.stop())!;
    // Not stopped twice, and the app is let go.
    expect(backend.stops, 1);
    expect(keepAlive.calls, ['begin', 'end']);
    expect(done.status, UploadStatus.processing);
    expect(rec.isAudioPaused, isFalse);
  });

  test('elapsed counts from the start', () async {
    final rec = recorder();
    await rec.start();
    clock = clock.add(const Duration(minutes: 12, seconds: 5));
    expect(rec.elapsed, const Duration(minutes: 12, seconds: 5));
  });

  // Android only lets an app keep the microphone in the background while a
  // foreground service is running; it must start before the first segment
  // and stop once the last one is closed, and not bounce between segments.
  test('the app is kept alive for exactly the length of the recording',
      () async {
    final rec = recorder();
    await rec.start();
    expect(keepAlive.calls, ['begin']);
    await rec.rollSegment();
    await rec.rollSegment();
    expect(keepAlive.calls, ['begin']);
    await rec.stop();
    expect(keepAlive.calls, ['begin', 'end']);
  });

  // 2026-10-20…22: meetings ended at exactly 5, 10 and 20 minutes. With the
  // screen locked the next segment would not start, and the roll ran from a
  // timer that nobody awaited, so the meeting just stopped, silently.
  group('a roll that fails', () {
    test('keeps the segment in progress recording and says so', () async {
      final rec = recorder();
      final session = await rec.start();
      backend.failRolls = 1;
      clock = clock.add(const Duration(minutes: 5));

      expect(await rec.rollSegment(), isFalse);
      expect(rec.isRecording, isTrue);
      expect(backend.current, endsWith('seg-000.m4a'));
      expect(backend.stops, 0);
      expect(store.byId(session.id)!.segments.map(p.basename), ['seg-000.m4a']);
      expect(rec.problem, contains('下一段没能开始'));
    });

    test('is tried again, and the meeting loses nothing', () async {
      final start = clock;
      final rec = recorder();
      final session = await rec.start();
      backend.failRolls = 2;
      clock = clock.add(const Duration(minutes: 5));
      expect(await rec.rollSegment(), isFalse);
      clock = clock.add(const Duration(seconds: 15));
      expect(await rec.rollSegment(), isFalse);
      clock = clock.add(const Duration(seconds: 30));
      expect(await rec.rollSegment(), isTrue);

      expect(rec.problem, isNull);
      final items = store.byId(session.id)!.items;
      expect(items.map((i) => i.id), ['aud-000', 'aud-001']);
      // The first segment ran on until the next one began.
      expect(items[0].durationMs,
          const Duration(minutes: 5, seconds: 45).inMilliseconds);
      expect(items[1].startedAt,
          start.add(const Duration(minutes: 5, seconds: 45)));

      clock = clock.add(const Duration(minutes: 2));
      final done = (await rec.finishOne((await rec.stop())!))!;
      expect(
          merger.calls.single.map(p.basename), ['seg-000.m4a', 'seg-001.m4a']);
      expect(done.status, UploadStatus.pending);
    });

    test('from the timer is retried on its own, not thrown', () async {
      // An error escaping the timer would fail this test as uncaught.
      final rec = recorder(
          segmentLength: const Duration(milliseconds: 40),
          retryDelay: const Duration(milliseconds: 5));
      await rec.start();
      backend.failRolls = 2;
      for (var i = 0; i < 40 && backend.started.length < 2; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
      await rec.stop();

      expect(backend.failedRolls, 2);
      expect(backend.started.map(p.basename).take(2),
          ['seg-000.m4a', 'seg-001.m4a']);
      expect(rec.problem, isNull);
    });
  });

  test('the timer rolls a segment each segment length', () async {
    final rec = recorder(segmentLength: const Duration(milliseconds: 20));
    await rec.start();
    for (var i = 0; i < 40 && backend.started.length < 3; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    await rec.stop();
    expect(backend.started.length, greaterThanOrEqualTo(3));
  });

  test('a failed start lets the app go again', () async {
    final rec = SegmentedRecorder(
      backend: _FailingBackend(),
      merger: merger,
      store: store,
      keepAlive: keepAlive,
      root: () async => root,
    );
    await expectLater(rec.start(), throwsA(isA<StateError>()));
    expect(keepAlive.calls, ['begin', 'end']);
    expect(rec.isRecording, isFalse);
  });
}

class _FailingBackend extends FakeBackend {
  @override
  Future<void> start(String path) async => throw StateError('mic busy');
}
