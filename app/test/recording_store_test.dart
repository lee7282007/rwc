import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_store.dart';

Recording rec(String id, {UploadStatus status = UploadStatus.pending}) =>
    Recording(
      id: id,
      filename: '$id.m4a',
      path: '/tmp/$id.m4a',
      durationMs: 1000,
      createdAt: DateTime.utc(2026, 6, 23),
      status: status,
      checksum: 'sum-$id',
    );

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  test('add then load returns the recording', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));

    final store2 = RecordingStore();
    await store2.load();
    expect(store2.all.length, 1);
    expect(store2.all.first.id, 'a');
  });

  test('setStatus updates status and checksum', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    await store.setStatus('a', UploadStatus.uploaded, checksum: 'final');
    expect(store.all.first.status, UploadStatus.uploaded);
    expect(store.all.first.checksum, 'final');
  });

  test('remove deletes the recording', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    await store.remove('a');
    expect(store.all, isEmpty);
  });

  test('all is newest-first by createdAt', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(Recording(
        id: 'old',
        filename: 'o',
        path: 'o',
        durationMs: 1,
        createdAt: DateTime.utc(2026, 1, 1),
        status: UploadStatus.pending,
        checksum: 'o'));
    await store.add(Recording(
        id: 'new',
        filename: 'n',
        path: 'n',
        durationMs: 1,
        createdAt: DateTime.utc(2026, 12, 1),
        status: UploadStatus.pending,
        checksum: 'n'));
    expect(store.all.first.id, 'new');
  });

  test('upsert replaces by id and byId finds it', () async {
    final store = RecordingStore();
    await store.load();
    await store.upsert(rec('a'));
    await store.upsert(rec('a').copyWith(title: '周会'));
    expect(store.all.length, 1);
    expect(store.byId('a')!.title, '周会');
    expect(store.byId('zzz'), isNull);
  });

  test('rename persists', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    await store.rename('a', '季度复盘');
    final again = RecordingStore();
    await again.load();
    expect(again.byId('a')!.title, '季度复盘');
  });
}
