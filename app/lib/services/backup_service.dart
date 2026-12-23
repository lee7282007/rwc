import 'dart:async';
import 'dart:collection' show ListQueue;
import 'dart:io' show Directory, File, Platform;
import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:shared_preferences/shared_preferences.dart';
import '../models/local_album.dart';
import 'app_logger.dart';
import 'burst_index.dart';
import 'document_index.dart';
import 'file_hash.dart';
import 'backup_issue_store.dart';
import 'node_credentials.dart';
import 'ios_background_upload_service.dart';
import 'origin_exporter.dart';
import 'relay_cert_status.dart';
import 'resumable_upload_client.dart';
import 'storage_health_status.dart';

/// Cap on queued-but-not-yet-uploaded items. Every queued item holds a staged
/// full-size copy on disk until the system uploads it, so an unbounded queue
/// can eat many GB of phone storage. The feeder pauses at this depth.
// Kept deliberately low: each pending chunked video now holds a persistent
// staged source copy (moved out of the purgeable tmp dir), so an unbounded
// queue could fill a nearly-full device. The native session drains these
// continuously, so a tiny buffer is plenty.
const int maxPendingBackgroundUploads = 5;

/// Delete stale photo_manager export-cache files (tmp/.image, tmp/.video,
/// tmp/.file). Anything older than [maxAge] is an orphan from an interrupted
/// run — live uploads never keep a source file around that long.
/// Returns the number of files deleted.
Future<int> sweepStaleExportCache({
  Directory? root,
  Duration maxAge = const Duration(hours: 48),
}) async {
  final base = root ?? Directory.systemTemp;
  final cutoff = DateTime.now().subtract(maxAge);
  var deleted = 0;
  for (final sub in const ['.image', '.video', '.file']) {
    final dir = Directory('${base.path}/$sub');
    if (!await dir.exists()) continue;
    await for (final entry in dir.list()) {
      if (entry is! File) continue;
      try {
        final stat = await entry.stat();
        if (stat.modified.isBefore(cutoff)) {
          await entry.delete();
          deleted++;
        }
      } catch (_) {}
    }
  }
  return deleted;
}

/// Order the backup queue so thousands of quick photo uploads are not stuck
/// behind a handful of multi-hundred-MB videos: images first (original
/// order), then videos shortest-first.
/// Upload strictly in capture-time order (newest first), photos and videos
/// interleaved. This matches the timeline grid's default sort, so the
/// current-item ring travels through the grid predictably and the user can
/// see exactly where backup is up to. (Ties keep their input order.)
List<AssetEntity> orderAssetsForBackup(List<AssetEntity> assets) {
  final indexed = [
    for (var i = 0; i < assets.length; i++) (i, assets[i]),
  ];
  // Newest first; ties fall back to the original order (stable sort) so equal
  // timestamps don't shuffle between runs.
  indexed.sort((a, b) {
    final byTime = b.$2.createDateTime.compareTo(a.$2.createDateTime);
    return byTime != 0 ? byTime : a.$1.compareTo(b.$1);
  });
  return [for (final e in indexed) e.$2];
}

/// Whether [path] is a photo_manager iOS export-cache copy that we own and
/// may delete after upload. Never matches Android, where the resolved path is
/// the user's actual media file.
bool iosBackupTempFileDeletable(String path) =>
    path.contains('/tmp/.image/') ||
    path.contains('/tmp/.video/') ||
    path.contains('/tmp/.file/');

/// Resolve the on-disk file to upload for [asset].
///
/// Backup must store the original bytes, so this always uses `originFile`:
/// on iOS `AssetEntity.file` re-encodes videos through AVAssetExportSession
/// (slow, can fail, different bytes each export — breaks checksum dedup) and
/// converts photos (e.g. HEIC) to JPEG. `originFile` copies the original
/// resource untouched.
Future<File?> backupFileForAsset(
  AssetEntity asset, {
  PMCancelToken? cancelToken,
  PMProgressHandler? progressHandler,
}) =>
    asset.loadFile(
      isOrigin: true,
      cancelToken: cancelToken,
      progressHandler: progressHandler,
    );

/// The real [OriginExportBackend]: photo_manager for the export itself, and
/// the app's own iOS channel for the pre-flight probe (the original's
/// resource sizes and the free space).
class PhotoManagerOriginExportBackend implements OriginExportBackend {
  const PhotoManagerOriginExportBackend();

  static const _channel = MethodChannel('renwocun/background_upload');

  @override
  Future<bool?> isLocallyAvailable(AssetEntity asset) =>
      asset.isLocallyAvailable(isOrigin: true);

  @override
  Future<OriginResourceInfo?> resourceInfo(AssetEntity asset) async {
    // Only iOS has the probe. Android exports read the media file in place
    // (no copy, no iCloud), so it has nothing to pre-flight.
    if (!Platform.isIOS) return null;
    try {
      return OriginResourceInfo.fromMap(await _channel.invokeMapMethod(
        'originResourceInfo',
        {'assetId': asset.id},
      ));
    } on MissingPluginException {
      return null;
    } on PlatformException {
      return null;
    }
  }

  @override
  Future<File?> load(
    AssetEntity asset, {
    required PMCancelToken cancelToken,
    void Function(double progress)? onProgress,
  }) async {
    PMProgressHandler? handler;
    StreamSubscription<PMProgressState>? sub;
    if (onProgress != null && (Platform.isIOS || Platform.isMacOS)) {
      handler = PMProgressHandler();
      sub = handler.stream.listen((s) {
        if (s.state == PMRequestState.loading ||
            s.state == PMRequestState.success) {
          onProgress(s.progress);
        }
      });
    }
    try {
      return await backupFileForAsset(
        asset,
        cancelToken: cancelToken,
        progressHandler: handler,
      );
    } finally {
      await sub?.cancel();
    }
  }

  @override
  Future<void> cancel(PMCancelToken token) => token.cancelRequest();

  @override
  Future<void> clearFileCache() => PhotoManager.clearFileCache();

  @override
  Future<void> discard(File file) async {
    // Only ever delete photo_manager's own export-cache copies.
    if (iosBackupTempFileDeletable(file.path) && await file.exists()) {
      await file.delete();
    }
  }
}

/// Whether [url] is a plain-http address on a private LAN range (192.168/8,
/// 10/8, 172.16–31). Such a node is reachable directly on the same Wi-Fi and,
/// unlike the P2P loopback, works from the iOS background session.
bool isLanHttpUrl(String url) {
  final u = url.toLowerCase();
  if (!u.startsWith('http://')) return false;
  final host = Uri.tryParse(u)?.host ?? '';
  if (host.startsWith('192.168.') || host.startsWith('10.')) return true;
  return RegExp(r'^172\.(1[6-9]|2\d|3[01])\.').hasMatch(host);
}

/// The Dio the background handoff opens its relay sessions with
/// (`/api/photos/resumable/init` before the native chunk loop takes over).
///
/// The node wants a credential on relayed requests: only the chunk PUT and
/// complete get a grace pass, so init must carry the account token as the
/// foreground uploads do.
@visibleForTesting
Dio buildRelayUploadDio(String relayUrl, String? deviceId) {
  final dio = Dio(BaseOptions(
    baseUrl: relayUrl,
    connectTimeout: const Duration(seconds: 10),
    receiveTimeout: const Duration(minutes: 10),
    sendTimeout: const Duration(minutes: 10),
    headers: {
      if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
      if (relayUrl.toLowerCase().startsWith('https://')) 'X-Relay': '1',
    },
  ));
  attachNodeCredentials(dio);
  RelayTlsWatch.attach(dio);
  return dio;
}

/// Add `Authorization: Bearer <account token>` to every request on [dio]
/// that does not already set one. Upload Dios are separate from ApiService's,
/// so each needs the same per-request token injection.
void attachNodeCredentials(Dio dio) {
  dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) async {
    final token = await NodeCredentials.token();
    if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
      options.headers['Authorization'] = 'Bearer $token';
    }
    handler.next(options);
  }));
}

String backupFilenameForAsset(AssetEntity asset, File file) {
  final rawTitle = (asset.title ?? '').trim().replaceAll('/', '_');
  final fileName = file.path.split('/').last.replaceAll('/', '_');

  String extensionOf(String value) {
    final dot = value.lastIndexOf('.');
    if (dot < 0 || dot == value.length - 1) return '';
    return value.substring(dot).toLowerCase();
  }

  final titleExt = extensionOf(rawTitle);
  final fileExt = extensionOf(fileName);
  final usableExt = titleExt.isNotEmpty && titleExt != '.bin'
      ? titleExt
      : (fileExt.isNotEmpty && fileExt != '.bin'
          ? fileExt
          : (asset.type == AssetType.video ? '.mp4' : '.jpg'));

  if (rawTitle.isEmpty || titleExt.isEmpty || titleExt == '.bin') {
    final base = rawTitle.isEmpty
        ? (asset.type == AssetType.video ? 'video' : 'photo')
        : rawTitle.substring(0, rawTitle.length - titleExt.length);
    return '${base.isEmpty ? 'upload' : base}$usableExt';
  }
  return rawTitle;
}

class BackupService extends ChangeNotifier {
  final String serverUrl;
  final String? deviceId;
  final Future<List<String>> Function()? backedUpAssetIdsLoader;
  final OriginExportBackend _exportBackend;
  late final Dio _dio;
  late final ResumableUploadClient _resumable = ResumableUploadClient(_dio);

  List<AssetEntity> _allAssets = [];
  Map<String, List<LocalAlbumInfo>> _albumMembershipsByAssetId = {};
  final Set<String> _backedUpIds = {};
  bool _isScanning = false;
  bool _isBackingUp = false;
  int _uploadedCount = 0;
  int _totalToUpload = 0;
  String? _currentFile;
  AssetEntity? _currentAsset;
  int _currentSent = 0;
  int _currentTotal = 0;

  // Asset ids handed to the iOS native background session that the server
  // hasn't confirmed stored yet. The grid keeps an upload ring on these until
  // the native session reports them done — so the ring honestly means "still
  // uploading" instead of vanishing the instant the feeder moves on.
  final Set<String> _inFlightIds = {};

  /// Which photos are burst extras. Set by the screen once the index has
  /// loaded; without one, nothing is skipped.
  BurstIndex? _burstIndex;
  void setBurstIndex(BurstIndex? index) => _burstIndex = index;

  /// A burst member the representative covers: not uploaded, hidden in the
  /// grid, and deletable once the representative is stored.
  bool isBurstExtra(String assetId) => _burstIndex?.isExtra(assetId) ?? false;

  /// A burst extra whose representative is confirmed stored — safe to free.
  bool isBurstCovered(String assetId) {
    final rep = _burstIndex?.representativeOf(assetId);
    return rep != null && _backedUpIds.contains(rep);
  }

  /// Which photos are personal documents. They are backed up like the rest
  /// but never freed from the phone.
  DocumentIndex? _documentIndex;
  void setDocumentIndex(DocumentIndex? index) => _documentIndex = index;
  bool isProtectedDocument(String assetId) =>
      _documentIndex?.isProtected(assetId) ?? false;

  /// Library size minus burst extras: what backup is actually going to store.
  int get backupTargetCount =>
      _allAssets.where((a) => !isBurstExtra(a.id)).length;
  Timer? _bgPollTimer;

  // Free space state
  bool _isFreeing = false;
  int _freedCount = 0;
  int _freeErrors = 0;

  List<AssetEntity> get allAssets => _allAssets;
  bool get isScanning => _isScanning;
  bool get isBackingUp => _isBackingUp;
  int get uploadedCount => _uploadedCount;
  int get totalToUpload => _totalToUpload;
  int get backedUpCount => _backedUpIds.length;

  /// How many of the CURRENT library assets have their still backed up. Unlike
  /// [backedUpCount] (the raw id set, which also holds Live-Photo motion ids
  /// and ids of photos since deleted from the phone), this never exceeds the
  /// library size — so a "done / total" display reconciles cleanly.
  int get backedUpLibraryCount => _allAssets
      .where((a) => !isBurstExtra(a.id) && _backedUpIds.contains(a.id))
      .length;
  String? get currentFile => _currentFile;
  AssetEntity? get currentAsset => _currentAsset;

  /// Byte progress of the item currently uploading, 0..1 (0 when unknown, e.g.
  /// while exporting/checksumming before bytes start moving).
  double get currentProgress =>
      _currentTotal > 0 ? (_currentSent / _currentTotal).clamp(0.0, 1.0) : 0.0;

  /// Whether [id] was handed to the iOS background session and isn't confirmed
  /// stored yet. The grid shows a spinning ring on these tiles; the ring clears
  /// (revealing the backed-up checkmark) only when [_pollBackgroundUploads]
  /// sees the native session report the upload complete.
  bool isInFlight(String id) => _inFlightIds.contains(id);

  /// Byte progress of the asset uploading right now, 0..1.
  ///
  /// Deliberately not routed through [notifyListeners]: a progress callback
  /// fires every few dozen KB, and each general notification made the home
  /// screen rebuild the entire timeline — a merge and sort over the whole
  /// library, dozens of times a second, for the length of every upload. Only
  /// the ring on the current tile needs this, so only it listens here.
  final ValueNotifier<double> uploadProgress = ValueNotifier<double>(0);

  @visibleForTesting
  void reportUploadProgress(int sent, int total) {
    _currentSent = sent;
    if (total > 0) _currentTotal = total;
    uploadProgress.value = currentProgress;
  }

  Set<String> get backedUpIds => _backedUpIds;

  /// The Dio uploads go through, for tests to point at a fake node.
  @visibleForTesting
  Dio get uploadDio => _dio;

  // ── Failure ledger ──
  //
  // Why each asset that a run gave up on is not backed up, mirrored from
  // [BackupIssueStore] so the grid can show a "!" badge and the reason.
  final BackupIssueStore _issueStore = BackupIssueStore();
  Map<String, BackupIssue> _issues = {};

  /// Why [assetId] is not backed up, if a run recorded a reason.
  BackupIssue? issueFor(String assetId) =>
      _backedUpIds.contains(assetId) ? null : _issues[assetId];

  /// Library items not backed up that have a recorded reason.
  int get issueCount => issueAssets.length;

  /// The library items behind [issueCount], in library order.
  List<AssetEntity> get issueAssets => _issues.isEmpty
      ? const []
      : _allAssets
          .where((a) =>
              !isBurstExtra(a.id) &&
              !_backedUpIds.contains(a.id) &&
              _issues.containsKey(a.id))
          .toList();

  // Assets the user asked to retry, taken first by the next run of any
  // BackupService instance (the screen replaces the instance on restart).
  static final Set<String> _retryFirst = {};

  // The current run's remaining assets, so a retry can jump the queue.
  ListQueue<AssetEntity>? _runQueue;

  /// Clear [assetId]'s recorded reason and back it up next. Returns true
  /// when a running backup took it; otherwise the caller starts a run.
  Future<bool> retryAsset(String assetId) async {
    _issues.remove(assetId);
    try {
      await _issueStore.clear([assetId]);
    } catch (_) {}
    var queued = false;
    final queue = _runQueue;
    if (_isBackingUp && queue != null) {
      final asset = _allAssets.where((a) => a.id == assetId).firstOrNull;
      if (asset != null) {
        final wasQueued = queue.any((a) => a.id == assetId);
        queue.removeWhere((a) => a.id == assetId);
        queue.addFirst(asset);
        if (!wasQueued) _totalToUpload++;
        queued = true;
      }
    }
    if (!queued) _retryFirst.add(assetId);
    _backupDebug('retry id=$assetId queued=$queued');
    notifyListeners();
    return queued;
  }

  Future<void> _recordIssue(
    AssetEntity asset,
    String code, {
    String detail = '',
    int? bytes,
    int? sent,
    int? free,
  }) async {
    _backupDebug('not backed up id=${asset.id} code=$code $detail');
    try {
      _issues[asset.id] = await _issueStore.record(
        asset.id,
        code: code,
        detail: detail,
        bytes: bytes,
        sent: sent,
        free: free,
      );
    } catch (_) {
      // The ledger only explains failures; never let it fail the run.
    }
  }

  /// Drop the reasons of everything that is backed up now.
  Future<void> _pruneIssues() async {
    _issues.removeWhere((id, _) => _backedUpIds.contains(id));
    try {
      await _issueStore.clearWhere(_backedUpIds.contains);
    } catch (_) {}
  }

  Future<void> _reloadIssues() async {
    try {
      _issues = await _issueStore.load();
    } catch (_) {}
    await _pruneIssues();
  }

  /// iCloud download progress of the original being fetched right now, 0..1;
  /// null when nothing is downloading. Like [uploadProgress], kept off the
  /// general listeners.
  final ValueNotifier<double?> icloudDownloadProgress =
      ValueNotifier<double?>(null);

  // Completed when the current run is stopped, so an export or iCloud
  // download in progress is cancelled instead of left running.
  Completer<void>? _stopSignal;

  void _signalStop() {
    final signal = _stopSignal;
    if (signal != null && !signal.isCompleted) signal.complete();
  }

  late final OriginExporter _exporter =
      OriginExporter(_exportBackend, log: _backupDebug);

  /// Export [asset]'s original, showing an iCloud download on the tile.
  Future<OriginExportResult> _exportOriginal(
    AssetEntity asset, {
    required bool foreground,
    required Duration timeout,
  }) async {
    void onDownload(double progress) {
      if (_currentAsset?.id != asset.id) {
        // Name the item the run is waiting on: the tile shows the ring.
        _currentAsset = asset;
        _currentFile = asset.title;
        _currentSent = 0;
        _currentTotal = 0;
        uploadProgress.value = 0;
        notifyListeners();
      }
      icloudDownloadProgress.value = progress;
    }

    try {
      return await _exporter.export(
        asset,
        timeout: timeout,
        foreground: foreground,
        stopped: foreground ? _stopSignal?.future : null,
        onDownloadProgress: foreground ? onDownload : null,
      );
    } finally {
      icloudDownloadProgress.value = null;
    }
  }

  bool get isFreeing => _isFreeing;
  int get freedCount => _freedCount;
  int get freeErrors => _freeErrors;

  BackupService(
    this.serverUrl, {
    this.deviceId,
    this.backedUpAssetIdsLoader,
    OriginExportBackend? exportBackend,
  }) : _exportBackend =
            exportBackend ?? const PhotoManagerOriginExportBackend() {
    _dio = Dio(BaseOptions(
      baseUrl: serverUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(minutes: 10),
      sendTimeout: const Duration(minutes: 10),
      headers: {
        if (deviceId != null && deviceId!.isNotEmpty) 'X-Device-ID': deviceId,
        // Mark relay uploads (https) so the node caps them at 1 MB/s; LAN
        // (http private) and P2P (http loopback) stay at full speed.
        if (serverUrl.toLowerCase().startsWith('https://')) 'X-Relay': '1',
      },
    ));

    // Uploads must be attributable to an account too, and this Dio is separate
    // from ApiService's, so it needs the same per-request token injection.
    attachNodeCredentials(_dio);
    // Say so when the relay's certificate is refused (中转证书到期提醒).
    RelayTlsWatch.attach(_dio);
  }

  /// Set assets from external source (HomeScreen already scanned them).
  void setAssets(List<AssetEntity> assets) {
    _allAssets = assets;
  }

  void setAlbumMemberships(
    Map<String, List<LocalAlbumInfo>> membershipsByAssetId,
  ) {
    _albumMembershipsByAssetId = membershipsByAssetId;
  }

  /// Request permission and scan all local photos.
  Future<bool> scanLocalPhotos() async {
    _isScanning = true;
    notifyListeners();

    final permission = await PhotoManager.requestPermissionExtend();
    if (!permission.isAuth) {
      _isScanning = false;
      notifyListeners();
      return false;
    }

    await loadBackedUpIds();

    final albums = await PhotoManager.getAssetPathList(
      type: RequestType.common,
      hasAll: true,
    );

    if (albums.isEmpty) {
      _isScanning = false;
      notifyListeners();
      return true;
    }

    final allAlbum = albums.firstWhere(
      (album) => album.isAll,
      orElse: () => albums.first,
    );
    final count = await allAlbum.assetCountAsync;
    _allAssets = await allAlbum.getAssetListRange(start: 0, end: count);
    _albumMembershipsByAssetId = await _buildLocalAlbumMemberships(albums);

    _isScanning = false;
    notifyListeners();
    return true;
  }

  /// Start backing up photos that haven't been uploaded yet.
  Future<void> startBackup() async {
    if (_isBackingUp) return;
    _isBackingUp = true;
    _stopSignal = Completer<void>();
    _backupDebug(
      'start server=$serverUrl assets=${_allAssets.length} backed=${_backedUpIds.length}',
    );

    await loadBackedUpIds();
    final iosUploader = IosBackgroundUploadService();
    final useIosBackgroundUpload = _shouldUseIosBackgroundUpload;
    final queuedIds = useIosBackgroundUpload
        ? await iosUploader.queuedAssetIds()
        : <String>{};
    _backupDebug(
      'after load backed=${_backedUpIds.length} queued=${queuedIds.length} iosBackground=$useIosBackgroundUpload',
    );

    final ordered = orderAssetsForBackup(_allAssets
        // Include an asset if its still isn't backed up yet, OR it's a Live
        // Photo whose motion clip (the "1-second video") still needs saving.
        .where((a) =>
            !_backedUpIds.contains(a.id) ||
            (a.isLivePhoto && !_backedUpIds.contains('${a.id}#live')))
        .where((a) => !queuedIds.contains(a.id))
        // One shot per burst is enough; the rest are covered by it.
        .where((a) => !isBurstExtra(a.id))
        .toList());
    // What the user asked to retry goes first.
    final toUpload = [
      ...ordered.where((a) => _retryFirst.contains(a.id)),
      ...ordered.where((a) => !_retryFirst.contains(a.id)),
    ];
    // Items already sitting in the native queue from a previous run are still
    // uploading — show them as in-flight (spinning ring), not blank.
    _inFlightIds
      ..clear()
      ..addAll(queuedIds.where((id) => !_backedUpIds.contains(id)));
    _totalToUpload = toUpload.length;
    _uploadedCount = 0;
    _backupDebug('toUpload=$_totalToUpload');
    notifyListeners();

    // The upload loop only runs in the foreground; stop iOS from auto-locking
    // (and thereby suspending us) while a run is active.
    await _setIdleTimerDisabled(true);

    if (Platform.isIOS) {
      // Reclaim orphaned staging copies from interrupted runs.
      unawaited(sweepStaleExportCache().then(
        (n) => n > 0 ? _backupDebug('swept $n stale export files') : null,
      ));
      // Drop persistent staged sources whose upload is no longer queued.
      unawaited(iosUploader.sweepOrphanChunkSources());
    }

    // While uploading through the native background session, poll it steadily so
    // finished items flip to a checkmark within a few seconds instead of only
    // when the feeder pauses at the staging cap.
    if (useIosBackgroundUpload) {
      IosBackgroundUploadService.listenForCompletions(
        (_, __) => unawaited(_pollBackgroundUploads()),
      );
      _bgPollTimer?.cancel();
      _bgPollTimer = Timer.periodic(
        const Duration(seconds: 4),
        (_) => unawaited(_pollBackgroundUploads()),
      );
    }

    final queue = ListQueue<AssetEntity>.of(toUpload);
    _runQueue = queue;
    while (queue.isNotEmpty) {
      final asset = queue.removeFirst();
      _retryFirst.remove(asset.id);
      if (!_isBackingUp) break;
      // The node's drive cannot take a backup (移动硬盘状态提醒): stop here;
      // the rest stays queued for when it can. On a relay run this is what
      // stops the feeder, since the native session's refusals only come
      // back through the drain.
      if (NodeStorageWatch.blocking) {
        _backupDebug(
            'node storage ${NodeStorageWatch.state.value}: stopping run');
        break;
      }

      // Bound on-disk staging: pause feeding while the background queue is
      // deep — each pending item keeps a full-size copy until uploaded.
      if (useIosBackgroundUpload) {
        var pending = (await iosUploader.queuedAssetIds()).length;
        while (pending >= maxPendingBackgroundUploads &&
            _isBackingUp &&
            !NodeStorageWatch.blocking) {
          _backupDebug('staging backlog pending=$pending, pausing feed');
          await Future.delayed(const Duration(seconds: 15));
          await drainNativeUploads(iosUploader);
          pending = (await iosUploader.queuedAssetIds()).length;
        }
        if (!_isBackingUp) break;
        // The drain may just have learned that the node's drive blocks.
        if (NodeStorageWatch.blocking) {
          _backupDebug(
              'node storage ${NodeStorageWatch.state.value}: stopping run');
          break;
        }
      }

      // Still already backed up (typically a re-run to grab Live Photo motion):
      // don't re-upload it, just fetch the motion clip if it's still missing.
      if (_backedUpIds.contains(asset.id)) {
        await _backupLiveMotion(
            asset, deviceId, useIosBackgroundUpload, iosUploader);
        _uploadedCount++;
        notifyListeners();
        continue;
      }

      File? exportedFile;
      int? assetBytes;
      try {
        _backupDebug('asset start id=${asset.id} type=${asset.type}');
        // Pre-flight, then export. A local original gets a timeout (one hung
        // export must not freeze the run); an iCloud-only one downloads with
        // progress and no short timeout. Either is cancelled if the run stops.
        final export = await _exportOriginal(
          asset,
          foreground: true,
          timeout: Duration(minutes: asset.type == AssetType.video ? 20 : 3),
        );
        final file = export.file;
        _backupDebug('asset file id=${asset.id} path=${file?.path}');
        if (file == null) {
          final code = export.issueCode;
          if (code != null) {
            await _recordIssue(asset, code,
                detail: export.detail, bytes: export.bytes, free: export.free);
          }
          if (_currentAsset?.id == asset.id) {
            _currentAsset = null;
            _currentFile = null;
          }
          _uploadedCount++;
          notifyListeners();
          continue;
        }
        exportedFile = file;
        assetBytes = export.bytes;

        _currentFile = asset.title ?? file.path.split('/').last;
        _currentAsset = asset;
        _currentSent = 0;
        _currentTotal = await file.length();
        assetBytes = _currentTotal;
        uploadProgress.value = 0;
        notifyListeners();

        // Stream SHA256 to avoid loading entire file into memory
        _backupDebug('checksum start id=${asset.id}');
        final checksum = await sha256OfFile(file.path);
        _backupDebug('checksum done id=${asset.id}');

        // No pre-upload duplicate check: it cost one relay round trip per
        // asset (seconds each on cellular). Duplicates are already reported
        // by the upload itself (409, treated as success) and by resumable
        // init ({duplicate:true}).

        final filename = backupFilenameForAsset(asset, file);
        final takenAt = asset.createDateTime.toUtc().toIso8601String();

        final localAlbums = localAlbumsUploadField(
          _albumMembershipsByAssetId[asset.id] ?? const [],
        );

        final fileSize = await file.length();
        if (fileSize >= largeFileThresholdBytes && useIosBackgroundUpload) {
          // iOS: hand the chunk loop to the native background session so it
          // keeps uploading after lock screen / suspension / termination.
          final init = await _resumable.initSession(
            size: fileSize,
            filename: filename,
            checksum: checksum,
            assetId: asset.id,
            takenAt: takenAt,
            localAlbums: localAlbums,
          );
          if (init.duplicate) {
            _backupDebug('resumable duplicate id=${asset.id}');
            _backedUpIds.add(asset.id);
            await iosUploader.removeQueued(asset.id);
            await _saveBackedUpIds();
          } else {
            _backupDebug(
              'chunked handoff id=${asset.id} size=$fileSize offset=${init.offset}',
            );
            // Move the source off the purgeable tmp dir first, so iOS can't
            // reclaim it mid-upload and break the chunk reads.
            final srcPath = await iosUploader.stageChunkSource(file, asset.id);
            await iosUploader.enqueueChunkedUpload(
              serverUrl: serverUrl,
              deviceId: deviceId,
              assetId: asset.id,
              filePath: srcPath,
              uploadId: init.uploadId!,
              size: fileSize,
              offset: init.offset,
            );
            _inFlightIds.add(asset.id); // ring stays until native reports done
            // Ownership passed to the staged source (deleted on completion).
            exportedFile = null;
          }
        } else if (fileSize >= largeFileThresholdBytes) {
          // Large files (videos) go through the chunked resumable path so an
          // interruption resumes from the last received byte instead of
          // restarting — and never gets skipped for being big.
          _backupDebug('resumable start id=${asset.id} size=$fileSize');
          // Retry transient network errors in-run: server-side offsets make
          // retries cheap, and punting to the next app launch would stall the
          // whole file on a single hiccup.
          var ok = false;
          for (var attempt = 1; attempt <= 3 && _isBackingUp; attempt++) {
            try {
              ok = await _resumable.upload(
                file: file,
                filename: filename,
                checksum: checksum,
                assetId: asset.id,
                takenAt: takenAt,
                localAlbums: localAlbums,
                onProgress: reportUploadProgress,
              );
              break;
            } catch (e) {
              // The node refused it for its drive: waiting will not help,
              // and the run decides below what that means.
              if (storageStateOfError(e) != null) rethrow;
              _backupDebug(
                  'resumable attempt $attempt failed id=${asset.id} error=$e');
              if (attempt == 3) rethrow;
              await Future.delayed(Duration(seconds: 5 * attempt));
            }
          }
          _backupDebug('resumable done id=${asset.id} ok=$ok');
          if (ok) {
            _backedUpIds.add(asset.id);
            if (Platform.isIOS) {
              await iosUploader.removeQueued(asset.id);
            }
            await _saveBackedUpIds();
          }
        } else if (useIosBackgroundUpload) {
          _backupDebug('enqueue ios start id=${asset.id}');
          await iosUploader.enqueuePhotoUpload(
            IosBackgroundUploadRequest(
              serverUrl: serverUrl,
              deviceId: deviceId,
              assetId: asset.id,
              file: file,
              filename: filename,
              takenAt: takenAt,
              checksum: checksum,
              localAlbums: localAlbums,
            ),
          );
          _inFlightIds.add(asset.id); // ring stays until native reports done
          _backupDebug('enqueue ios done id=${asset.id}');
        } else {
          final formData = FormData();
          formData.files.add(MapEntry(
            'file',
            await MultipartFile.fromFile(file.path, filename: filename),
          ));
          formData.fields.addAll([
            MapEntry('filename', filename),
            MapEntry('asset_id', asset.id),
            MapEntry('taken_at', takenAt),
            MapEntry('checksum', checksum),
            MapEntry('local_albums', localAlbums),
          ]);

          await _dio.post(
            '/api/photos/upload',
            data: formData,
            onSendProgress: reportUploadProgress,
          );
          _backedUpIds.add(asset.id);
          await _saveBackedUpIds();
        }
        _uploadedCount++;
        notifyListeners();
      } catch (e) {
        if (e is DioException) {
          if (e.response?.statusCode == 409) {
            _backupDebug('upload duplicate response asset=${asset.id}');
            _backedUpIds.add(asset.id);
            if (Platform.isIOS) {
              await iosUploader.removeQueued(asset.id);
            }
            await _saveBackedUpIds();
            _uploadedCount++;
            notifyListeners();
            continue;
          }
          final refused = await _refusalState(e);
          if (storageBlocks(refused)) {
            // Nothing is wrong with the item: it stays not backed up and
            // queued, with no reason held against it.
            NodeStorageWatch.refused(refused!);
            _backupDebug('upload refused id=${asset.id} node storage '
                '$refused, stopping run');
            break;
          }
          if (refused == 'low_space') {
            NodeStorageWatch.refused('low_space');
            await _recordIssue(asset, BackupIssueCode.nodeNoSpace,
                detail: 'status=503 low_space', bytes: assetBytes);
            _uploadedCount++;
            notifyListeners();
            continue;
          }
          _backupDebug(
            'upload FAILED id=${asset.id} status=${e.response?.statusCode} data=${e.response?.data}',
          );
          // Only a partial transfer says anything ("已传 96 MB / 2.0 GB").
          final sent = _currentAsset?.id == asset.id ? _currentSent : 0;
          final partial = sent > 0 && (assetBytes == null || sent < assetBytes);
          await _recordIssue(
            asset,
            backupIssueCodeForDio(e),
            detail: 'status=${e.response?.statusCode} ${e.type.name} '
                    '${e.message ?? ''}'
                .trim(),
            bytes: assetBytes,
            sent: partial ? sent : null,
          );
        } else {
          _backupDebug('upload FAILED id=${asset.id} error=$e');
          // Export, checksum (tmp reclaimed under the file) or native
          // staging errors.
          await _recordIssue(asset, backupIssueCodeForExportError(e),
              detail: '$e', bytes: assetBytes);
        }
        _uploadedCount++;
        notifyListeners();
      } finally {
        _cleanupExportedFile(exportedFile);
      }

      // For a Live Photo, also save its motion clip (the paired video).
      await _backupLiveMotion(
          asset, deviceId, useIosBackgroundUpload, iosUploader);
    }
    _runQueue = null;

    await _setIdleTimerDisabled(false);
    _isBackingUp = false;
    _currentFile = null;
    _currentAsset = null;
    _currentSent = 0;
    _currentTotal = 0;
    notifyListeners();
    // The feeder stops here, but native uploads may still be draining. One more
    // poll picks those up; the periodic timer self-cancels once nothing's left
    // in flight, so the last few rings still flip to checkmarks.
    unawaited(_pollBackgroundUploads());
  }

  /// Fold freshly completed native background uploads into the backed-up set and
  /// resync the in-flight set to the native queue. Called on a timer during a
  /// run so grid checkmarks land within seconds of the upload actually
  /// finishing, and rings clear only when an item is really stored.
  Future<void> _pollBackgroundUploads() async {
    if (!Platform.isIOS) return;
    final svc = IosBackgroundUploadService();
    try {
      final done = await drainNativeUploads(svc);
      if (done.isNotEmpty) _backedUpIds.addAll(done);
      final queued = await svc.queuedAssetIds();
      _inFlightIds
        ..clear()
        ..addAll(queued.where((id) => !_backedUpIds.contains(id)));
      // The drain stored native failures in (and cleared completions from)
      // the ledger.
      await _reloadIssues();
      notifyListeners();
    } catch (_) {
      // Transient channel/prefs error — the next tick retries.
    }
    // Feeder done and the native queue emptied: stop polling.
    if (!_isBackingUp && _inFlightIds.isEmpty) {
      _bgPollTimer?.cancel();
      _bgPollTimer = null;
    }
  }

  /// Hand the remaining backlog to the iOS native background session so uploads
  /// survive the app leaving the foreground. Returns how many assets were
  /// handed over.
  ///
  /// A P2P run uploads through the in-app loopback proxy, which only lives as
  /// long as the Dart isolate does — iOS suspends that the moment the app is
  /// backgrounded or the screen locks, so a P2P-only backup never finishes a
  /// large library (it advances one burst per app open). The native URLSession
  /// keeps uploading while suspended but can only reach the https relay, so
  /// this re-points the work at [relayUrl] and enqueues assets until [budget]
  /// runs out (the native side grants us extended execution on backgrounding).
  /// Whatever isn't enqueued is picked up by the next run.
  Future<int> handOffToIosBackgroundQueue({
    required String relayUrl,
    Duration budget = const Duration(seconds: 20),
  }) async {
    if (!_isIOS) return 0;
    // The native session can only talk to the relay; a loopback URL would die
    // with the isolate, which is the very thing we're working around.
    if (!relayUrl.toLowerCase().startsWith('https://')) return 0;

    // Stop the foreground loop: it cannot progress once suspended, and letting
    // it run would race this handoff for the same assets.
    _isBackingUp = false;
    _signalStop();

    final deadline = DateTime.now().add(budget);
    final uploader = IosBackgroundUploadService();

    await loadBackedUpIds();
    // The drain in there may just have learned that the node's drive blocks
    // (移动硬盘状态提醒): handing work over would only queue refusals.
    if (NodeStorageWatch.blocking) {
      _backupDebug(
          'handoff skipped: node storage ${NodeStorageWatch.state.value}');
      return 0;
    }
    final queued = await uploader.queuedAssetIds();
    var pending = queued.length;
    if (pending >= maxPendingBackgroundUploads) {
      _backupDebug('handoff skipped: staging full pending=$pending');
      return 0;
    }

    final relayDio = buildRelayUploadDio(relayUrl, deviceId);
    final relayResumable = ResumableUploadClient(relayDio);

    final remaining = orderAssetsForBackup(_allAssets
        .where((a) => !_backedUpIds.contains(a.id))
        .where((a) => !queued.contains(a.id))
        .where((a) => !isBurstExtra(a.id))
        .toList());
    _backupDebug(
      'handoff start relay=$relayUrl remaining=${remaining.length} '
      'budget=${budget.inSeconds}s',
    );

    var handed = 0;
    for (final asset in remaining) {
      if (DateTime.now().isAfter(deadline)) break;
      if (pending >= maxPendingBackgroundUploads) break;
      if (NodeStorageWatch.blocking) break;

      File? exported;
      int? assetBytes;
      try {
        // Keep this tight: the whole handoff shares one short background window,
        // so a slow asset must not eat it. An iCloud-only original is never
        // downloaded here (recorded as icloud_download instead).
        final export = await _exportOriginal(
          asset,
          foreground: false,
          timeout: const Duration(seconds: 10),
        );
        final file = export.file;
        if (file == null) {
          final code = export.issueCode;
          if (code != null) {
            await _recordIssue(asset, code,
                detail: export.detail, bytes: export.bytes, free: export.free);
          }
          continue;
        }
        exported = file;
        assetBytes = export.bytes;

        final checksum = await sha256OfFile(file.path);
        final filename = backupFilenameForAsset(asset, file);
        final takenAt = asset.createDateTime.toUtc().toIso8601String();
        final localAlbums = localAlbumsUploadField(
          _albumMembershipsByAssetId[asset.id] ?? const [],
        );
        final size = await file.length();
        assetBytes = size;

        if (size >= largeFileThresholdBytes) {
          final init = await relayResumable.initSession(
            size: size,
            filename: filename,
            checksum: checksum,
            assetId: asset.id,
            takenAt: takenAt,
            localAlbums: localAlbums,
          );
          if (init.duplicate) {
            _backedUpIds.add(asset.id);
            await uploader.removeQueued(asset.id);
            await _saveBackedUpIds();
            continue;
          }
          final srcPath = await uploader.stageChunkSource(file, asset.id);
          await uploader.enqueueChunkedUpload(
            serverUrl: relayUrl,
            deviceId: deviceId,
            assetId: asset.id,
            filePath: srcPath,
            uploadId: init.uploadId!,
            size: size,
            offset: init.offset,
          );
          // Ownership passed to the staged source (deleted on completion).
          exported = null;
        } else {
          await uploader.enqueuePhotoUpload(IosBackgroundUploadRequest(
            serverUrl: relayUrl,
            deviceId: deviceId,
            assetId: asset.id,
            file: file,
            filename: filename,
            takenAt: takenAt,
            checksum: checksum,
            localAlbums: localAlbums,
          ));
        }
        handed++;
        pending++;
      } catch (e) {
        _backupDebug('handoff failed id=${asset.id} error=$e');
        if (e is DioException) {
          final refused = await _refusalState(e, via: relayDio);
          if (storageBlocks(refused)) {
            NodeStorageWatch.refused(refused!);
            _backupDebug('handoff refused id=${asset.id} node storage '
                '$refused, stopping');
            break;
          }
          if (refused == 'low_space') {
            NodeStorageWatch.refused('low_space');
            await _recordIssue(asset, BackupIssueCode.nodeNoSpace,
                detail: 'handoff status=503 low_space', bytes: assetBytes);
            continue;
          }
          await _recordIssue(
            asset,
            backupIssueCodeForDio(e),
            detail: 'handoff status=${e.response?.statusCode} ${e.type.name}',
            bytes: assetBytes,
          );
        } else {
          await _recordIssue(asset, backupIssueCodeForExportError(e),
              detail: 'handoff $e', bytes: assetBytes);
        }
      } finally {
        _cleanupExportedFile(exported);
      }
    }

    _backupDebug('handoff done handed=$handed pending=$pending');
    _currentFile = null;
    notifyListeners();
    return handed;
  }

  /// Back up the motion clip of a Live Photo (the "1-second video" iOS pairs
  /// with the still). `originFile` only yields the still, so the motion would
  /// otherwise be lost when the user deletes the photo. Uploaded as its own
  /// item keyed by the still's id plus "#live"; a no-op for non-Live assets or
  /// once already done.
  Future<void> _backupLiveMotion(
    AssetEntity asset,
    String? deviceId,
    bool useIosBackgroundUpload,
    IosBackgroundUploadService iosUploader,
  ) async {
    if (!asset.isLivePhoto) return;
    final motionId = '${asset.id}#live';
    if (_backedUpIds.contains(motionId)) return;

    File? exported;
    try {
      _backupDebug('live motion start id=${asset.id}');
      // With the subtype flag iOS exports the paired video for a Live Photo.
      // Tracked so the export cache is never cleared under it; a timeout
      // cancels the request rather than leaving it running unseen.
      final key = motionId;
      if (OriginExporter.isRunning(key)) {
        _backupDebug('live motion export still running id=${asset.id}');
        return;
      }
      final token = PMCancelToken(debugLabel: key);
      final file = await OriginExporter.track(
        key,
        token,
        () => asset.loadFile(
            isOrigin: true, withSubtype: true, cancelToken: token),
      ).timeout(const Duration(minutes: 10), onTimeout: () {
        unawaited(_exportBackend.cancel(token).catchError((_) {}));
        return null;
      });
      if (file == null || !await file.exists()) {
        _backupDebug('live motion unavailable id=${asset.id}');
        return;
      }
      exported = file;
      // Only the paired VIDEO is wanted; if iOS handed back the still instead,
      // skip it rather than storing a duplicate photo.
      final lower = file.path.toLowerCase();
      if (!(lower.endsWith('.mov') ||
          lower.endsWith('.mp4') ||
          lower.endsWith('.m4v'))) {
        _backupDebug('live motion not a video (${file.path.split('.').last}), '
            'skip id=${asset.id}');
        _backedUpIds.add(motionId); // nothing to save; don't retry forever
        await _saveBackedUpIds();
        return;
      }

      final checksum = await sha256OfFile(file.path);
      final base = (asset.title ?? 'live').replaceAll('/', '_');
      final dot = base.lastIndexOf('.');
      final filename = '${dot > 0 ? base.substring(0, dot) : base}_live.mov';
      final takenAt = asset.createDateTime.toUtc().toIso8601String();

      if (useIosBackgroundUpload) {
        await iosUploader.enqueuePhotoUpload(IosBackgroundUploadRequest(
          serverUrl: serverUrl,
          deviceId: deviceId,
          assetId: motionId,
          file: file,
          filename: filename,
          takenAt: takenAt,
          checksum: checksum,
          localAlbums: '',
        ));
      } else {
        final formData = FormData();
        formData.files.add(MapEntry(
          'file',
          await MultipartFile.fromFile(file.path, filename: filename),
        ));
        formData.fields.addAll([
          MapEntry('filename', filename),
          MapEntry('asset_id', motionId),
          MapEntry('taken_at', takenAt),
          MapEntry('checksum', checksum),
          const MapEntry('local_albums', ''),
        ]);
        await _dio.post('/api/photos/upload', data: formData);
      }
      _backedUpIds.add(motionId);
      await _saveBackedUpIds();
      _backupDebug('live motion done id=${asset.id}');
    } on DioException catch (e) {
      if (e.response?.statusCode == 409) {
        _backedUpIds.add(motionId); // already stored
        await _saveBackedUpIds();
      } else {
        _backupDebug(
            'live motion FAILED id=${asset.id} status=${e.response?.statusCode}');
        // The next item's check stops the run when the drive blocks.
        if (storageStateOfError(e) case final s?) NodeStorageWatch.refused(s);
      }
    } catch (e) {
      _backupDebug('live motion FAILED id=${asset.id} error=$e');
    } finally {
      _cleanupExportedFile(exported);
    }
  }

  Future<void> _setIdleTimerDisabled(bool disabled) async {
    if (!Platform.isIOS) return;
    try {
      await IosBackgroundUploadService().setIdleTimerDisabled(disabled);
      _backupDebug('idle timer disabled=$disabled');
    } catch (_) {
      // Older native side without this method — backup still works.
    }
  }

  /// Delete the photo_manager export-cache copy once we're done with it.
  /// With thousands of queued assets these copies (full originals in the app
  /// tmp dir) would otherwise pile up and exhaust the phone's disk.
  void _cleanupExportedFile(File? file) {
    if (file == null || !Platform.isIOS) return;
    if (!iosBackupTempFileDeletable(file.path)) return;
    try {
      file.deleteSync();
    } catch (_) {}
  }

  /// Free space by deleting all backed-up local photos, except personal
  /// documents, which stay on the phone.
  /// Returns the number of successfully deleted photos.
  Future<int> freeSpace() async {
    if (_isFreeing) return 0;
    _isFreeing = true;
    _freedCount = 0;
    _freeErrors = 0;
    notifyListeners();

    await loadBackedUpIds();

    final toDelete = _allAssets
        .where((a) => _backedUpIds.contains(a.id) && !isProtectedDocument(a.id))
        .map((a) => a.id)
        .toList();

    if (toDelete.isEmpty) {
      _isFreeing = false;
      notifyListeners();
      return 0;
    }

    try {
      final result = await PhotoManager.editor.deleteWithIds(toDelete);
      _freedCount = result.length;
      _freeErrors = toDelete.length - result.length;
    } catch (e) {
      debugPrint('Free space failed: $e');
      _freeErrors = toDelete.length;
    }

    _isFreeing = false;
    notifyListeners();
    return _freedCount;
  }

  void stopBackup() {
    _isBackingUp = false;
    _signalStop();
    _bgPollTimer?.cancel();
    _bgPollTimer = null;
    notifyListeners();
  }

  @override
  void dispose() {
    _bgPollTimer?.cancel();
    _bgPollTimer = null;
    super.dispose();
  }

  bool isBackedUp(String assetId) => _backedUpIds.contains(assetId);

  /// Pretend to be (or not to be) on iOS in [handOffToIosBackgroundQueue],
  /// so tests on the Mac can reach past its platform check.
  @visibleForTesting
  static bool? debugIsIOSOverride;

  bool get _isIOS => debugIsIOSOverride ?? Platform.isIOS;

  // ── 移动硬盘状态提醒: the node's drive refusing backups ──

  /// Why the node refused [e], when its drive is the reason: the state of a
  /// 503 `storage_unavailable`, or, when the answer was lost (the node can
  /// answer before the body is sent, and a proxy can replace it), the
  /// node's status when it says the drive blocks. Else null.
  Future<String?> _refusalState(DioException e, {Dio? via}) async {
    final state = storageStateOfError(e);
    if (state != null) return state;
    final status = e.response?.statusCode;
    if (status == null || const {502, 503, 504}.contains(status)) {
      return _nodeStorageBlockingState(via: via);
    }
    return null;
  }

  // The status question in flight; callers meanwhile share its answer.
  Future<String?>? _storageQuestion;

  /// The node's drive state when it blocks backup, from GET
  /// /api/system/status; null when it does not, or on any error. One
  /// question at a time: callers while it is out await the same answer.
  Future<String?> _nodeStorageBlockingState({Dio? via}) => _storageQuestion ??=
      _askNodeStorage(via ?? _dio).whenComplete(() => _storageQuestion = null);

  Future<String?> _askNodeStorage(Dio dio) async {
    try {
      final resp = await dio.get(
        '/api/system/status',
        options: Options(
          sendTimeout: const Duration(seconds: 10),
          receiveTimeout: const Duration(seconds: 10),
        ),
      );
      final data = resp.data;
      final state = StorageHealthInfo.fromStatus(
              data is Map ? Map<String, dynamic>.from(data) : null)
          ?.state;
      return storageBlocks(state) ? state : null;
    } catch (_) {
      return null;
    }
  }

  /// Drains the native session; when some failure there was a 503, asks the
  /// node once whether its drive blocks backup (移动硬盘状态提醒). If it does:
  /// NodeStorageWatch.refused(state) (the loop-top check stops the feeder) and
  /// those items' http_503 issues are cleared — nothing is wrong with them;
  /// the drain already dropped them from the native queue, so the next run
  /// sends them again. If it does not, the http_503 issues stay.
  @visibleForTesting
  Future<List<String>> drainNativeUploads(
      IosBackgroundUploadService svc) async {
    final drain = await svc.drainUploads();
    final refused = [
      for (final e in drain.failedCodes.entries)
        if (e.value == BackupIssueCode.http(503)) e.key,
    ];
    if (refused.isNotEmpty) {
      final state = await _nodeStorageBlockingState();
      if (state != null) {
        NodeStorageWatch.refused(state);
        _backupDebug('background uploads refused n=${refused.length} '
            'node storage $state');
        _issues.removeWhere((id, _) => refused.contains(id));
        try {
          await _issueStore.clear(refused);
        } catch (_) {}
      }
    }
    return drain.completed;
  }

  bool get _shouldUseIosBackgroundUpload {
    if (!Platform.isIOS) return false;
    // Only the https relay uses the native background session: it survives lock
    // but iOS throttles it hard (chunks trickle, then stall for minutes) — only
    // worth it when off-network and the app is backgrounded anyway.
    //
    // A LAN node is fast and low-latency, so it uploads in the FOREGROUND
    // (direct resumable) where it rips through at full speed with no
    // background-scheduling stalls. The P2P loopback is foreground-only too.
    return serverUrl.toLowerCase().startsWith('https://');
  }

  Future<void> loadBackedUpIds() async {
    if (Platform.isIOS) {
      await drainNativeUploads(IosBackgroundUploadService());
    }
    final prefs = await SharedPreferences.getInstance();
    // Reload from disk to pick up changes from foreground service isolate
    await prefs.reload();
    final ids = prefs.getStringList('backed_up_ids') ?? [];
    _backedUpIds.clear();
    _backedUpIds.addAll(ids);
    await _syncBackedUpIdsFromServer();
    await _reloadIssues();
  }

  Future<void> _syncBackedUpIdsFromServer() async {
    try {
      final ids = backedUpAssetIdsLoader != null
          ? await backedUpAssetIdsLoader!()
          : await _fetchBackedUpAssetIds();
      if (ids.isEmpty) return;

      var changed = false;
      for (final id in ids) {
        if (id.isNotEmpty) {
          changed = _backedUpIds.add(id) || changed;
        }
      }
      if (changed) {
        await _saveBackedUpIds();
      }
    } catch (_) {
      // Local cache is still useful when the server is temporarily unreachable.
    }
  }

  Future<List<String>> _fetchBackedUpAssetIds() async {
    final resp = await _dio.get('/api/photos/backed-up-assets');
    final ids = resp.data['asset_ids'] as List<dynamic>?;
    if (ids == null) return [];
    return ids.whereType<String>().toList();
  }

  Future<Map<String, List<LocalAlbumInfo>>> _buildLocalAlbumMemberships(
    List<AssetPathEntity> albums,
  ) async {
    final memberships = <String, List<LocalAlbumInfo>>{};
    for (final album in albums) {
      if (album.isAll) continue;
      final count = await album.assetCountAsync;
      if (count == 0) continue;

      final albumInfo = LocalAlbumInfo(
        id: album.id,
        name: album.name.isEmpty ? '未命名相册' : album.name,
      );
      final assets = await album.getAssetListRange(start: 0, end: count);
      for (final asset in assets) {
        memberships
            .putIfAbsent(asset.id, () => <LocalAlbumInfo>[])
            .add(albumInfo);
      }
    }
    return memberships;
  }

  Future<void> _saveBackedUpIds() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setStringList('backed_up_ids', _backedUpIds.toList());
    // Backed up now: whatever went wrong before no longer applies.
    await _pruneIssues();
  }

  /// Get thumbnail bytes for a local asset.
  static Future<Uint8List?> getThumbnail(AssetEntity asset,
      {int width = 256, int height = 256}) {
    return asset.thumbnailDataWithSize(ThumbnailSize(width, height),
        quality: 85);
  }
}

void _backupDebug(String message) {
  // Persisted so TestFlight builds can inspect/copy it from the log screen.
  appLog('backup', message);
  assert(() {
    debugPrint('[backup-service] $message');
    return true;
  }());
}
