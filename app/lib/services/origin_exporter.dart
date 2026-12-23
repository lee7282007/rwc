import 'dart:async';
import 'dart:io' show File;

import 'package:flutter/foundation.dart';
import 'package:photo_manager/photo_manager.dart';

import 'backup_issue_store.dart';
import 'resumable_upload_client.dart' show largeFileThresholdBytes;

/// Free space a large original needs beyond its own size before it is
/// exported: the export writes a full copy into tmp, and a phone pushed to
/// zero free space starts failing everything else too.
const int preflightMarginBytes = 512 * 1024 * 1024;

/// A copy of an asset's original that photo_manager already wrote into the
/// app's tmp (an export the app gave up on goes on, or stops half way).
@immutable
class OriginLeftover {
  const OriginLeftover(this.path, this.bytes);

  final String path;
  final int bytes;
}

/// What the native pre-flight probe knows about an asset's original.
@immutable
class OriginResourceInfo {
  const OriginResourceInfo({
    this.candidateSizes = const [],
    this.freeBytes,
    this.leftovers = const [],
  });

  /// Sizes of the resources the exporter may copy, in the order it tries
  /// them (an edited video's rendered full-size resource, then the original).
  final List<int> candidateSizes;

  /// The volume's available capacity for important usage, in bytes.
  final int? freeBytes;

  /// The app's own copies of this asset still in tmp: they take space the
  /// free-space figure leaves out.
  final List<OriginLeftover> leftovers;

  /// The size of the resource normally exported.
  int? get expectedSize => candidateSizes.isEmpty ? null : candidateSizes.first;

  int get leftoverBytes => leftovers.fold(0, (sum, l) => sum + l.bytes);

  /// Whether a leftover is as long as the original: photo_manager hands that
  /// copy back as is, so the export writes nothing new.
  bool get hasCompleteCopy =>
      leftovers.any((l) => candidateSizes.contains(l.bytes));

  static OriginResourceInfo? fromMap(Object? map) {
    if (map is! Map) return null;
    final free = map['freeBytes'];
    final sizes = map['candidateSizes'];
    final leftovers = map['leftovers'];
    return OriginResourceInfo(
      candidateSizes: sizes is List
          ? [
              for (final s in sizes)
                if (s is num && s > 0) s.toInt()
            ]
          : const [],
      freeBytes: free is num ? free.toInt() : null,
      leftovers: leftovers is List
          ? [
              for (final l in leftovers)
                if (l is Map && l['path'] is String && l['size'] is num)
                  OriginLeftover(
                      l['path'] as String, (l['size'] as num).toInt())
            ]
          : const [],
    );
  }
}

/// The platform calls the exporter needs, behind an interface so the
/// decisions can be tested without PhotoKit.
abstract class OriginExportBackend {
  /// Whether the original is on the phone (false: iCloud only; null: unknown).
  Future<bool?> isLocallyAvailable(AssetEntity asset);

  /// Resource sizes and free space, or null where the platform has no probe.
  Future<OriginResourceInfo?> resourceInfo(AssetEntity asset);

  /// Export the original to a file; [onProgress] reports iCloud download
  /// progress (0..1).
  Future<File?> load(
    AssetEntity asset, {
    required PMCancelToken cancelToken,
    void Function(double progress)? onProgress,
  });

  Future<void> cancel(PMCancelToken token);
  Future<void> clearFileCache();

  /// Delete an export that must not be used (it is shorter than the original).
  Future<void> discard(File file);
}

/// Outcome of [OriginExporter.export]: a file to upload, or why there is none.
@immutable
class OriginExportResult {
  const OriginExportResult.ok(File this.file, {this.bytes})
      : issueCode = null,
        detail = '',
        free = null;
  const OriginExportResult.issue(
    String this.issueCode, {
    required this.detail,
    this.bytes,
    this.free,
  }) : file = null;

  /// Nothing to record: the run was stopped, it is not the asset's fault.
  const OriginExportResult.skipped(this.detail)
      : file = null,
        issueCode = null,
        bytes = null,
        free = null;

  final File? file;

  /// A [BackupIssueCode] when the export failed for a reason worth showing.
  final String? issueCode;
  final String detail;

  /// Size of the original, when the pre-flight knew it.
  final int? bytes;

  /// Free space, for a [BackupIssueCode.noSpace] refusal.
  final int? free;
}

class _RunningExport {
  _RunningExport(this.future, this.token);
  final Future<File?> future;
  final PMCancelToken token;
}

class _Preflight {
  _Preflight(this.info, this.local, [this.result]);
  final OriginResourceInfo? info;
  final bool? local;

  /// Set when the export must not run now.
  final OriginExportResult? result;
}

enum _Ending { done, error, timedOut, stalled, stopped }

class _Outcome {
  _Outcome(this.ending, {this.file, this.error, this.progress = 0});
  final _Ending ending;
  final File? file;
  final Object? error;
  final double progress;
}

/// Materialises an asset's original for backup without wasting a run on it.
///
/// For videos, a pre-flight reads the original's size and the free space and
/// refuses at once when the copy cannot fit, and an iCloud-only original is
/// downloaded only in the foreground (with progress, and no short timeout),
/// never in the background handoff. A timed-out or stopped export has its
/// cancel token cancelled. PhotoKit can keep writing an origin video even
/// so, so an export still running is joined rather than started a second
/// time (and is never refused for the space its own copy takes), and the
/// photo_manager cache is only cleared when nothing runs. A copy such an
/// export left behind counts as the app's own space: a complete one is
/// reused, a partial one deleted before the space check refuses. The
/// handoff's short timeout is its own time box, not the asset's failure: an
/// export it cannot finish there (one it started, or the foreground run's it
/// joined) records nothing. Its token is cancelled like any other timeout;
/// the copy goes on only because photo_manager (3.9.0) cannot pass a cancel
/// to an origin export, which it writes through PHAssetResourceManager
/// `writeDataForAssetResource` with no request id to cancel (local and
/// iCloud alike), so the next foreground run joins it while the app lives.
/// Should a cancel ever reach that write, the next run simply exports
/// afresh. Finally the exported file must be as long as the original: a
/// cache hit on a half-written copy is discarded, never uploaded.
class OriginExporter {
  OriginExporter(this.backend, {this.log});

  final OriginExportBackend backend;
  final void Function(String message)? log;

  // Process-wide: two BackupService instances (a stopped run and its
  // successor, or the run and the handoff) must not export the same asset at
  // once — the second would get the first's half-written file.
  static final Map<String, _RunningExport> _running = {};

  /// Whether a native export of [assetId] has not finished yet.
  static bool isRunning(String assetId) => _running.containsKey(assetId);

  @visibleForTesting
  static void resetForTest() => _running.clear();

  /// Track a native export started elsewhere (a Live Photo's motion clip)
  /// under [key] until it really ends, so the cache is not cleared under it.
  static Future<File?> track(
    String key,
    PMCancelToken token,
    Future<File?> Function() start,
  ) {
    final future = Future<File?>.sync(start);
    final running = _RunningExport(future, token);
    _running[key] = running;
    future.then((_) {}, onError: (_) {}).whenComplete(() {
      if (identical(_running[key], running)) _running.remove(key);
    });
    return future;
  }

  Future<OriginExportResult> export(
    AssetEntity asset, {
    required Duration timeout,
    required bool foreground,
    Future<void>? stopped,
    void Function(double progress)? onDownloadProgress,
    Duration downloadStallTimeout = const Duration(minutes: 10),
  }) async {
    final isVideo = asset.type == AssetType.video;
    for (var pass = 1;; pass++) {
      OriginResourceInfo? info;
      bool? local;
      if (isVideo) {
        final pre = await _preflight(asset, foreground: foreground);
        if (pre.result != null) return pre.result!;
        info = pre.info;
        local = pre.local;
      }
      final joining = isRunning(asset.id);
      final downloading = isVideo && local == false && !joining;
      if (downloading) {
        log?.call('icloud download start id=${asset.id}');
        onDownloadProgress?.call(0);
      }

      final outcome = await _run(
        asset,
        timeout: downloading ? null : timeout,
        stall: downloading ? downloadStallTimeout : null,
        stopped: stopped,
        onProgress: downloading ? onDownloadProgress : null,
      );
      final bytes = info?.expectedSize;
      final pct = '${(outcome.progress * 100).round()}%';

      switch (outcome.ending) {
        case _Ending.stopped:
          return downloading
              ? OriginExportResult.issue(
                  BackupIssueCode.icloudDownload,
                  detail: 'iCloud download interrupted at $pct',
                  bytes: bytes,
                )
              : const OriginExportResult.skipped('run stopped');
        case _Ending.stalled:
          return OriginExportResult.issue(
            BackupIssueCode.icloudDownload,
            detail: 'iCloud download stalled at $pct',
            bytes: bytes,
          );
        case _Ending.timedOut:
          if (!foreground) {
            // The handoff's few seconds ran out: the next foreground run
            // exports it and records whatever really goes wrong. _run has
            // cancelled the token, but an origin export does not stop for
            // that (see the class doc), so that run joins this copy if it is
            // still being written, or starts a new export if it is not.
            return OriginExportResult.skipped(
                'left to the foreground: not exported within the handoff\'s '
                '${timeout.inSeconds}s');
          }
          return OriginExportResult.issue(
            BackupIssueCode.exportFailed,
            detail: 'export timed out after ${timeout.inSeconds}s',
            bytes: bytes,
          );
        case _Ending.error:
          final e = outcome.error!;
          var code = backupIssueCodeForExportError(e);
          if (downloading && code == BackupIssueCode.exportFailed) {
            code = BackupIssueCode.icloudUnavailable;
          }
          final leftovers = info?.leftovers ?? const <OriginLeftover>[];
          if (code == BackupIssueCode.noSpace &&
              leftovers.isNotEmpty &&
              !isRunning(asset.id)) {
            // A copy the pre-flight took for reusable was not handed back
            // (photo_manager names its copies by modification date too), so
            // it only held space: drop it, or every later try fails the same.
            await _discardLeftovers(asset, leftovers);
          }
          return OriginExportResult.issue(code, detail: '$e', bytes: bytes);
        case _Ending.done:
          break;
      }

      final file = outcome.file;
      if (file == null || !await file.exists()) {
        if (pass == 1) {
          log?.call('export path stale id=${asset.id}, re-exporting');
          if (_running.isEmpty) await _quiet(backend.clearFileCache);
          continue;
        }
        return OriginExportResult.issue(
          BackupIssueCode.exportFailed,
          detail: 'export returned no file',
          bytes: bytes,
        );
      }

      final sizes = info?.candidateSizes ?? const <int>[];
      if (isVideo && sizes.isNotEmpty) {
        final length = await file.length();
        if (!sizes.contains(length)) {
          log?.call('truncated export id=${asset.id} length=$length '
              'expected=${sizes.first}, discarding');
          await _quiet(() => backend.discard(file));
          if (pass == 1) continue;
          return OriginExportResult.issue(
            BackupIssueCode.truncatedExport,
            detail: 'exported $length of ${sizes.first} bytes',
            bytes: sizes.first,
          );
        }
      }
      return OriginExportResult.ok(file, bytes: bytes);
    }
  }

  /// Probe a video's original and decide whether to export it now.
  ///
  /// An export of the asset that is still running is joined whatever the
  /// numbers say: its own copy is part of the space the probe sees as used.
  /// Otherwise the copies of this asset the app already holds are counted
  /// as its own space: a complete one is handed back by photo_manager, so
  /// nothing new needs room; anything else can never be used, and is
  /// deleted (then the space probed once more) before refusing for space.
  Future<_Preflight> _preflight(
    AssetEntity asset, {
    required bool foreground,
  }) async {
    for (var probe = 1;; probe++) {
      final info =
          await _quiet<OriginResourceInfo?>(() => backend.resourceInfo(asset));
      final local =
          await _quiet<bool?>(() => backend.isLocallyAvailable(asset));
      if (isRunning(asset.id)) return _Preflight(info, local);

      final size = info?.expectedSize;
      final free = info?.freeBytes;
      final large = size != null && size >= largeFileThresholdBytes;
      final ready = info?.hasCompleteCopy ?? false;
      if (large &&
          free != null &&
          !ready &&
          free < size + preflightMarginBytes) {
        final leftovers = info!.leftovers;
        if (probe == 1 && leftovers.isNotEmpty) {
          log?.call('preflight id=${asset.id} free=$free: discarding '
              '${leftovers.length} unusable copies '
              '(${info.leftoverBytes} bytes) and probing again');
          await _discardLeftovers(asset, leftovers);
          continue;
        }
        return _Preflight(
          info,
          local,
          OriginExportResult.issue(
            BackupIssueCode.noSpace,
            detail: 'free=$free need=${size + preflightMarginBytes}',
            bytes: size,
            free: free,
          ),
        );
      }
      if (local == false && !foreground) {
        return _Preflight(
          info,
          local,
          OriginExportResult.issue(
            BackupIssueCode.icloudDownload,
            detail: 'pending: the background handoff does not download '
                'originals from iCloud',
            bytes: size,
          ),
        );
      }
      return _Preflight(info, local);
    }
  }

  Future<void> _discardLeftovers(
    AssetEntity asset,
    List<OriginLeftover> leftovers,
  ) async {
    for (final l in leftovers) {
      log?.call('discard leftover id=${asset.id} bytes=${l.bytes}');
      await _quiet(() => backend.discard(File(l.path)));
    }
  }

  Future<_Outcome> _run(
    AssetEntity asset, {
    Duration? timeout,
    Duration? stall,
    Future<void>? stopped,
    void Function(double progress)? onProgress,
  }) async {
    final done = Completer<_Outcome>();
    var progress = 0.0;
    Timer? stallTimer;
    void finish(_Outcome o) {
      if (!done.isCompleted) done.complete(o);
    }

    void armStall() {
      if (stall == null) return;
      stallTimer?.cancel();
      stallTimer = Timer(
          stall, () => finish(_Outcome(_Ending.stalled, progress: progress)));
    }

    final running = _running[asset.id] ??
        _start(asset, (p) {
          progress = p;
          onProgress?.call(p);
          armStall();
        });
    running.future.then(
      (f) => finish(_Outcome(_Ending.done, file: f, progress: progress)),
      onError: (Object e) =>
          finish(_Outcome(_Ending.error, error: e, progress: progress)),
    );
    final timer = timeout == null
        ? null
        : Timer(timeout,
            () => finish(_Outcome(_Ending.timedOut, progress: progress)));
    armStall();
    stopped?.then((_) => finish(_Outcome(_Ending.stopped, progress: progress)));

    final outcome = await done.future;
    timer?.cancel();
    stallTimer?.cancel();
    if (outcome.ending != _Ending.done && outcome.ending != _Ending.error) {
      log?.call('export ${outcome.ending.name} id=${asset.id}, cancelling');
      await _quiet(() => backend.cancel(running.token));
    }
    return outcome;
  }

  _RunningExport _start(AssetEntity asset, void Function(double) onProgress) {
    final token = PMCancelToken(debugLabel: asset.id);
    final future = Future<File?>.sync(
      () => backend.load(asset, cancelToken: token, onProgress: onProgress),
    );
    final running = _RunningExport(future, token);
    _running[asset.id] = running;
    future.then((_) {}, onError: (_) {}).whenComplete(() {
      if (identical(_running[asset.id], running)) _running.remove(asset.id);
    });
    return running;
  }

  static Future<T?> _quiet<T>(Future<T> Function() op) async {
    try {
      return await op();
    } catch (_) {
      return null;
    }
  }
}
