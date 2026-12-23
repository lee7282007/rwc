import 'dart:async';
import 'dart:convert';
import 'package:dio/dio.dart';
import 'package:flutter_foreground_task/flutter_foreground_task.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:shared_preferences/shared_preferences.dart';
import '../models/local_album.dart';
import 'backup_service.dart';
import 'connection_service.dart';
import 'file_hash.dart';
import 'resumable_upload_client.dart';
import 'storage_health_status.dart';

// Entry point for the foreground service isolate.
// Must be top-level or static, annotated with @pragma.
@pragma('vm:entry-point')
void startCallback() {
  FlutterForegroundTask.setTaskHandler(BackupTaskHandler());
}

class BackupTaskHandler extends TaskHandler {
  bool _stopped = false;
  int _uploaded = 0;
  int _total = 0;
  int _consecutiveFailures = 0;
  static const _maxConsecutiveFailures = 5;
  static const _maxRetries = 3;

  @override
  Future<void> onStart(DateTime timestamp, TaskStarter starter) async {
    _stopped = false;
    _uploaded = 0;
    _total = 0;
    _consecutiveFailures = 0;

    _sendLog('备份服务启动');

    try {
      await _runBackup();
    } catch (e, st) {
      _sendLog('备份异常: $e\n$st');
      _sendProgress(error: '备份异常: $e');
    }

    // Signal completion
    _sendLog('备份服务结束, uploaded=$_uploaded, total=$_total');
    _sendProgress(done: true);
    await FlutterForegroundTask.stopService();
  }

  Future<void> _runBackup() async {
    // Read server URL and device ID from SharedPreferences
    _sendLog('读取 SharedPreferences...');
    final prefs = await SharedPreferences.getInstance();
    final serverUrl = prefs.getString('server_url');
    final pairedIP = prefs.getString('paired_server_ip');
    final pairedPort = prefs.getInt('paired_server_port') ??
        ConnectionService.defaultServicePort;
    final deviceId = prefs.getString('device_id');

    _sendLog(
        'server_url=$serverUrl, paired_ip=$pairedIP, device_id=${deviceId ?? "null"}');

    final baseUrl = pairedIP != null && pairedIP.isNotEmpty
        ? ConnectionService.buildServerUrl(pairedIP, servicePort: pairedPort)
        : serverUrl;

    if (baseUrl == null || baseUrl.isEmpty) {
      _sendLog('错误: 未找到服务器地址');
      _sendProgress(error: '未找到服务器地址');
      return;
    }

    _sendLog('使用服务器: $baseUrl');

    final dio = Dio(BaseOptions(
      baseUrl: baseUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(minutes: 10),
      sendTimeout: const Duration(minutes: 10),
      headers: {
        if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
      },
    ));

    // Test connection
    try {
      final resp = await dio.get('/api/system/status');
      _sendLog('服务器连接成功: ${resp.statusCode}');
    } catch (e) {
      _sendLog('服务器连接失败: $e');
      _sendProgress(error: '无法连接服务器: $e');
      return;
    }

    // Load already-backed-up IDs
    final backedUpIds = Set<String>.from(
      prefs.getStringList('backed_up_ids') ?? [],
    );
    _sendLog('已备份ID数: ${backedUpIds.length}');

    // Skip permission request in foreground service (no Activity context).
    // Permission is already granted from the main UI.
    PhotoManager.setIgnorePermissionCheck(true);
    _sendLog('跳过权限请求（前台服务无 Activity）');

    _sendLog('扫描本地相册...');
    final albums = await PhotoManager.getAssetPathList(
      type: RequestType.common,
      hasAll: true,
    );
    _sendLog('相册数: ${albums.length}');
    if (albums.isEmpty) {
      _sendLog('没有找到相册');
      _sendProgress(done: true);
      return;
    }

    final allAlbum = albums.firstWhere(
      (album) => album.isAll,
      orElse: () => albums.first,
    );
    final count = await allAlbum.assetCountAsync;
    _sendLog('相册 "${allAlbum.name}" 共 $count 张照片');
    final assets = await allAlbum.getAssetListRange(start: 0, end: count);
    _sendLog('读取到 ${assets.length} 张照片');
    final albumMembershipsByAssetId = await _buildLocalAlbumMemberships(albums);

    // Filter out already backed up
    final toUpload = assets.where((a) => !backedUpIds.contains(a.id)).toList();
    _total = toUpload.length;
    _uploaded = 0;
    _sendLog('需要上传: $_total 张 (跳过已备份 ${assets.length - _total} 张)');

    if (_total == 0) {
      _sendLog('所有照片已备份');
      _sendProgress(done: true);
      return;
    }

    _sendProgress();
    _updateNotification();

    for (final asset in toUpload) {
      if (_stopped) {
        _sendLog('用户停止备份');
        break;
      }

      bool success = false;
      String? lastError;
      // The node refused the item because its drive cannot take a backup
      // (移动硬盘状态提醒): no retry, and the run stops.
      String? storageRefused;
      for (int retry = 0; retry < _maxRetries && !_stopped; retry++) {
        try {
          final file = await backupFileForAsset(asset)
              .timeout(const Duration(minutes: 10), onTimeout: () => null);
          if (file == null) {
            _sendLog('跳过: ${asset.id} (文件不可读)');
            success = true; // skip unreadable files
            break;
          }

          // Stream SHA256 to avoid loading entire file into memory
          final checksum = await sha256OfFile(file.path);

          // Check duplicate
          final isDup = await _checkDuplicate(dio, checksum);
          if (isDup) {
            backedUpIds.add(asset.id);
            await _saveBackedUpIds(prefs, backedUpIds);
            success = true;
            break;
          }

          final filename = backupFilenameForAsset(asset, file);
          final takenAt = asset.createDateTime.toUtc().toIso8601String();
          final localAlbums = localAlbumsUploadField(
            albumMembershipsByAssetId[asset.id] ?? const [],
          );

          final fileSize = await file.length();
          if (fileSize >= largeFileThresholdBytes) {
            // Large videos: chunked resumable upload, continues after
            // interruption instead of restarting from zero.
            final ok = await ResumableUploadClient(dio).upload(
              file: file,
              filename: filename,
              checksum: checksum,
              assetId: asset.id,
              takenAt: takenAt,
              localAlbums: localAlbums,
            );
            if (ok) {
              backedUpIds.add(asset.id);
              await _saveBackedUpIds(prefs, backedUpIds);
              success = true;
              break;
            }
            continue;
          }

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

          await dio.post('/api/photos/upload', data: formData);
          backedUpIds.add(asset.id);
          await _saveBackedUpIds(prefs, backedUpIds);
          success = true;
          break;
        } catch (e) {
          final s = storageStateOfError(e);
          if (s != null && storageBlocks(s)) {
            storageRefused = s;
            break;
          }
          lastError = '$e';
          if (retry < _maxRetries - 1) {
            await Future.delayed(Duration(seconds: 2 * (retry + 1)));
          }
        }
      }

      if (storageRefused != null) {
        // Not a failure of the item: it stays queued for the next run, which
        // the app starts once the node says its drive is fine.
        _sendLog('电脑上的移动硬盘不能写入（$storageRefused），停止备份');
        _sendProgress(
          error: phoneStorageWarning(storageRefused),
          storageState: storageRefused,
        );
        break;
      }

      _uploaded++;

      if (success) {
        _consecutiveFailures = 0;
      } else {
        _consecutiveFailures++;
        _sendLog(
            '上传失败 #$_consecutiveFailures: ${asset.title ?? asset.id} - $lastError');
        if (_consecutiveFailures >= _maxConsecutiveFailures) {
          _sendLog('连续$_maxConsecutiveFailures张失败，停止');
          _sendProgress(error: '连续$_maxConsecutiveFailures张上传失败，停止备份');
          break;
        }
      }

      // Log every 10 photos
      if (_uploaded % 10 == 0 || _uploaded == _total) {
        _sendLog('进度: $_uploaded/$_total');
      }

      _sendProgress();
      _updateNotification();
    }

    _sendLog(
        '上传循环结束, uploaded=$_uploaded, total=$_total, backedUp=${backedUpIds.length}');
  }

  Future<bool> _checkDuplicate(Dio dio, String checksum) async {
    try {
      final resp = await dio.post('/api/photos/check-duplicates', data: {
        'checksums': [checksum],
      });
      final existing = resp.data['existing'] as List<dynamic>?;
      return existing != null && existing.contains(checksum);
    } catch (_) {
      return false;
    }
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

  Future<void> _saveBackedUpIds(
      SharedPreferences prefs, Set<String> ids) async {
    await prefs.setStringList('backed_up_ids', ids.toList());
  }

  void _sendProgress({bool done = false, String? error, String? storageState}) {
    final data = jsonEncode({
      'uploaded': _uploaded,
      'total': _total,
      'done': done,
      if (error != null) 'error': error,
      // The node's drive state, for NodeStorageWatch in the app's isolate.
      if (storageState != null) 'storage_state': storageState,
    });
    FlutterForegroundTask.sendDataToMain(data);
  }

  void _sendLog(String message) {
    final data = jsonEncode({
      'uploaded': _uploaded,
      'total': _total,
      'done': false,
      'log': message,
    });
    FlutterForegroundTask.sendDataToMain(data);
  }

  void _updateNotification() {
    FlutterForegroundTask.updateService(
      notificationTitle: '正在备份照片',
      notificationText: '$_uploaded / $_total',
    );
  }

  @override
  void onRepeatEvent(DateTime timestamp) {
    // Not used — we drive progress from the upload loop
  }

  @override
  void onReceiveData(Object data) {
    if (data == 'stop') {
      _stopped = true;
    }
  }

  @override
  Future<void> onDestroy(DateTime timestamp) async {
    _stopped = true;
  }
}
