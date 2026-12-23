import 'dart:async';

import 'package:flutter/foundation.dart';

import '../services/relay_cert_status.dart';

/// Reads the local node's check of the relay certificate (中转证书到期提醒)
/// for the sidebar, so the desktop warns on every page, not only in 设置.
///
/// The node checks every 6 hours; reading its status once a minute is cheap
/// (设置 already reads it every 10 seconds while open) and keeps the hours
/// left in the text current.
class RelayCertWatch extends ValueNotifier<RelayCertInfo?> {
  RelayCertWatch(this._fetchStatus,
      {this.interval = const Duration(minutes: 1)})
      : super(null);

  final Future<Map<String, dynamic>> Function() _fetchStatus;
  final Duration interval;
  Timer? _timer;
  bool _disposed = false;

  /// Read now, then every [interval].
  void start() {
    _timer?.cancel();
    unawaited(refresh());
    _timer = Timer.periodic(interval, (_) => unawaited(refresh()));
  }

  Future<void> refresh() async {
    final Map<String, dynamic> status;
    try {
      status = await _fetchStatus();
    } catch (_) {
      // The node restarting or busy: keep what it said last.
      return;
    }
    if (_disposed) return;
    value = RelayCertInfo.fromStatus(status);
  }

  @override
  void dispose() {
    _disposed = true;
    _timer?.cancel();
    super.dispose();
  }
}
