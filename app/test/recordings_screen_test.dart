import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/launch_actions.dart';
import 'package:rwc_app/services/recording_keep_alive.dart';
import 'package:rwc_app/services/recording_merger.dart';
import 'package:rwc_app/services/recording_store.dart';
import 'package:rwc_app/services/segmented_recorder.dart';
import 'package:rwc_app/screens/recordings_screen.dart';

import 'meeting_capture_test.dart' show FakeCamera;

/// Leaves a small file behind for each segment, as the real recorder does.
class _SegmentWriter implements RecorderBackend {
  /// Rolls that fail, as one does on a locked iPhone, before one works.
  int failRolls = 0;

  /// Meetings started (rolls not counted).
  int starts = 0;

  @override
  Future<bool> hasPermission() async => true;
  @override
  Future<void> start(String path) async {
    starts++;
    File(path).writeAsStringSync('a');
  }

  @override
  Future<void> roll(String path) async {
    if (failRolls > 0) {
      failRolls--;
      throw StateError('the next segment took in no sound');
    }
    File(path).writeAsStringSync('a');
  }

  @override
  Future<void> stop() async {}
  @override
  Future<void> dispose() async {}
}

class _IdleBackend implements RecorderBackend {
  @override
  Future<bool> hasPermission() async => true;
  @override
  Future<void> start(String path) async {}
  @override
  Future<void> roll(String path) async {}
  @override
  Future<void> stop() async {}
  @override
  Future<void> dispose() async {}
}

/// Joins by concatenating; fails until told otherwise.
class _Merger implements SegmentMerger {
  bool ok = false;
  @override
  Future<MergeResult> merge(List<String> segments, String outPath) async {
    if (!ok) return const MergeResult(ok: false);
    File(outPath).writeAsStringSync(
        segments.map((s) => File(s).readAsStringSync()).join());
    return MergeResult(
        ok: true,
        durationMs: segments.length * 1000,
        usedSegments: segments.length);
  }
}

/// Joins by concatenating, but only once [gate] is completed: a long
/// meeting's join, still running.
class _GateMerger implements SegmentMerger {
  final Completer<void> gate = Completer<void>();
  @override
  Future<MergeResult> merge(List<String> segments, String outPath) async {
    await gate.future;
    File(outPath).writeAsStringSync(
        segments.map((s) => File(s).readAsStringSync()).join());
    return MergeResult(
        ok: true,
        durationMs: segments.length * 1000,
        usedSegments: segments.length);
  }
}

class _NoKeepAlive implements RecordingKeepAlive {
  @override
  Future<void> begin() async {}
  @override
  Future<void> end() async {}
}

Recording _rec(String id,
        {String title = '会议',
        UploadStatus status = UploadStatus.uploaded,
        int durationMs = 5000,
        bool recovered = false}) =>
    Recording(
      id: id,
      filename: '$id.m4a',
      path: '/tmp/$id.m4a',
      durationMs: durationMs,
      createdAt: DateTime.utc(2026, 9, 24, 6, 30),
      status: status,
      checksum: 'c',
      title: title,
      tzOffsetMin: 480,
      recovered: recovered,
    );

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('durations read like a clock', () {
    expect(formatRecordingDuration(5000), '0:05');
    expect(formatRecordingDuration(12 * 60000 + 5000), '12:05');
    expect(formatRecordingDuration(95 * 60000 + 7000), '1:35:07');
  });

  test('status labels say where the recording is', () {
    expect(recordingStatusLabel(_rec('a')), '已上传');
    expect(
        recordingStatusLabel(_rec('a', status: UploadStatus.pending)), '等待上传');
    expect(
        recordingStatusLabel(_rec('a', status: UploadStatus.pending),
            uploading: true),
        '正在上传');
    // Retried on its own: nothing to press.
    expect(
        recordingStatusLabel(_rec('a', status: UploadStatus.failed)), '等待重试');
    expect(
        recordingStatusLabel(_rec('a', status: UploadStatus.failed),
            uploading: true),
        '正在上传');
    expect(recordingStatusLabel(_rec('a', status: UploadStatus.processing)),
        '已存在手机 · 正在处理');
    expect(recordingStatusLabel(_rec('a', status: UploadStatus.recording)),
        '等待恢复');
  });

  // Background work started from the screen runs on real files: let real
  // time pass and pump, in turns, until [done] holds.
  Future<void> settle(WidgetTester tester, bool Function() done) async {
    for (var i = 0; i < 150 && !done(); i++) {
      await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 20)));
      await tester.pump();
    }
  }

  // A phone-shaped screen: the 音频 tab puts the recorder card above the
  // list, so the default 800×600 test window leaves the second row unbuilt.
  void phoneSized(WidgetTester tester) {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
  }

  Future<RecordingStore> storeWith(List<Recording> items) async {
    SharedPreferences.setMockInitialValues({});
    FlutterSecureStorage.setMockInitialValues({});
    final store = RecordingStore();
    await store.load();
    for (final r in items) {
      await store.add(r);
    }
    return store;
  }

  testWidgets('rows show the title, length and a recovered note',
      (tester) async {
    final store = await storeWith([
      _rec('a', title: '周会', durationMs: 95 * 60000 + 7000),
      _rec('b', title: '客户沟通', recovered: true),
    ]);
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(home: RecordingsScreen(store: store)));
    await tester.pump();

    expect(find.text('周会'), findsOneWidget);
    expect(find.text('客户沟通'), findsOneWidget);
    expect(find.textContaining('1:35:07'), findsOneWidget);
    expect(find.textContaining('已恢复'), findsOneWidget);
  });

  testWidgets('renaming from the menu updates the row', (tester) async {
    final store = await storeWith([_rec('a', title: '会议')]);
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(home: RecordingsScreen(store: store)));
    await tester.pump();

    await tester.tap(find.byIcon(Icons.more_horiz));
    await tester.pumpAndSettle();
    await tester.tap(find.text('重命名'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), '项目评审');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(find.text('项目评审'), findsOneWidget);
    expect(store.byId('a')!.title, '项目评审');
  });

  testWidgets('synced meetings can be freed from the phone in one tap',
      (tester) async {
    final dir = Directory.systemTemp.createTempSync('freebar');
    addTearDown(() => dir.deleteSync(recursive: true));
    final audio = File(p.join(dir.path, 'a.m4a'))
      ..writeAsBytesSync(List.filled(2 * 1024 * 1024, 1));
    final store = await storeWith([
      _rec('a', title: '周会').copyWith(path: audio.path, remoteId: 'node-a'),
    ]);
    final recorder = (await tester.runAsync(() async => SegmentedRecorder(
          backend: _IdleBackend(),
          merger: _Merger(),
          store: store,
          keepAlive: _NoKeepAlive(),
          root: () async => dir,
        )))!;
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(
        home: RecordingsScreen(
            store: store, recorder: recorder, camera: FakeCamera(dir))));
    await tester.pump();

    expect(find.text('1 条已同步,手机上还占 2.0 MB'), findsOneWidget);
    await tester.runAsync(() async {
      await tester.tap(find.text('全部清理'));
      // Until it is done, not a fixed time: under a full test run the
      // deletes and the save can take longer.
      for (var i = 0; i < 300 && !store.byId('a')!.freed; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
    });
    await tester.pump();

    expect(audio.existsSync(), isFalse);
    expect(store.byId('a')!.freed, isTrue);
    expect(find.text('全部清理'), findsNothing);
    expect(find.text('已上传 · 手机上已清理'), findsOneWidget);
  });

  // The 开始录音 home-screen widget and icon menu: the page starts a meeting
  // by itself, once, and never a second one over a running meeting.
  testWidgets('开始录音 from the home screen starts a meeting once',
      (tester) async {
    final root = Directory.systemTemp.createTempSync('rechome');
    addTearDown(() => root.deleteSync(recursive: true));
    final store = await storeWith([]);
    final backend = _SegmentWriter();
    final recorder = (await tester.runAsync(() async => SegmentedRecorder(
          backend: backend,
          merger: _Merger()..ok = true,
          store: store,
          keepAlive: _NoKeepAlive(),
          root: () async => root,
        )))!;
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(
        home: RecordingsScreen(
            store: store, recorder: recorder, camera: FakeCamera(root))));
    await tester.pump();
    expect(recorder.isRecording, isFalse);

    Future<void> fromHome() async {
      await tester.runAsync(() async {
        LaunchActions.handle('record');
        for (var i = 0; i < 300 && !recorder.isRecording; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        // Long enough for a second, wrong start to show up.
        await Future<void>.delayed(const Duration(milliseconds: 100));
      });
      await tester.pump();
    }

    await fromHome();
    expect(recorder.isRecording, isTrue);
    expect(LaunchActions.startRecording.value, isFalse, reason: 'taken');
    final first = recorder.current!.id;

    await fromHome(); // tapped again while recording
    expect(recorder.current!.id, first);
    expect(backend.starts, 1);

    await tester.pumpWidget(const SizedBox());
    await tester.runAsync(() => recorder.stop());
  });

  // 2026-12-07: after 结束 the name prompt waited for the join and the
  // checksum, which for a long meeting took a long time.
  testWidgets('ending a meeting asks for its name at once, before the join',
      (tester) async {
    final root = Directory.systemTemp.createTempSync('recname');
    addTearDown(() => root.deleteSync(recursive: true));
    final store = await storeWith([]);
    final merger = _GateMerger();
    final recorder = (await tester.runAsync(() async => SegmentedRecorder(
          backend: _SegmentWriter(),
          merger: merger,
          store: store,
          keepAlive: _NoKeepAlive(),
          root: () async => root,
        )))!;
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(
        home: RecordingsScreen(
            store: store, recorder: recorder, camera: FakeCamera(root))));
    await tester.pump();

    final button = find
        .byWidgetPredicate((w) => w.runtimeType.toString() == '_RecordButton');
    await tester.tap(button);
    await settle(tester, () => recorder.isRecording);
    expect(recorder.isRecording, isTrue);
    final id = recorder.current!.id;

    await tester.tap(button);
    await settle(tester, () => find.text('给这次录音起个名字').evaluate().isNotEmpty);

    // The prompt is up, and the join has not finished: it never waited.
    expect(find.text('给这次录音起个名字'), findsOneWidget);
    expect(merger.gate.isCompleted, isFalse);
    expect(store.byId(id)!.status, UploadStatus.processing);

    await tester.enterText(find.byType(TextField), '周会');
    await tester.tap(find.text('保存'));
    await tester.pump();
    expect(store.byId(id)!.title, '周会');
    expect(find.text('已存在手机 · 正在处理'), findsOneWidget);

    merger.gate.complete();
    await settle(tester, () => find.text('等待上传').evaluate().isNotEmpty);
    final done = store.byId(id)!;
    expect(done.status, UploadStatus.pending);
    expect(done.title, '周会');
    expect(File(done.path).existsSync(), isTrue);
    expect(find.text('等待上传'), findsOneWidget);
  });

  test('a meeting row says what was captured besides the audio', () {
    final t = DateTime.utc(2026, 10, 20, 6, 41);
    CaptureItem it(String id, CaptureKind k) =>
        CaptureItem(id: id, kind: k, path: '/x/$id', startedAt: t);
    expect(meetingSummaryLabel(_rec('a')), isNull);
    expect(
        meetingSummaryLabel(_rec('a').copyWith(items: [
          it('aud-000', CaptureKind.audio),
          it('vid-000', CaptureKind.video),
          it('pic-000', CaptureKind.photo),
          it('pic-001', CaptureKind.photo),
        ])),
        '视频 1 · 照片 2');
  });

  testWidgets('while recording, 录像 hands over to the camera and back',
      (tester) async {
    final root = Directory.systemTemp.createTempSync('recvideo');
    final camTmp = Directory.systemTemp.createTempSync('camtmp');
    addTearDown(() {
      root.deleteSync(recursive: true);
      camTmp.deleteSync(recursive: true);
    });
    final store = await storeWith([]);
    final camera = FakeCamera(camTmp);
    // Built in the real zone: the recorder chains its work on a future, and
    // one made in the test's fake zone only runs when the test pumps.
    final recorder = (await tester.runAsync(() async {
      final r = SegmentedRecorder(
        backend: _SegmentWriter(),
        merger: _Merger()..ok = true,
        store: store,
        keepAlive: _NoKeepAlive(),
        root: () async => root,
      );
      await r.start();
      return r;
    }))!;
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(
        home: RecordingsScreen(
            store: store, recorder: recorder, camera: camera)));
    await tester.pump();

    expect(find.text('录音中'), findsWidgets);
    expect(find.bySemanticsLabel('录像'), findsOneWidget);
    expect(find.bySemanticsLabel('拍照'), findsOneWidget);

    Future<void> tapAndSettle(String label) async {
      await tester.runAsync(() async {
        await tester.tap(find.bySemanticsLabel(label));
        for (var i = 0; i < 20; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
      });
      await tester.pump();
    }

    await tapAndSettle('录像');
    expect(recorder.isAudioPaused, isTrue, reason: 'camera: ${camera.calls}');
    expect(find.textContaining('录像 0:'), findsOneWidget);
    expect(find.byTooltip('收起相机'), findsNothing); // stop the video first

    // The camera fills the page with its controls on the picture: all of
    // them on screen without scrolling, and the list out of the way.
    final screen = Offset.zero & tester.view.physicalSize;
    for (final label in ['停止录像', '停止会议', '拍照']) {
      expect(find.bySemanticsLabel(label), findsOneWidget, reason: label);
      expect(screen.contains(tester.getCenter(find.bySemanticsLabel(label))),
          isTrue,
          reason: '$label is off screen');
    }
    expect(find.byType(Scrollable), findsNothing);
    expect(find.text('会议录音'), findsNothing);

    await tapAndSettle('停止录像');
    expect(recorder.isAudioPaused, isFalse);
    expect(recorder.current!.countOf(CaptureKind.video), 1);
    // Still aiming: the camera stays open until put away.
    expect(find.textContaining('录音中 '), findsOneWidget);
    expect(find.bySemanticsLabel('录像'), findsOneWidget);

    await tester.runAsync(() async {
      await tester.tap(find.byTooltip('收起相机'));
      for (var i = 0; i < 20; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
    });
    await tester.pump();
    expect(find.byType(Scrollable), findsWidgets);
    expect(find.textContaining('视频 0:'), findsOneWidget);

    // Unmount before the temp folders go, and stop the meeting's timers.
    await tester.pumpWidget(const SizedBox());
    await tester.runAsync(() => recorder.stop());
  });

  // 2026-10-22: a meeting stopped dead at the 5-minute mark with nothing on
  // screen to say so. A roll that fails now shows on the card.
  testWidgets('a segment that will not start is shown, and the meeting goes on',
      (tester) async {
    final root = Directory.systemTemp.createTempSync('recroll');
    addTearDown(() => root.deleteSync(recursive: true));
    final store = await storeWith([]);
    final backend = _SegmentWriter()..failRolls = 1;
    final recorder = (await tester.runAsync(() async {
      final r = SegmentedRecorder(
        backend: backend,
        merger: _Merger()..ok = true,
        store: store,
        keepAlive: _NoKeepAlive(),
        root: () async => root,
        segmentLength: const Duration(hours: 1),
        retryDelay: const Duration(hours: 1),
      );
      await r.start();
      return r;
    }))!;
    phoneSized(tester);
    final camera = FakeCamera(root);
    // The screen redraws every second while it records; here, by hand.
    Future<void> show() async {
      await tester.pumpWidget(MaterialApp(
          home: RecordingsScreen(
              store: store, recorder: recorder, camera: camera)));
      await tester.pump();
    }

    await show();
    expect(find.text('锁屏、切到别的 App 都会继续录'), findsOneWidget);

    expect(await tester.runAsync(recorder.rollSegment), isFalse);
    await show();
    expect(find.textContaining('下一段没能开始'), findsOneWidget);
    expect(find.text('录音中'), findsWidgets);

    expect(await tester.runAsync(recorder.rollSegment), isTrue);
    await show();
    expect(find.text('锁屏、切到别的 App 都会继续录'), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.runAsync(() => recorder.stop());
  });

  // 2026-10-20: a meeting sat at 等待恢复 while the app stayed alive in the
  // background; recovery only ran when the screen was first built.
  testWidgets('coming back to the foreground joins an interrupted meeting',
      (tester) async {
    final root = Directory.systemTemp.createTempSync('recscreen');
    addTearDown(() => root.deleteSync(recursive: true));
    final segDir = Directory(p.join(root.path, 'recordings', 'rec-1'))
      ..createSync(recursive: true);
    final seg = File(p.join(segDir.path, 'seg-000.m4a'))
      ..writeAsStringSync('a');
    final store = await storeWith([
      _rec('rec-1', status: UploadStatus.recording).copyWith(items: [
        CaptureItem(
          id: 'aud-000',
          kind: CaptureKind.audio,
          path: seg.path,
          startedAt: DateTime.utc(2026, 10, 20, 6, 41),
        ),
      ]),
    ]);
    final merger = _Merger();
    final recorder = SegmentedRecorder(
      backend: _IdleBackend(),
      merger: merger,
      store: store,
      keepAlive: _NoKeepAlive(),
      root: () async => root,
    );
    phoneSized(tester);
    await tester.pumpWidget(
        MaterialApp(home: RecordingsScreen(store: store, recorder: recorder)));
    await tester.pump();
    expect(find.text('等待恢复'), findsOneWidget);

    // Joining works by the time the app is back (it may have failed before).
    merger.ok = true;
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await settle(tester, () => find.text('等待上传').evaluate().isNotEmpty);

    final joined = store.byId('rec-1')!;
    expect(joined.status, UploadStatus.pending);
    expect(joined.recovered, isTrue);
    // The segment became one stretch of audio, read from the joined file.
    expect(joined.items.single.kind, CaptureKind.audio);
    expect(joined.items.single.path, joined.path);
    expect(find.text('等待恢复'), findsNothing);
    expect(find.text('等待上传'), findsOneWidget);
  });
}
