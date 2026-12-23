import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_store.dart';
import 'package:rwc_app/services/recording_upload_client.dart';
import 'package:rwc_app/services/recording_uploader.dart';

class FakeClient implements RecordingUploadClient {
  final bool result;
  final Set<String> onNode;
  final List<String> uploaded = [];
  FakeClient(this.result, {this.onNode = const {}});
  @override
  Future<UploadOutcome> upload(Recording r) async {
    uploaded.add(r.id);
    return UploadOutcome(
        ok: result, remoteId: result ? 'node-${r.id}' : null, onNode: onNode);
  }
}

/// The person deletes the recording while its upload is on the way.
class _DeletingClient implements RecordingUploadClient {
  final RecordingStore store;
  _DeletingClient(this.store);
  @override
  Future<UploadOutcome> upload(Recording r) async {
    await store.remove(r.id);
    return const UploadOutcome(ok: true, remoteId: 'node');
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

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  test('uploadOne marks uploaded on success', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    final up = RecordingUploader(store, FakeClient(true));
    await up.uploadOne('a');
    expect(store.all.first.status, UploadStatus.uploaded);
  });

  test('uploadOne marks failed on failure', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    final up = RecordingUploader(store, FakeClient(false));
    await up.uploadOne('a');
    expect(store.all.first.status, UploadStatus.failed);
  });

  test('uploadPending retries pending and failed, skips uploaded', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('p', status: UploadStatus.pending));
    await store.add(rec('f', status: UploadStatus.failed));
    await store.add(rec('u', status: UploadStatus.uploaded));
    final client = FakeClient(true);
    final up = RecordingUploader(store, client);
    await up.uploadPending();
    expect(client.uploaded..sort(), ['f', 'p']);
    expect(store.all.where((r) => r.status == UploadStatus.uploaded).length, 3);
  });

  test('a recording still being recorded is not uploaded', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('live', status: UploadStatus.recording));
    final client = FakeClient(true);
    await RecordingUploader(store, client).uploadPending();
    expect(client.uploaded, isEmpty);
  });

  test('a recording still being joined is not uploaded', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('j', status: UploadStatus.processing));
    final client = FakeClient(true);
    expect(await RecordingUploader(store, client).uploadOne('j'), isFalse);
    expect(client.uploaded, isEmpty);
  });

  test('a recording deleted while it uploads stays deleted', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    final client = _DeletingClient(store);
    expect(await RecordingUploader(store, client).uploadOne('a'), isTrue);
    expect(store.byId('a'), isNull);
  });

  test('the node id is kept after upload', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    await RecordingUploader(store, FakeClient(true)).uploadOne('a');
    expect(store.byId('a')!.remoteId, 'node-a');
  });

  test('what the node confirmed is kept after upload', () async {
    final store = RecordingStore();
    await store.load();
    await store.add(rec('a'));
    await RecordingUploader(store, FakeClient(true, onNode: {'vid-000'}))
        .uploadOne('a');
    expect(store.byId('a')!.onNode, {'vid-000'});
  });
}
