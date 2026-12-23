import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_cleanup.dart';
import 'package:rwc_app/services/recording_store.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory dir;
  late RecordingStore store;
  late RecordingCleanup cleanup;
  final t0 = DateTime.utc(2026, 10, 20, 6, 41);

  setUp(() async {
    SharedPreferences.setMockInitialValues({});
    dir = await Directory.systemTemp.createTemp('cleanup');
    store = RecordingStore();
    await store.load();
    cleanup = RecordingCleanup(store);
  });
  tearDown(() => dir.delete(recursive: true));

  /// A meeting with 1000 bytes of audio, a 3000-byte video and a 500-byte
  /// photo on the phone.
  Future<Recording> meeting(String id,
      {UploadStatus status = UploadStatus.uploaded,
      Set<String> onNode = const {'vid-000', 'pic-000'}}) async {
    final media = Directory(p.join(dir.path, '$id-media'))..createSync();
    File write(String path, int n) =>
        File(path)..writeAsBytesSync(List.filled(n, 1));
    final audio = write(p.join(dir.path, '$id.m4a'), 1000);
    final video = write(p.join(media.path, 'vid-000.mov'), 3000);
    final photo = write(p.join(media.path, 'pic-000.jpg'), 500);
    final r = Recording(
      id: id,
      filename: '$id.m4a',
      path: audio.path,
      durationMs: 60000,
      createdAt: t0,
      status: status,
      checksum: 'c',
      remoteId: status == UploadStatus.uploaded ? 'node-$id' : null,
      onNode: onNode,
      items: [
        CaptureItem(
            id: 'aud-000',
            kind: CaptureKind.audio,
            path: audio.path,
            startedAt: t0,
            durationMs: 60000),
        CaptureItem(
            id: 'vid-000',
            kind: CaptureKind.video,
            path: video.path,
            startedAt: t0.add(const Duration(seconds: 20)),
            checksum: 'v'),
        CaptureItem(
            id: 'pic-000',
            kind: CaptureKind.photo,
            path: photo.path,
            startedAt: t0.add(const Duration(seconds: 30)),
            checksum: 'q'),
      ],
    );
    await store.add(r);
    return r;
  }

  test('a meeting the node holds is freed and stays listed', () async {
    final r = await meeting('m1');
    expect(RecordingCleanup.localBytes(r), 4500);

    expect(await cleanup.free(r), 4500);
    expect(File(r.path).existsSync(), isFalse);
    for (final i in r.items) {
      expect(File(i.path).existsSync(), isFalse, reason: i.id);
    }
    // The emptied media folder goes too.
    expect(Directory(p.join(dir.path, 'm1-media')).existsSync(), isFalse);
    final after = store.byId('m1')!;
    expect(after.freed, isTrue);
    expect(after.status, UploadStatus.uploaded);
    expect(after.remoteId, 'node-m1');
  });

  test('nothing is freed that the node has not confirmed', () async {
    final pending = await meeting('p', status: UploadStatus.pending);
    final partial = await meeting('q', onNode: {'pic-000'});
    expect(await cleanup.free(pending), 0);
    expect(await cleanup.free(partial), 0);
    for (final r in [pending, partial]) {
      expect(RecordingCleanup.localBytes(r), 4500, reason: r.id);
      expect(store.byId(r.id)!.freed, isFalse);
    }
  });

  test('freeing all takes only the freeable ones, and says how much', () async {
    await meeting('a');
    await meeting('b');
    await meeting('c', status: UploadStatus.failed);

    final (list, bytes) = cleanup.freeable();
    expect(list.map((r) => r.id).toSet(), {'a', 'b'});
    expect(bytes, 9000);

    expect(await cleanup.freeAll(), 9000);
    expect(cleanup.freeable().$1, isEmpty);
    expect(store.byId('c')!.freed, isFalse);
  });

  test('auto-freeing after a sync is off until turned on', () async {
    await meeting('a');
    expect(await RecordingCleanup.autoFree(), isFalse);
    expect(await cleanup.freeAfterSync(), 0);
    expect(store.byId('a')!.freed, isFalse);

    await RecordingCleanup.setAutoFree(true);
    expect(await cleanup.freeAfterSync(), 4500);
    expect(store.byId('a')!.freed, isTrue);
  });
}
