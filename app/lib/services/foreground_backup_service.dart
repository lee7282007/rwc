import 'dart:convert';
import 'dart:io' show Platform;
import 'package:flutter/foundation.dart';
import 'package:flutter_foreground_task/flutter_foreground_task.dart';
import 'app_logger.dart';
import 'backup_task_handler.dart';
import 'storage_health_status.dart';

class ForegroundBackupService extends ChangeNotifier {
  bool _isBackingUp = false;
  int _uploadedCount = 0;
  int _totalToUpload = 0;
  String? _error;
  bool _done = false;
  final List<String> _debugLog = [];

  bool get isBackingUp => _isBackingUp;
  int get uploadedCount => _uploadedCount;
  int get totalToUpload => _totalToUpload;
  String? get error => _error;
  bool get isDone => _done;
  List<String> get debugLog => _debugLog;

  /// Initialize the foreground task configuration. Call once at app startup.
  static Future<void> init() async {
    if (!Platform.isAndroid) return;

    FlutterForegroundTask.init(
      androidNotificationOptions: AndroidNotificationOptions(
        channelId: 'rwc_backup',
        channelName: '照片备份',
        channelDescription: 'RWC 后台备份进度',
        channelImportance: NotificationChannelImportance.LOW,
        priority: NotificationPriority.LOW,
        playSound: false,
        enableVibration: false,
      ),
      iosNotificationOptions: const IOSNotificationOptions(),
      foregroundTaskOptions: ForegroundTaskOptions(
        eventAction: ForegroundTaskEventAction.nothing(),
        autoRunOnBoot: false,
        autoRunOnMyPackageReplaced: false,
        allowWakeLock: true,
        allowWifiLock: true,
      ),
    );
  }

  /// Start the foreground backup service.
  Future<void> startBackup() async {
    if (!Platform.isAndroid) return;
    if (_isBackingUp) return;

    _isBackingUp = true;
    _uploadedCount = 0;
    _totalToUpload = 0;
    _error = null;
    _done = false;
    _debugLog.clear();
    _debugLog.add('[${_ts()}] 启动前台服务...');
    notifyListeners();

    // Register data callback
    FlutterForegroundTask.addTaskDataCallback(_onReceiveData);

    final result = await FlutterForegroundTask.startService(
      serviceId: 200,
      notificationTitle: '正在备份照片',
      notificationText: '准备中...',
      callback: startCallback,
    );

    if (result is! ServiceRequestSuccess) {
      _isBackingUp = false;
      final msg = '$result';
      _error = '无法启动备份服务: $msg';
      _debugLog.add('[${_ts()}] 启动失败: $msg');
      notifyListeners();
    } else {
      _debugLog.add('[${_ts()}] 前台服务已启动');
      notifyListeners();
    }
  }

  /// Stop the running backup.
  Future<void> stopBackup() async {
    if (!Platform.isAndroid) return;
    _debugLog.add('[${_ts()}] 发送停止指令');
    FlutterForegroundTask.sendDataToTask('stop');
    // Service will stop itself after the loop exits
  }

  /// Reconnect to a running foreground service (e.g. after app reopen).
  Future<void> reconnectToRunningService() async {
    if (!Platform.isAndroid) return;
    FlutterForegroundTask.addTaskDataCallback(_onReceiveData);
    if (await FlutterForegroundTask.isRunningService) {
      _isBackingUp = true;
      _debugLog.add('[${_ts()}] 重连到运行中的服务');
      notifyListeners();
    }
  }

  void _onReceiveData(Object data) {
    if (data is! String) return;
    try {
      final map = jsonDecode(data) as Map<String, dynamic>;
      _uploadedCount = map['uploaded'] as int? ?? _uploadedCount;
      _totalToUpload = map['total'] as int? ?? _totalToUpload;
      final done = map['done'] as bool? ?? false;
      final error = map['error'] as String?;
      final log = map['log'] as String?;
      // The task's isolate cannot reach NodeStorageWatch: it reports the
      // node's drive refusing backups here (移动硬盘状态提醒).
      final storageState = map['storage_state'] as String?;
      if (storageState != null) NodeStorageWatch.refused(storageState);

      if (log != null) {
        _debugLog.add('[${_ts()}] $log');
        appLog('fg-backup', log);
      }

      if (error != null) {
        _error = error;
        _debugLog.add('[${_ts()}] 错误: $error');
        appLog('fg-backup', '错误: $error');
      }

      if (done) {
        _isBackingUp = false;
        _done = true;
        _debugLog.add('[${_ts()}] 备份完成: $_uploadedCount/$_totalToUpload');
        FlutterForegroundTask.removeTaskDataCallback(_onReceiveData);
      }

      notifyListeners();
    } catch (e) {
      _debugLog.add('[${_ts()}] 解析消息失败: $e');
    }
  }

  String _ts() => DateTime.now().toString().substring(11, 19);

  @override
  void dispose() {
    FlutterForegroundTask.removeTaskDataCallback(_onReceiveData);
    super.dispose();
  }
}
