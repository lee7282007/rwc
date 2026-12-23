import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'app_logger.dart';
import 'backup_issue_store.dart';
import 'node_credentials.dart';

class IosBackgroundUploadRequest {
  final String serverUrl;
  final String? deviceId;
  final String assetId;
  final File file;
  final String filename;
  final String takenAt;
  final String checksum;
  final String localAlbums;

  const IosBackgroundUploadRequest({
    required this.serverUrl,
    required this.deviceId,
    required this.assetId,
    required this.file,
    required this.filename,
    required this.takenAt,
    required this.checksum,
    required this.localAlbums,
  });

  Map<String, Object?> toJson() => {
        'serverUrl': serverUrl,
        'deviceId': deviceId,
        'assetId': assetId,
        'filePath': file.path,
        'filename': filename,
        'takenAt': takenAt,
        'checksum': checksum,
        'localAlbums': localAlbums,
        // The device credential, not the account token: the native session
        // uploads while the app is suspended and cannot refresh anything, and
        // this credential does not expire.
        'deviceToken': NodeCredentials.deviceToken,
      };
}

/// What one drain of the native session found: the ids that finished, and
/// each failed id's ledger code (`http_503` for a refusal the session could
/// not read the body of; 移动硬盘状态提醒).
@immutable
class NativeUploadDrain {
  const NativeUploadDrain({
    this.completed = const [],
    this.failedCodes = const {},
  });
  final List<String> completed;
  final Map<String, String> failedCodes;
}

class IosBackgroundUploadService {
  @visibleForTesting
  static const channel = MethodChannel('renwocun/background_upload');

  static const _queuedKey = 'queued_backup_ids';
  static const _backedUpKey = 'backed_up_ids';
  static const _chunkSourcesDir = 'chunk_sources';

  String _stagedName(String assetId) =>
      assetId.replaceAll(RegExp(r'[^A-Za-z0-9._-]'), '_');

  Future<Directory> _chunkSourcesDirectory() async {
    final base = await getApplicationSupportDirectory();
    final dir = Directory('${base.path}/$_chunkSourcesDir');
    if (!await dir.exists()) await dir.create(recursive: true);
    return dir;
  }

  /// Move [file] out of the purgeable tmp dir into persistent Application
  /// Support storage. The native chunked uploader reads the source repeatedly
  /// over a long background upload; iOS reclaims tmp under storage pressure
  /// (fatal on a nearly-full device — "file doesn't exist"), but never purges
  /// Application Support. Returns the new path, or the original on failure.
  Future<String> stageChunkSource(File file, String assetId) async {
    try {
      final dir = await _chunkSourcesDirectory();
      final name = file.path.split('/').last;
      final ext = name.contains('.') ? '.${name.split('.').last}' : '';
      final dest = '${dir.path}/${_stagedName(assetId)}$ext';
      try {
        final moved = await file.rename(dest); // cheap move within the volume
        return moved.path;
      } catch (_) {
        final copied = await file.copy(dest); // cross-volume fallback
        try {
          await file.delete();
        } catch (_) {}
        return copied.path;
      }
    } catch (e) {
      appLog('ios-upload', 'stage source failed id=$assetId err=$e');
      return file.path; // degrade to the old tmp path
    }
  }

  Future<void> _deleteStagedSource(String assetId) async {
    try {
      final dir = await _chunkSourcesDirectory();
      final prefix = _stagedName(assetId);
      await for (final e in dir.list()) {
        if (e is File && e.path.split('/').last.startsWith(prefix)) {
          try {
            await e.delete();
          } catch (_) {}
        }
      }
    } catch (_) {}
  }

  /// Delete staged sources whose asset is no longer queued — orphans from
  /// interrupted runs — so persistent staging can't accumulate on disk.
  Future<void> sweepOrphanChunkSources() async {
    try {
      final queued = (await queuedAssetIds()).map(_stagedName).toSet();
      final dir = await _chunkSourcesDirectory();
      await for (final e in dir.list()) {
        if (e is! File) continue;
        final base = e.path.split('/').last;
        if (!queued.any(base.startsWith)) {
          try {
            await e.delete();
          } catch (_) {}
        }
      }
    } catch (_) {}
  }

  Future<void> enqueuePhotoUpload(IosBackgroundUploadRequest request) async {
    await channel.invokeMethod<void>('enqueuePhotoUpload', request.toJson());
    await _markQueued(request.assetId);
  }

  /// Hand a large file to the native chunked background uploader. The system
  /// session keeps uploading 32 MB chunks while the app is locked, suspended
  /// or even terminated; results come back through the usual drain calls.
  Future<void> enqueueChunkedUpload({
    required String serverUrl,
    required String? deviceId,
    required String assetId,
    required String filePath,
    required String uploadId,
    required int size,
    required int offset,
  }) async {
    await channel.invokeMethod<void>('enqueueChunkedUpload', {
      'serverUrl': serverUrl,
      'deviceId': deviceId,
      'deviceToken': NodeCredentials.deviceToken,
      'assetId': assetId,
      'filePath': filePath,
      'uploadId': uploadId,
      'size': size,
      'offset': offset,
    });
    await _markQueued(assetId);
  }

  Future<void> _markQueued(String assetId) async {
    final prefs = await SharedPreferences.getInstance();
    final queued = prefs.getStringList(_queuedKey)?.toSet() ?? <String>{};
    queued.add(assetId);
    await prefs.setStringList(_queuedKey, queued.toList());
  }

  /// Called by the native session the moment an upload finishes or fails.
  ///
  /// Completion used to be discovered only by polling every four seconds,
  /// on top of the background session's own scheduling delay — a photo could
  /// sit uploaded for ten-odd seconds before its tile showed the checkmark.
  /// The poll stays as the fallback for results that land while suspended.
  static void listenForCompletions(
      void Function(String event, String assetId) onEvent) {
    channel.setMethodCallHandler((call) async {
      if (call.method == 'uploadCompleted' || call.method == 'uploadFailed') {
        onEvent(call.method, call.arguments as String? ?? '');
      }
    });
  }

  static void stopListening() => channel.setMethodCallHandler(null);

  Future<List<String>> drainCompletedUploads() async =>
      (await drainUploads()).completed;

  /// Take what the native session finished and failed since the last drain:
  /// completions go into the backed-up set, failures into the ledger with
  /// their reason, and both leave the queue.
  Future<NativeUploadDrain> drainUploads() async {
    final raw = await channel.invokeMethod<List<dynamic>>(
      'drainCompletedAssetIds',
    );
    final failedRaw = await channel.invokeMethod<List<dynamic>>(
      'drainFailedAssetIds',
    );
    final completed =
        (raw ?? const <dynamic>[]).whereType<String>().toSet().toList();
    final failed =
        (failedRaw ?? const <dynamic>[]).whereType<String>().toSet().toList();
    if (completed.isEmpty && failed.isEmpty) {
      return NativeUploadDrain(completed: completed);
    }
    final failedCodes = <String, String>{};

    final issues = BackupIssueStore();
    if (completed.isNotEmpty) {
      appLog('ios-upload', '后台上传完成 ${completed.length} 个');
      await issues.clear(completed);
    }
    if (failed.isNotEmpty) {
      appLog('ios-upload', '后台上传失败 ${failed.length} 个: $failed');
      Map<dynamic, dynamic>? details;
      try {
        details = await channel
            .invokeMethod<Map<dynamic, dynamic>>('drainFailureDetails');
        details?.forEach((k, v) => appLog('ios-upload', '失败详情 $k: $v'));
      } catch (_) {
        // Older native side without drainFailureDetails — ids alone still help.
      }
      // Keep the reason, so the grid can say why the item is not backed up.
      for (final id in failed) {
        final detail = details?[id]?.toString() ?? '';
        final parsed = parseNativeUploadFailure(detail);
        failedCodes[id] = parsed.code;
        await issues.record(
          id,
          code: parsed.code,
          detail: detail.isEmpty ? 'background upload failed' : detail,
          bytes: parsed.size,
          sent: parsed.sent,
        );
      }
    }

    final prefs = await SharedPreferences.getInstance();
    if (completed.isNotEmpty) {
      final backedUp = prefs.getStringList(_backedUpKey)?.toSet() ?? <String>{};
      backedUp.addAll(completed);
      await prefs.setStringList(_backedUpKey, backedUp.toList());
    }

    final queued = prefs.getStringList(_queuedKey)?.toSet() ?? <String>{};
    queued.removeAll(completed);
    queued.removeAll(failed);
    await prefs.setStringList(_queuedKey, queued.toList());

    // Reclaim the persistent staged source for anything that finished (done or
    // failed). A failure re-exports fresh on the next run, so keeping the old
    // staged copy would only waste space on an already-full device.
    for (final id in [...completed, ...failed]) {
      await _deleteStagedSource(id);
    }
    return NativeUploadDrain(completed: completed, failedCodes: failedCodes);
  }

  /// Version of the installed app, as `0.2.1 (65)`.
  ///
  /// Read from the platform bundle, not a Dart constant: the point of showing
  /// it is to confirm which build is actually on the phone, and a constant can
  /// disagree with the binary that shipped. Returns an empty string when the
  /// platform can't answer (older build, non-iOS).
  Future<String> appVersion() async {
    try {
      final info = await channel.invokeMapMethod<String, dynamic>('appVersion');
      final version = (info?['version'] as String?)?.trim() ?? '';
      final build = (info?['build'] as String?)?.trim() ?? '';
      if (version.isEmpty && build.isEmpty) return '';
      if (build.isEmpty) return version;
      if (version.isEmpty) return build;
      return '$version ($build)';
    } catch (_) {
      return '';
    }
  }

  /// Keep the screen awake while a foreground backup run is active.
  Future<void> setIdleTimerDisabled(bool disabled) async {
    await channel.invokeMethod<void>(
      'setIdleTimerDisabled',
      {'disabled': disabled},
    );
  }

  Future<Set<String>> queuedAssetIds() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getStringList(_queuedKey)?.toSet() ?? <String>{};
  }

  Future<void> removeQueued(String assetId) async {
    final prefs = await SharedPreferences.getInstance();
    final queued = prefs.getStringList(_queuedKey)?.toSet() ?? <String>{};
    if (queued.remove(assetId)) {
      await prefs.setStringList(_queuedKey, queued.toList());
    }
  }
}
