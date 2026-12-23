import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/recording.dart';

void main() {
  final sample = Recording(
    id: 'r1',
    filename: '2026-06-23T10-00-00.m4a',
    path: '/tmp/recordings/2026-06-23T10-00-00.m4a',
    durationMs: 12345,
    createdAt: DateTime.utc(2026, 6, 23, 10, 0, 0),
    status: UploadStatus.pending,
    checksum: 'abc123',
  );

  test('toJson/fromJson round-trips all fields', () {
    final restored = Recording.fromJson(sample.toJson());
    expect(restored.id, sample.id);
    expect(restored.filename, sample.filename);
    expect(restored.path, sample.path);
    expect(restored.durationMs, sample.durationMs);
    expect(restored.createdAt, sample.createdAt);
    expect(restored.status, sample.status);
    expect(restored.checksum, sample.checksum);
  });

  test('copyWith changes only the given fields', () {
    final updated = sample.copyWith(status: UploadStatus.uploaded);
    expect(updated.status, UploadStatus.uploaded);
    expect(updated.id, sample.id);
    expect(updated.checksum, sample.checksum);
  });

  final t0 = DateTime.utc(2026, 10, 20, 6, 41);
  CaptureItem item(String id, CaptureKind kind, int minutes) => CaptureItem(
        id: id,
        kind: kind,
        path: '/a/$id',
        startedAt: t0.add(Duration(minutes: minutes)),
        durationMs: kind == CaptureKind.photo ? 0 : 60000,
        checksum: 'sum-$id',
      );

  // Meeting recordings carry a title, the phone's time zone, and what was
  // captured so far: audio segments, videos and photos.
  test('meeting fields round-trip', () {
    final r = sample.copyWith(
      status: UploadStatus.recording,
      title: '周会',
      items: [
        item('aud-000', CaptureKind.audio, 0),
        item('vid-000', CaptureKind.video, 5),
        item('pic-000', CaptureKind.photo, 6),
        item('aud-001', CaptureKind.audio, 7),
      ],
      tzOffsetMin: 480,
      recovered: true,
      remoteId: 'node-1',
    );
    final back = Recording.fromJson(r.toJson());
    expect(back.status, UploadStatus.recording);
    expect(back.title, '周会');
    expect(back.items, r.items);
    expect(back.segments, ['/a/aud-000', '/a/aud-001']);
    expect(back.tzOffsetMin, 480);
    expect(back.recovered, isTrue);
    expect(back.remoteId, 'node-1');
  });

  test('items are kept in the order they were captured', () {
    final r = sample.copyWith(items: [
      item('aud-001', CaptureKind.audio, 7),
      item('pic-000', CaptureKind.photo, 6),
      item('aud-000', CaptureKind.audio, 0),
    ]);
    expect(r.items.map((i) => i.id), ['aud-000', 'pic-000', 'aud-001']);
  });

  test('items that began together keep the order they were given', () {
    final r = sample.copyWith(items: [
      item('vid-000', CaptureKind.video, 3),
      item('pic-000', CaptureKind.photo, 3),
    ]);
    expect(r.items.map((i) => i.id), ['vid-000', 'pic-000']);
  });

  // Builds before items saved the segments of an unfinished meeting as a
  // plain list of paths. Such a meeting must still be put back together.
  test('a meeting interrupted under an older build keeps its segments', () {
    final old = Recording.fromJson({
      'id': 'rec-1',
      'filename': '',
      'path': '',
      'durationMs': 0,
      'createdAt': '2026-10-20T06:41:21.000Z',
      'status': 'recording',
      'checksum': '',
      'title': '会议',
      'segments': ['/r/seg-000.m4a', '/r/seg-001.m4a', '/r/seg-002.m4a'],
      'tzOffsetMin': 480,
    });
    expect(
        old.segments, ['/r/seg-000.m4a', '/r/seg-001.m4a', '/r/seg-002.m4a']);
    expect(old.items.map((i) => i.id), ['aud-000', 'aud-001', 'aud-002']);
    expect(old.items.every((i) => i.kind == CaptureKind.audio), isTrue);
    // Saved again, it is in the new shape and reads back the same.
    expect(Recording.fromJson(old.toJson()).items, old.items);
  });

  // Recordings saved by earlier builds have none of the new fields.
  test('a recording from an older build still loads', () {
    final old = Recording.fromJson({
      'id': 'r0',
      'filename': 'x.m4a',
      'path': '/x.m4a',
      'durationMs': 1000,
      'createdAt': '2026-06-23T10:00:00.000Z',
      'status': 'uploaded',
      'checksum': 'c',
    });
    expect(old.title, '会议');
    expect(old.items, isEmpty);
    expect(old.recovered, isFalse);
    expect(old.remoteId, isNull);
    expect(old.status, UploadStatus.uploaded);
  });

  test('what the node confirmed, and freeing, round-trip', () {
    final r = sample.copyWith(onNode: {'vid-000', 'pic-000'}, freed: true);
    final back = Recording.fromJson(r.toJson());
    expect(back.onNode, {'vid-000', 'pic-000'});
    expect(back.freed, isTrue);
    expect(Recording.fromJson(sample.toJson()).freed, isFalse);
    expect(Recording.fromJson(sample.toJson()).onNode, isEmpty);
  });

  // The phone's files may only go once the node holds every one of them.
  test('safe to free only when uploaded with every video and photo confirmed',
      () {
    final meeting = sample.copyWith(
      remoteId: 'node-1',
      items: [
        item('aud-000', CaptureKind.audio, 0),
        item('vid-000', CaptureKind.video, 5),
        item('pic-000', CaptureKind.photo, 6),
      ],
    );
    expect(meeting.safeToFree, isFalse, reason: 'still pending');
    final up = meeting.copyWith(status: UploadStatus.uploaded);
    expect(up.safeToFree, isFalse, reason: 'node confirmed nothing');
    expect(up.copyWith(onNode: {'vid-000'}).safeToFree, isFalse);
    expect(up.copyWith(onNode: {'vid-000', 'pic-000'}).safeToFree, isTrue);
    // A plain recording: the node checked the audio's checksum on upload.
    expect(
        sample
            .copyWith(status: UploadStatus.uploaded, remoteId: 'n')
            .safeToFree,
        isTrue);
    expect(sample.copyWith(status: UploadStatus.uploaded).safeToFree, isFalse,
        reason: 'no node id');
  });

  test('copyWith can clear nothing it was not asked to', () {
    final r = sample.copyWith(title: '周会', tzOffsetMin: 480);
    final r2 = r.copyWith(status: UploadStatus.uploaded);
    expect(r2.title, '周会');
    expect(r2.tzOffsetMin, 480);
    expect(r2.path, sample.path);
  });
}
