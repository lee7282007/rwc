import 'dart:async';

import 'package:flutter/foundation.dart';

/// The sidebar's warning line when WeChat's keys need fetching again.
const String wechatKeysSidebarLabel = '微信需要重新获取密钥';

/// The 设置 › 微信聊天记录 notice, and its tooltip in the sidebar.
const String wechatKeysNotice = '微信重装或重新登录后，需要重新获取一次密钥，聊天记录才能继续备份。已备份的记录不受影响。';

/// Added to the notice when the 微信 plugin, which fetches the keys, is not
/// installed.
const String wechatKeysPluginHint = '安装「微信」插件后可以一键获取';

/// The node's key state from `/wechat/status` (`keys`): whether the stored
/// keys still decrypt WeChat's databases.
@immutable
class WechatKeysInfo {
  const WechatKeysInfo(
      {required this.state, required this.since, this.dbsFailing = 0});

  /// ok, missing or bad.
  final String state;

  /// When the node entered [state].
  final DateTime since;

  /// How many of WeChat's databases the latest pass could not decrypt.
  final int dbsFailing;

  /// The keys are missing or stale: ask the owner to fetch them again.
  bool get needsRefresh => state == 'missing' || state == 'bad';

  /// The `keys` section of a status, or null when there is none (an older
  /// node, or no sync pass yet).
  static WechatKeysInfo? fromStatus(Map<String, dynamic>? status) {
    final keys = status?['keys'];
    if (keys is! Map) return null;
    final state = keys['state'];
    if (state is! String || state.isEmpty) return null;
    final since = (keys['since'] as num?)?.toInt() ?? 0;
    return WechatKeysInfo(
      state: state,
      since: DateTime.fromMillisecondsSinceEpoch(since * 1000),
      dbsFailing: (keys['dbs_failing'] as num?)?.toInt() ?? 0,
    );
  }

  @override
  bool operator ==(Object other) =>
      other is WechatKeysInfo &&
      other.state == state &&
      other.since == since &&
      other.dbsFailing == dbsFailing;

  @override
  int get hashCode => Object.hash(state, since, dbsFailing);
}

/// Reads the node's WeChat key state for the sidebar, so the reminder shows
/// on every page, not only in 设置. Null while WeChat sync is off, the node
/// has not said, or the loopback server is not up.
class WechatKeysWatch extends ValueNotifier<WechatKeysInfo?> {
  WechatKeysWatch(this._fetchStatus,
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
    WechatKeysInfo? next;
    try {
      next = WechatKeysInfo.fromStatus(await _fetchStatus());
    } catch (_) {
      // WeChat sync off (no route), or the node restarting: no reminder.
      next = null;
    }
    if (_disposed) return;
    value = next;
  }

  @override
  void dispose() {
    _disposed = true;
    _timer?.cancel();
    super.dispose();
  }
}
