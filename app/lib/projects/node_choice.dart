import '../agents/agent_models.dart';
import 'project_models.dart';

/// One host as the 项目 page sees it when choosing where a conversation runs.
class HostCandidate {
  final ProjectHost host;

  /// What the host's node says about itself; null when it could not be read.
  final AgentHost? info;

  /// The project's folder there, if it has one.
  final String? folder;

  const HostCandidate({required this.host, this.info, this.folder});
}

/// Whether the 主节点 lends [p] to the other hosts: its folder is in the
/// 主节点's project root, and rwc pulls it before each turn elsewhere
/// and pushes the turn's changes back. [primary] is the 主节点's folders.
bool primaryLends(RegistryProject p, HostFolders? primary) {
  final root = primary?.root ?? '';
  final folder = primary?.folders[p.name];
  if (root.isEmpty || folder == null) return false;
  String norm(String s) =>
      s.replaceAll('\\', '/').replaceAll(RegExp(r'/+$'), '');
  return norm(folder).startsWith('${norm(root)}/');
}

/// A code location's host without its login: the 项目名册 writes
/// `alice@xxx.pb` where ssh needs the account.
String codeHost(String host) {
  final at = host.lastIndexOf('@');
  return at < 0 ? host : host.substring(at + 1);
}

/// Why [c] cannot take a conversation on [p] now; null when it can. [lent]
/// is whether the 主节点 lends [p] (see [primaryLends]).
String? whyNotHere(RegistryProject p, HostCandidate c, {bool lent = false}) {
  if (!c.host.online) return '不在线';
  final info = c.info;
  if (info == null) return '读不到这台电脑上的 rwc';
  final claude = info.claude;
  if (claude == null || !claude.available) {
    final problem = claude?.problem ?? '';
    return problem.isNotEmpty ? problem : '没有 Claude Code';
  }
  if (!info.operateEnabled) return '没打开「允许手机控制 AI」';
  if (c.folder == null) return '还没有这个项目的文件夹';
  final name = c.host.name.toLowerCase();
  if (p.code.any((l) => codeHost(l.host).toLowerCase() == name)) return null;
  if (lent) {
    // Synced from the 主节点 before each turn.
    return c.host.isPrimary || info.projectSync ? null : '这台的 rwc 还不会同步项目，要更新';
  }
  return '这台上没有项目代码';
}

/// Whether a conversation on [c] needs [p] pulled from the 主节点 first.
bool needsPull(RegistryProject p, HostCandidate c, {bool lent = false}) =>
    lent && !c.host.isPrimary && (c.info?.projectSync ?? false);

/// The host rwc starts a conversation on [p] on: of the hosts that can
/// take it, the one with the most Claude quota left. A host whose quota is
/// not known yet comes after those known; this computer wins a tie.
HostCandidate? pickHost(
  RegistryProject p,
  List<HostCandidate> hosts, {
  bool lent = false,
}) {
  final ok = [
    for (final c in hosts)
      if (whyNotHere(p, c, lent: lent) == null) c,
  ];
  double left(HostCandidate c) => c.info?.quota?.left ?? -1;
  ok.sort((a, b) {
    final byLeft = left(b).compareTo(left(a));
    if (byLeft != 0) return byLeft;
    if (a.host.self != b.host.self) return a.host.self ? -1 : 1;
    return 0;
  });
  return ok.isEmpty ? null : ok.first;
}

/// 「3 小时后重置」, or the day and time when it is further off.
String resetText(DateTime at, DateTime now) {
  final d = at.difference(now);
  if (d.isNegative) return '已重置';
  if (d.inMinutes < 60) return '${d.inMinutes + 1} 分钟后重置';
  if (d.inHours < 24) return '${d.inHours} 小时后重置';
  final m = at.minute.toString().padLeft(2, '0');
  return '${at.month}月${at.day}日 ${at.hour}:$m 重置';
}

/// How long ago the quota was read: 「刚刚」「12 分钟前」.
String seenText(DateTime at, DateTime now) {
  final d = now.difference(at);
  if (d.inMinutes < 1) return '刚刚';
  if (d.inMinutes < 60) return '${d.inMinutes} 分钟前';
  if (d.inHours < 24) return '${d.inHours} 小时前';
  return '${d.inDays} 天前';
}

/// Whether [q] says the host can take no more Claude work until a reset:
/// the plan refused it, or its 5-hour or week window is used up and has not
/// reset since.
bool quotaSpent(AgentQuota? q, DateTime now) => _spentUntil(q, now) != null;

/// When a spent quota comes back; DateTime(0) when that is not known, null
/// when it is not spent.
DateTime? _spentUntil(AgentQuota? q, DateTime now) {
  if (q == null) return null;
  if (q.status == 'rejected' && q.left <= 0) return q.resetsAt ?? DateTime(0);
  for (final w in [q.fiveHour, q.sevenDay]) {
    final at = w?.resetsAt;
    if (w == null || (at != null && at.isBefore(now))) continue;
    if (w.utilization >= 0.99) return at ?? DateTime(0);
  }
  return null;
}

/// One line on a host's quota, beside the host rwc picked.
String quotaLine(AgentQuota? q, DateTime now) {
  if (q == null) return '限额还不知道';
  if (_spentUntil(q, now) case final at?) {
    return at.year == 0 ? '限额已用完' : '限额已用完，${resetText(at, now)}';
  }
  String left(AgentQuotaWindow w) {
    final reset = w.resetsAt;
    final lapsed = reset != null && reset.isBefore(now);
    return '${lapsed ? 100 : ((1 - w.utilization) * 100).round().clamp(0, 100)}%';
  }

  // Both windows, as Claude shows them: the 5-hour one and the week's.
  final parts = [
    if (q.fiveHour case final w?) '5 小时剩 ${left(w)}',
    if (q.sevenDay case final w?) '本周剩 ${left(w)}',
  ];
  return parts.isEmpty ? '限额剩 ${(q.left * 100).round()}%' : parts.join(' · ');
}
