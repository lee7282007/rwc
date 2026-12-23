import 'dart:convert';

import 'package:shared_preferences/shared_preferences.dart';

import 'phone_sync_models.dart';

/// Normal gap between two attempts of one kind (spec: 至少间隔 10 分钟).
const phoneSyncMinInterval = Duration(minutes: 10);

/// Gap after a `network` failure: the URL may simply have been stale.
const phoneSyncRetryInterval = Duration(minutes: 1);

/// Gap after an error only the user or an admin can fix (old_node,
/// backup_disabled, relay_not_ready on the relay).
const phoneSyncBackoffInterval = Duration(hours: 6);

/// Why the last attempt of one kind failed, as stored in
/// [PhoneSyncStatus.error].
class PhoneSyncError {
  static const denied = 'denied';
  static const readFailed = 'read_failed';
  static const oldNode = 'old_node';
  static const relayNotReady = 'relay_not_ready';
  static const unauthorized = 'unauthorized';
  static const backupDisabled = 'backup_disabled';
  static const tooLarge = 'too_large';
  static const network = 'network';
  static const server = 'server';
}

/// What 我的 → 日历和通讯录 shows for a failed attempt.
String phoneSyncErrorText(String code) => switch (code) {
      PhoneSyncError.denied => '未授权，请到系统设置里打开',
      PhoneSyncError.readFailed => '读取失败，详情见运行日志',
      PhoneSyncError.oldNode => '请更新桌面端，更新后点“立即同步”',
      PhoneSyncError.relayNotReady => '中转暂不支持，连上家里的 Wi-Fi 后会自动同步',
      PhoneSyncError.unauthorized => '登录已过期，请重新登录',
      PhoneSyncError.backupDisabled => '电脑上关闭了手机备份，打开后点“立即同步”',
      PhoneSyncError.tooLarge => '数据太大，存储节点拒收',
      PhoneSyncError.network => '连不上存储节点，稍后自动重试',
      PhoneSyncError.server => '存储节点出错，稍后自动重试',
      _ => '同步失败',
    };

/// The last sync of one kind, kept in prefs as JSON.
class PhoneSyncStatus {
  const PhoneSyncStatus(
      {this.lastSuccessAt, this.lastAttemptAt, this.count = 0, this.error});

  final DateTime? lastSuccessAt;
  final DateTime? lastAttemptAt;

  /// Items on the phone at the last successful sync.
  final int count;

  /// PhoneSyncError code of the last attempt; null when it succeeded.
  final String? error;

  static const empty = PhoneSyncStatus();

  PhoneSyncStatus copyWith({
    DateTime? lastSuccessAt,
    DateTime? lastAttemptAt,
    int? count,
    String? error,
    bool clearError = false,
  }) =>
      PhoneSyncStatus(
        lastSuccessAt: lastSuccessAt ?? this.lastSuccessAt,
        lastAttemptAt: lastAttemptAt ?? this.lastAttemptAt,
        count: count ?? this.count,
        error: clearError ? null : (error ?? this.error),
      );

  Map<String, Object?> toJson() => {
        'last_success_at': lastSuccessAt?.millisecondsSinceEpoch,
        'last_attempt_at': lastAttemptAt?.millisecondsSinceEpoch,
        'count': count,
        'error': error,
      };

  factory PhoneSyncStatus.fromJson(Map<String, Object?> json) {
    DateTime? at(Object? v) =>
        v is num ? DateTime.fromMillisecondsSinceEpoch(v.toInt()) : null;
    final count = json['count'];
    final error = json['error'];
    return PhoneSyncStatus(
      lastSuccessAt: at(json['last_success_at']),
      lastAttemptAt: at(json['last_attempt_at']),
      count: count is num ? count.toInt() : 0,
      error: error is String && error.isNotEmpty ? error : null,
    );
  }
}

/// Whether a launch/resume sync of this kind may run now (D28). [baseUrl] is
/// the URL it would use.
bool phoneSyncDue(PhoneSyncStatus s, DateTime now, {required String baseUrl}) {
  final last = s.lastAttemptAt;
  if (last == null) return true;
  final elapsed = now.difference(last);
  if (elapsed.isNegative) return true; // the clock went back
  return switch (s.error) {
    // Checking access again is cheap, and the user may just have granted it.
    PhoneSyncError.denied => true,
    // The relay can't reach the new endpoints yet; LAN and 直连 can.
    PhoneSyncError.relayNotReady =>
      !baseUrl.startsWith('https://') || elapsed >= phoneSyncBackoffInterval,
    // Only an update or a desktop switch fixes these; 立即同步 skips the wait.
    PhoneSyncError.oldNode ||
    PhoneSyncError.backupDisabled =>
      elapsed >= phoneSyncBackoffInterval,
    // Often just a stale URL (dead P2P loopback, another network's LAN).
    PhoneSyncError.network => elapsed >= phoneSyncRetryInterval,
    _ => elapsed >= phoneSyncMinInterval,
  };
}

/// The two toggles and the last status per kind, in SharedPreferences.
class PhoneSyncSettings {
  const PhoneSyncSettings();

  /// phone_sync_calendar_enabled / phone_sync_contacts_enabled
  static String enabledKey(PhoneDataKind k) =>
      'phone_sync_${k.pathSegment}_enabled';

  /// phone_sync_status_calendar / phone_sync_status_contacts (JSON string)
  static String statusKey(PhoneDataKind k) =>
      'phone_sync_status_${k.pathSegment}';

  Future<bool> isEnabled(PhoneDataKind kind) async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getBool(enabledKey(kind)) ?? false;
  }

  Future<void> setEnabled(PhoneDataKind kind, bool enabled) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(enabledKey(kind), enabled);
  }

  /// The saved status; empty when none was saved or it can't be read.
  Future<PhoneSyncStatus> status(PhoneDataKind kind) async {
    final prefs = await SharedPreferences.getInstance();
    final raw = prefs.getString(statusKey(kind));
    if (raw == null || raw.isEmpty) return PhoneSyncStatus.empty;
    try {
      final json = jsonDecode(raw);
      return json is Map<String, Object?>
          ? PhoneSyncStatus.fromJson(json)
          : PhoneSyncStatus.empty;
    } on FormatException {
      return PhoneSyncStatus.empty;
    }
  }

  Future<void> saveStatus(PhoneDataKind kind, PhoneSyncStatus status) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(statusKey(kind), jsonEncode(status.toJson()));
  }
}
