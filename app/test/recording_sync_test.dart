import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_store.dart';
import 'package:rwc_app/services/recording_sync.dart';
import 'package:rwc_app/services/recording_upload_client.dart';
import 'package:rwc_app/services/recording_uploader.dart';
import 'package:rwc_app/services/segmented_recorder.dart';

import 'segmented_recorder_test.dart'
    show FakeBackend, FakeKeepAlive, FakeMerger;

/// A node behind a network that can be cut: uploads fail while [down], and
/// while [failNext] counts down.
class FlakyClient implements RecordingUploadClient {
  bool down = false;
  int failNext = 0;
  final List<String> attempts = [];
  final List<String> titles = [];

  /// Holds each upload until completed, when set.
  Completer<void>? gate;

  @override
  Future<UploadOutcome> upload(Recording r) async {
    attempts.add(r.id);
    titles.add(r.title);
    await gate?.future;
    if (down) return const UploadOutcome(ok: false);
    if (failNext > 0) {
      failNext--;
      return const UploadOutcome(ok: false);
    }
    return UploadOutcome(ok: true, remoteId: 'node-${r.id}');
  }
}

Recording rec(String id, {UploadStatus status = UploadStatus.pending}) =>
    Recording(
        id: id,
        filename: '$id.m4a',
        path: '/tmp/$id.m4a',
        durationMs: 1,
        createdAt: DateTime.utc(2026),
        status: status,
        checksum: 'c-$id');

/// Waits, in real time, until [done] holds (or a few seconds pass).
Future<void> until(bool Function() done) async {
  for (var i = 0; i < 300 && !done(); i++) {
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory root;
  late RecordingStore store;
  late FlakyClient client;
  late FakeMerger merger;
  late SegmentedRecorder recorder;
  late DateTime clock;
  final syncs = <RecordingSync>[];

  RecordingSync sync({
    List<Duration> retryDelays = defaultRetryDelays,
    Duration probeInterval = const Duration(hours: 1),
    Future<bool> Function()? probe,
    Future<void> Function(Recording r)? renameRemote,
    Set<String> held = const {},
  }) {
    final s = RecordingSync(
      store: store,
      recorder: recorder,
      retryDelays: retryDelays,
      probeInterval: probeInterval,
      now: () => clock,
    );
    syncs.add(s);
    held.forEach(s.hold);
    s.attach(RecordingUploader(store, client),
        probe: probe, renameRemote: renameRemote);
    return s;
  }

  setUp(() async {
    SharedPreferences.setMockInitialValues({});
    root = await Directory.systemTemp.createTemp('recsync');
    store = RecordingStore();
    await store.load();
    client = FlakyClient();
    merger = FakeMerger();
    recorder = SegmentedRecorder(
      backend: FakeBackend(),
      merger: merger,
      store: store,
      keepAlive: FakeKeepAlive(),
      root: () async => root,
      segmentLength: const Duration(hours: 1),
      now: () => clock,
    );
    clock = DateTime.utc(2026, 12, 7, 9);
  });
  tearDown(() async {
    for (final s in syncs) {
      s.dispose();
    }
    syncs.clear();
    await root.delete(recursive: true);
  });

  test('a failed upload waits longer each time, then goes through', () async {
    await store.add(rec('a'));
    client.failNext = 2;
    final s = sync();
    await s.run();

    expect(store.byId('a')!.status, UploadStatus.failed);
    expect(s.retryAt('a'), clock.add(defaultRetryDelays[0]));

    // Not yet due: not tried.
    await s.run();
    expect(client.attempts, ['a']);

    clock = clock.add(defaultRetryDelays[0]);
    await s.run();
    expect(client.attempts, ['a', 'a']);
    expect(s.retryAt('a'), clock.add(defaultRetryDelays[1]));
    expect(s.failures('a'), 2);

    clock = clock.add(defaultRetryDelays[1]);
    await s.run();
    expect(store.byId('a')!.status, UploadStatus.uploaded);
    expect(store.byId('a')!.remoteId, 'node-a');
    expect(s.retryAt('a'), isNull);
    expect(s.failures('a'), 0);
  });

  test('the waits stop growing at the last one', () async {
    await store.add(rec('a'));
    client.down = true;
    final s = sync(retryDelays: const [
      Duration(seconds: 1),
      Duration(seconds: 2),
    ]);
    await s.run();
    for (var i = 0; i < 3; i++) {
      clock = s.retryAt('a')!;
      await s.run();
    }
    expect(s.failures('a'), 4);
    expect(s.retryAt('a'), clock.add(const Duration(seconds: 2)));
  });

  test('retries on its own, without anyone pressing anything', () async {
    await store.add(rec('a'));
    client.failNext = 2;
    // A real clock here: the retry timer has to fire by itself.
    clock = DateTime.now();
    final s = RecordingSync(
      store: store,
      recorder: recorder,
      retryDelays: const [Duration(milliseconds: 10)],
    );
    syncs.add(s);
    s.attach(RecordingUploader(store, client));

    await until(() => store.byId('a')!.status == UploadStatus.uploaded);
    expect(store.byId('a')!.status, UploadStatus.uploaded);
    expect(client.attempts, ['a', 'a', 'a']);
  });

  test('coming back to the foreground tries again without waiting', () async {
    await store.add(rec('a'));
    client.failNext = 1;
    final s = sync();
    await s.run();
    expect(store.byId('a')!.status, UploadStatus.failed);

    await s.kick();
    expect(store.byId('a')!.status, UploadStatus.uploaded);
  });

  test('when the network comes back the upload goes at once', () async {
    await store.add(rec('a'));
    client.down = true;
    var reachable = false;
    final s = sync(
      // Far off: only the network coming back can bring the retry forward.
      retryDelays: const [Duration(hours: 1)],
      probeInterval: const Duration(milliseconds: 10),
      probe: () async => reachable,
    );
    await s.run();
    expect(store.byId('a')!.status, UploadStatus.failed);
    expect(s.offline, isTrue);

    client.down = false;
    reachable = true;
    await until(() => store.byId('a')!.status == UploadStatus.uploaded);
    expect(store.byId('a')!.status, UploadStatus.uploaded);
    expect(s.offline, isFalse);
  });

  test('a node that answers but refuses does not loop on the probe', () async {
    await store.add(rec('a'));
    client.down = true;
    final s = sync(
      retryDelays: const [Duration(hours: 1)],
      probeInterval: const Duration(milliseconds: 10),
      probe: () async => true,
    );
    await s.run();
    await Future<void>.delayed(const Duration(milliseconds: 100));
    expect(s.offline, isFalse);
    expect(client.attempts, ['a']);
  });

  test('a recording being named is held back until it has its name', () async {
    await store.add(rec('a'));
    final s = sync(held: {'a'});
    await s.run();
    expect(client.attempts, isEmpty);

    await store.rename('a', '周会');
    s.release('a');
    await until(() => store.byId('a')!.status == UploadStatus.uploaded);
    expect(client.titles, ['周会']);
  });

  test('renamed while uploading: the node file is renamed after', () async {
    await store.add(rec('a'));
    client.gate = Completer<void>();
    final renamed = <String>[];
    final s = sync(renameRemote: (r) async => renamed.add(r.title));
    final pass = s.run();
    await until(() => client.attempts.isNotEmpty);
    expect(s.activeId, 'a');
    await store.rename('a', '客户沟通');
    client.gate!.complete();
    await pass;

    expect(client.titles, ['会议']);
    expect(renamed, ['客户沟通']);
    expect(store.byId('a')!.title, '客户沟通');
  });

  test('a stopped meeting is joined, then uploaded, in the background',
      () async {
    await recorder.start();
    await recorder.rollSegment();
    final stopped = (await recorder.stop())!;
    expect(stopped.status, UploadStatus.processing);

    final s = sync();
    await s.run();
    final done = store.byId(stopped.id)!;
    expect(merger.calls, hasLength(1));
    expect(done.status, UploadStatus.uploaded);
    expect(done.checksum, hasLength(64));
    expect(client.attempts, [stopped.id]);
  });

  test('a join that fails is retried later, like an upload', () async {
    await recorder.start();
    final stopped = (await recorder.stop())!;
    merger.fail = true;
    final s = sync();
    await s.run();
    expect(store.byId(stopped.id)!.status, UploadStatus.processing);
    expect(s.retryAt(stopped.id), isNotNull);
    expect(client.attempts, isEmpty);

    merger.fail = false;
    clock = s.retryAt(stopped.id)!;
    await s.run();
    expect(store.byId(stopped.id)!.status, UploadStatus.uploaded);
  });

  test('the meeting being recorded is left alone', () async {
    final live = await recorder.start();
    final s = sync();
    await s.run();
    expect(merger.calls, isEmpty);
    expect(store.byId(live.id)!.status, UploadStatus.recording);
    await recorder.stop();
  });

  test('calls during a pass are not lost', () async {
    await store.add(rec('a'));
    client.gate = Completer<void>();
    final s = sync();
    final first = s.run();
    await until(() => client.attempts.isNotEmpty);
    await store.add(rec('b'));
    final second = s.run();
    client.gate!.complete();
    await Future.wait([first, second]);
    expect(client.attempts.toSet(), {'a', 'b'});
    expect(store.byId('b')!.status, UploadStatus.uploaded);
  });
}
