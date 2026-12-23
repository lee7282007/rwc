import 'dart:async';

import 'package:flutter/material.dart';

import '../agents/agent_client.dart';
import '../agents/agent_models.dart';
import '../theme/pb_theme.dart';
import 'node_choice.dart';
import 'project_models.dart';
import 'projects_client.dart';

/// 电脑 on the phone: each host, whether its Claude account works and how
/// much of its quota is left. Opening it checks again the hosts not checked
/// in the last [checkAfter] (a one-word call on the account, or, when the
/// host has no login, only Claude Code's own status).
class PhoneHostsScreen extends StatefulWidget {
  const PhoneHostsScreen({super.key, this.api});

  /// Null: the paired node.
  final ProjectsApi? api;

  static const checkAfter = Duration(minutes: 10);

  @override
  State<PhoneHostsScreen> createState() => _PhoneHostsScreenState();
}

class _HostRow {
  final ProjectHost host;
  AgentHost? info;
  String? error;
  bool checking = false;
  _HostRow(this.host);
}

class _PhoneHostsScreenState extends State<PhoneHostsScreen> {
  ProjectsApi? _api;
  List<_HostRow> _rows = const [];
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    unawaited(_init());
  }

  Future<void> _init() async {
    _api = widget.api ?? await pairedProjectsApi();
    if (!mounted) return;
    if (_api == null) {
      setState(() {
        _loading = false;
        _error = '还没有连上电脑';
      });
      return;
    }
    await _load(checkStale: true);
  }

  Future<void> _load({bool checkStale = false}) async {
    final api = _api;
    if (api == null) return;
    setState(() => _loading = true);
    try {
      final rows = [for (final h in await api.hosts()) _HostRow(h)];
      await Future.wait([for (final r in rows) _read(api, r)]);
      if (!mounted) return;
      setState(() {
        _rows = rows;
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = '读取电脑失败：${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
    if (checkStale) {
      final now = DateTime.now();
      for (final r in _rows) {
        if (needsCheck(r.info, now)) unawaited(_check(r));
      }
    }
  }

  Future<void> _read(ProjectsApi api, _HostRow r) async {
    if (!r.host.online) return;
    try {
      r.info = (await api.agents(r.host).snapshot()).host;
      r.error = null;
    } catch (e) {
      r.error = agentsErrorText(e);
    }
  }

  Future<void> _check(_HostRow r) async {
    final api = _api;
    if (api == null || r.checking || !r.host.online) return;
    setState(() => r.checking = true);
    try {
      r.info = await api.refreshQuota(r.host);
      r.error = null;
    } catch (e) {
      // A failed check still tells: read what the host now says.
      await _read(api, r);
    } finally {
      if (mounted) setState(() => r.checking = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final now = DateTime.now();
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: const Text('电脑'),
        actions: [
          IconButton(
              tooltip: '刷新',
              onPressed: _loading ? null : () => _load(),
              icon: const Icon(Icons.refresh)),
        ],
      ),
      body: _loading && _rows.isEmpty
          ? const Center(child: CircularProgressIndicator(strokeWidth: 3))
          : RefreshIndicator(
              onRefresh: () => _load(),
              child: ListView(
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
                children: [
                  if (_error case final e?)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 24),
                      child: Text(e,
                          textAlign: TextAlign.center,
                          style: const TextStyle(
                              color: PbColors.text2, height: 1.5)),
                    ),
                  for (final r in _rows)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: _HostCard(
                        key: ValueKey('phone-host-${r.host.name}'),
                        row: r,
                        now: now,
                        onCheck: () => _check(r),
                      ),
                    ),
                ],
              ),
            ),
    );
  }
}

/// Whether opening the page should check [info]'s account again.
bool needsCheck(AgentHost? info, DateTime now) {
  if (info == null || !(info.claude?.available ?? false)) return false;
  final at = info.login?.checkedAt;
  return at == null || now.difference(at) > PhoneHostsScreen.checkAfter;
}

/// The login line of a host: what it says and in which colour.
({String text, Color color}) loginLine(AgentHost info, DateTime now) {
  final claude = info.claude;
  if (claude == null || !claude.available) {
    final p = claude?.problem ?? '';
    return (text: p.isEmpty ? '没有找到 Claude Code' : p, color: PbColors.text3);
  }
  final l = info.login;
  if (l == null) {
    return (text: '这台的 rwc 旧了，看不到登录状态', color: PbColors.text3);
  }
  final who = l.via == 'rwc'
      ? (l.label.isEmpty ? 'rwc 登录的账号' : l.label)
      : 'Claude Code 自己的登录';
  final at = l.checkedAt;
  final when = at == null ? '' : ' · ${seenText(at, now)}确认';
  switch (l.state) {
    case 'ok':
      return (text: '已登录 · $who$when', color: PbColors.green);
    case 'expired':
      return (text: '登录失效 · $who', color: PbColors.coral);
    case 'none':
      return (text: '没登录', color: PbColors.coral);
    default:
      return (text: '已登录 · $who · 还没确认能用', color: PbColors.text2);
  }
}

/// 「5 小时内已用 12% · 7 天内已用 78%，11月24日 4:00 重置」.
String quotaDetail(AgentQuota? q, DateTime now) {
  if (q == null) return '额度还不知道';
  if (q.status == 'rejected' && q.left <= 0) return quotaLine(q, now);
  String win(String name, AgentQuotaWindow? w) {
    if (w == null) return '';
    final reset = w.resetsAt;
    final lapsed = reset != null && reset.isBefore(now);
    final used = lapsed ? 0 : (w.utilization * 100).round();
    return '$name已用 $used%${reset == null || lapsed ? '' : '，${resetText(reset, now)}'}';
  }

  final parts = [
    win('5 小时内', q.fiveHour),
    win('7 天内', q.sevenDay),
  ].where((s) => s.isNotEmpty).toList();
  return parts.isEmpty ? quotaLine(q, now) : parts.join(' · ');
}

class _HostCard extends StatelessWidget {
  const _HostCard(
      {super.key, required this.row, required this.now, required this.onCheck});

  final _HostRow row;
  final DateTime now;
  final VoidCallback onCheck;

  @override
  Widget build(BuildContext context) {
    final h = row.host;
    final info = row.info;
    final login = info == null ? null : loginLine(info, now);
    final problem = info?.login?.problem ?? '';
    final canCheck =
        h.online && (info?.claude?.available ?? false) && !row.checking;
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 12, 8, 12),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.row),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '${h.name.replaceAll(RegExp(r'\.pb$'), '')}'
                  '${h.isPrimary ? ' · 主节点' : ''}${h.self ? ' · 手机连着的这台' : ''}',
                  style: const TextStyle(
                      color: PbColors.text,
                      fontSize: 15,
                      fontWeight: FontWeight.w600),
                ),
                const SizedBox(height: 4),
                if (!h.online)
                  const Text('不在线',
                      style: TextStyle(color: PbColors.text3, fontSize: 13))
                else if (info == null)
                  Text(row.error ?? '读不到这台电脑上的 rwc',
                      style:
                          const TextStyle(color: PbColors.text3, fontSize: 13))
                else ...[
                  Text(login!.text,
                      key: ValueKey('phone-host-login-${h.name}'),
                      style: TextStyle(color: login.color, fontSize: 13)),
                  if (problem.isNotEmpty && !(info.login?.ok ?? true))
                    Padding(
                      padding: const EdgeInsets.only(top: 2),
                      child: Text(problem,
                          style: const TextStyle(
                              color: PbColors.text3,
                              fontSize: 12,
                              height: 1.35)),
                    ),
                  if (info.claude?.available ?? false)
                    Padding(
                      padding: const EdgeInsets.only(top: 2),
                      child: Text(quotaDetail(info.quota, now),
                          key: ValueKey('phone-host-quota-${h.name}'),
                          style: const TextStyle(
                              color: PbColors.text2, fontSize: 12.5)),
                    ),
                ],
              ],
            ),
          ),
          if (row.checking)
            const Padding(
              padding: EdgeInsets.all(12),
              child: SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2)),
            )
          else
            TextButton(
              key: ValueKey('phone-host-check-${h.name}'),
              onPressed: canCheck ? onCheck : null,
              style: TextButton.styleFrom(foregroundColor: PbColors.amber),
              child: const Text('检查'),
            ),
        ],
      ),
    );
  }
}
