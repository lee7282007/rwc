import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/foundation.dart';

import '../services/storage_health_status.dart';

/// The desktop's OS for the 移动硬盘 wording. Tests set the override so the
/// strings do not depend on the machine running them.
@visibleForTesting
DesktopOs? debugDesktopOsOverride;

DesktopOs currentDesktopOs() =>
    debugDesktopOsOverride ??
    (Platform.isMacOS
        ? DesktopOs.macos
        : Platform.isWindows
            ? DesktopOs.windows
            : DesktopOs.other);

/// Reads the local node's check of its data drive (移动硬盘状态提醒) for the
/// sidebar, so the desktop warns on every page, not only in 设置.
///
/// On 2026-10-08 the drive went read-only and backup stopped for hours with
/// nothing on screen. The node checks the drive every minute; this reads its
/// status as often, and the data folder (from /api/config, which the public
/// status never carries) just before, to name the drive.
class StorageHealthWatch extends ValueNotifier<StorageHealthInfo?> {
  StorageHealthWatch(
    this._fetchStatus, {
    Future<String?> Function()? fetchDataDir,
    this.interval = const Duration(minutes: 1),
  })  : _fetchDataDir = fetchDataDir,
        super(null);

  final Future<Map<String, dynamic>> Function() _fetchStatus;
  final Future<String?> Function()? _fetchDataDir;
  final Duration interval;
  Timer? _timer;
  bool _disposed = false;
  String? _dataDir;

  /// The node's data folder as last read; null until read.
  String? get dataDir => _dataDir;

  /// Read now, then every [interval].
  void start() {
    _timer?.cancel();
    unawaited(refresh());
    _timer = Timer.periodic(interval, (_) => unawaited(refresh()));
  }

  Future<void> refresh() async {
    var dirChanged = false;
    final fetchDataDir = _fetchDataDir;
    if (fetchDataDir != null) {
      try {
        final dir = await fetchDataDir();
        if (_disposed) return;
        if (dir != _dataDir) {
          _dataDir = dir;
          dirChanged = true;
        }
      } catch (_) {
        // The node restarting or busy: keep the folder it named last.
        if (_disposed) return;
      }
    }

    final Map<String, dynamic> status;
    try {
      status = await _fetchStatus();
    } catch (_) {
      // Keep what it said last; a new folder still renames the drive.
      if (dirChanged && !_disposed) notifyListeners();
      return;
    }
    if (_disposed) return;
    final before = value;
    value = StorageHealthInfo.fromStatus(status);
    // A fresh info always notifies; an unchanged null does not.
    if (dirChanged && identical(before, value)) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _timer?.cancel();
    super.dispose();
  }
}
