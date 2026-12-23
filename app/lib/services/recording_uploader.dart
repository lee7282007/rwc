import '../models/recording.dart';
import 'recording_store.dart';
import 'recording_upload_client.dart';

/// Moves recordings from the phone to the node, one at a time.
///
/// One attempt per call; trying again after a failure — with a growing
/// wait, on coming back to the foreground, when the network returns — is
/// RecordingSync's.
class RecordingUploader {
  final RecordingStore _store;
  final RecordingUploadClient _client;

  RecordingUploader(this._store, this._client);

  bool _running = false;
  bool get isRunning => _running;

  /// One upload attempt. True once the node has it. A recording still being
  /// recorded or joined is not ready and is left alone (false).
  Future<bool> uploadOne(String id) async {
    final target = _store.byId(id);
    if (target == null ||
        target.status == UploadStatus.recording ||
        target.status == UploadStatus.processing) {
      return false;
    }
    final out = await _client.upload(target);
    // Deleted while it uploaded: don't bring it back.
    final latest = _store.byId(id);
    if (latest == null) return out.ok;
    await _store.upsert(latest.copyWith(
      status: out.ok ? UploadStatus.uploaded : UploadStatus.failed,
      remoteId: out.remoteId,
      onNode: out.ok ? out.onNode : null,
    ));
    return out.ok;
  }

  /// Uploads everything waiting or failed, once each. Overlapping calls
  /// collapse into one pass.
  Future<void> uploadPending() async {
    if (_running) return;
    _running = true;
    try {
      final todo = _store.all
          .where((r) =>
              r.status == UploadStatus.pending ||
              r.status == UploadStatus.failed)
          .map((r) => r.id)
          .toList();
      for (final id in todo) {
        await uploadOne(id);
      }
    } finally {
      _running = false;
    }
  }
}
