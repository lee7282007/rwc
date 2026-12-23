import 'package:flutter/material.dart';

import '../services/app_logger.dart';
import '../services/connection_service.dart';
import '../services/current_node.dart';
import '../services/phone_sync_models.dart';
import '../services/phone_sync_service.dart';
import '../services/phone_sync_settings.dart';
import 'pb_phone.dart';

/// Thousands grouping for the status line: 8342 → "8,342".
String phoneSyncCount(int n) {
  if (n < 0) return '-${phoneSyncCount(-n)}';
  final digits = n.toString();
  final out = StringBuffer();
  for (var i = 0; i < digits.length; i++) {
    if (i > 0 && (digits.length - i) % 3 == 0) out.write(',');
    out.write(digits[i]);
  }
  return out.toString();
}

/// How long ago [at] was: 刚刚, N 分钟前, N 小时前, else the local date M月D日.
String phoneSyncAgo(DateTime at, DateTime now) {
  final diff = now.difference(at);
  if (diff < const Duration(minutes: 1)) return '刚刚';
  if (diff < const Duration(hours: 1)) return '${diff.inMinutes} 分钟前';
  if (diff < const Duration(days: 1)) return '${diff.inHours} 小时前';
  final local = at.toLocal();
  return '${local.month}月${local.day}日';
}

/// The line under 备份日历 / 备份通讯录.
String phoneSyncToggleSubtitle({
  required bool enabled,
  required PhoneSyncStatus status,
}) {
  if (!enabled) return '关闭';
  final error = status.error;
  if (error != null && error.isNotEmpty) return phoneSyncErrorText(error);
  if (status.lastSuccessAt == null) return '已开启，等待同步';
  return '已开启';
}

/// The line under 立即同步, e.g. "日程 8,342 条 · 联系人 612 个 · 10 分钟前".
/// A kind counts only while its switch is on and after it synced once.
String phoneSyncStatusLine({
  required bool calendarOn,
  required PhoneSyncStatus calendar,
  required bool contactsOn,
  required PhoneSyncStatus contacts,
  required DateTime now,
}) {
  final parts = <String>[];
  DateTime? newest;
  final calendarAt = calendarOn ? calendar.lastSuccessAt : null;
  if (calendarAt != null) {
    parts.add('日程 ${phoneSyncCount(calendar.count)} 条');
    newest = calendarAt;
  }
  final contactsAt = contactsOn ? contacts.lastSuccessAt : null;
  if (contactsAt != null) {
    parts.add('联系人 ${phoneSyncCount(contacts.count)} 个');
    if (newest == null || contactsAt.isAfter(newest)) newest = contactsAt;
  }
  if (newest == null) {
    return calendarOn || contactsOn ? '尚未同步' : '未开启';
  }
  parts.add(phoneSyncAgo(newest, now));
  return parts.join(' · ');
}

/// The section footnote. iOS keeps about a month of past iCloud, CalDAV and
/// Exchange events by default, and the node can only back up what the phone
/// holds, so iPhone users are asked to widen the window first.
String phoneDataSyncFootnote({required bool ios}) {
  const kept = '备份到你自己的存储节点，手机上删掉的也会保留。';
  if (!ios) return kept;
  return '$kept'
      'iPhone 默认只保留最近一个月的旧日程，要备份更早的，'
      '请在系统设置的“日历”里把“同步”改为“所有事件”。';
}

/// 我的 → 日历和通讯录: the 备份日历 and 备份通讯录 switches, and 立即同步
/// with the last sync's counts.
class PhoneDataSyncSection extends StatefulWidget {
  const PhoneDataSyncSection({
    super.key,
    this.service,
    this.nodeUrl,
    this.deviceId,
  });

  /// Injectable for tests; defaults to [PhoneSyncService.instance].
  final PhoneSyncService? service;

  /// The node to sync to. Defaults to the connection HomeScreen is using
  /// (LAN, 直连 or 中转), else the saved server.
  final Future<String?> Function()? nodeUrl;

  /// This phone's device id. Defaults to the one photo backup uses.
  final Future<String?> Function()? deviceId;

  @override
  State<PhoneDataSyncSection> createState() => _PhoneDataSyncSectionState();
}

class _PhoneDataSyncSectionState extends State<PhoneDataSyncSection> {
  late final PhoneSyncService _service =
      widget.service ?? PhoneSyncService.instance;
  final Map<PhoneDataKind, bool> _enabled = {
    for (final kind in PhoneDataKind.values) kind: false,
  };
  final Map<PhoneDataKind, PhoneSyncStatus> _status = {
    for (final kind in PhoneDataKind.values) kind: PhoneSyncStatus.empty,
  };

  /// Kinds whose switch is waiting on enable/disable (the permission prompt).
  /// Their switch is disabled, and a reload leaves their value alone.
  final Set<PhoneDataKind> _toggling = {};

  /// A sync started from this card is in flight.
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _service.revision.addListener(_reload);
    _reload();
  }

  @override
  void dispose() {
    _service.revision.removeListener(_reload);
    super.dispose();
  }

  Future<void> _reload() async {
    final enabled = <PhoneDataKind, bool>{};
    final status = <PhoneDataKind, PhoneSyncStatus>{};
    for (final kind in PhoneDataKind.values) {
      enabled[kind] = await _service.settings.isEnabled(kind);
      status[kind] = await _service.settings.status(kind);
    }
    if (!mounted) return;
    setState(() {
      // While the permission prompt is up the saved value is still the old
      // one; the switch keeps the user's choice until _toggle's own reload.
      for (final e in enabled.entries) {
        if (!_toggling.contains(e.key)) _enabled[e.key] = e.value;
      }
      _status.addAll(status);
    });
  }

  Future<String?> _nodeUrl() async {
    final custom = widget.nodeUrl;
    if (custom != null) return custom();
    return CurrentNode.url.value ?? await ConnectionService().getSavedServer();
  }

  Future<String?> _deviceId() {
    final custom = widget.deviceId;
    if (custom != null) return custom();
    return ConnectionService().getDeviceId();
  }

  Future<void> _toggle(PhoneDataKind kind, bool on) async {
    setState(() {
      _toggling.add(kind);
      _enabled[kind] = on;
    });
    PhoneDataAccess? access;
    try {
      if (on) {
        access = await _service.enable(kind);
      } else {
        await _service.disable(kind);
      }
    } catch (e) {
      appLog(kind.pathSegment, 'switch failed: $e');
    } finally {
      _toggling.remove(kind);
      await _reload();
    }
    if (access != PhoneDataAccess.granted) return;
    final url = await _nodeUrl();
    if (url == null || url.isEmpty) return;
    final deviceId = await _deviceId();
    await _run(
      () => _service.syncKind(kind, url, deviceId: deviceId, force: true),
    );
  }

  Future<void> _syncNow() async {
    final url = await _nodeUrl();
    if (!mounted) return;
    if (url == null || url.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('还没有连上存储节点'),
          duration: Duration(seconds: 2),
        ),
      );
      return;
    }
    final deviceId = await _deviceId();
    await _run(() => _service.syncNow(url, deviceId: deviceId));
  }

  Future<void> _run(Future<void> Function() sync) async {
    if (!mounted) return;
    setState(() => _busy = true);
    try {
      await sync();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
    await _reload();
  }

  Widget _switchRow(PhoneDataKind kind, IconData icon, String title) {
    final on = _enabled[kind]!;
    final status = _status[kind]!;
    return _PhoneSyncRow(
      icon: icon,
      title: title,
      subtitle: phoneSyncToggleSubtitle(enabled: on, status: status),
      trailing: Switch.adaptive(
        value: on,
        onChanged:
            _toggling.contains(kind) ? null : (value) => _toggle(kind, value),
      ),
      onTap: on && status.error == PhoneSyncError.denied
          ? () => _service.openSettings(kind)
          : null,
    );
  }

  @override
  Widget build(BuildContext context) {
    final calendarOn = _enabled[PhoneDataKind.calendar]!;
    final contactsOn = _enabled[PhoneDataKind.contacts]!;
    final running = _busy ||
        _service.isRunning(PhoneDataKind.calendar) ||
        _service.isRunning(PhoneDataKind.contacts);
    return Column(
      children: [
        _switchRow(PhoneDataKind.calendar, Icons.event_rounded, '备份日历'),
        const PbRowDivider(),
        _switchRow(PhoneDataKind.contacts, Icons.contacts_rounded, '备份通讯录'),
        const PbRowDivider(),
        _PhoneSyncRow(
          icon: Icons.sync_rounded,
          title: '立即同步',
          subtitle: phoneSyncStatusLine(
            calendarOn: calendarOn,
            calendar: _status[PhoneDataKind.calendar]!,
            contactsOn: contactsOn,
            contacts: _status[PhoneDataKind.contacts]!,
            now: DateTime.now(),
          ),
          trailing: running
              ? const Padding(
                  padding: EdgeInsets.only(right: 6),
                  child: SizedBox(
                    width: 20,
                    height: 20,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              : const PbChevron(),
          onTap: (calendarOn || contactsOn) && !running ? _syncNow : null,
        ),
      ],
    );
  }
}

/// Same look as NodesScreen's settings rows, with a two-line subtitle so an
/// error text is not cut off.
class _PhoneSyncRow extends StatelessWidget {
  const _PhoneSyncRow({
    required this.icon,
    required this.title,
    required this.subtitle,
    required this.trailing,
    this.onTap,
  });

  final IconData icon;
  final String title;
  final String subtitle;
  final Widget trailing;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    return PbSettingRow(
      icon: icon,
      title: title,
      subtitle: subtitle,
      subtitleLines: 2,
      trailing: trailing,
      onTap: onTap,
    );
  }
}
