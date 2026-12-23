import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../agents/agent_client.dart';
import '../../agents/agent_models.dart';
import '../../mesh/mesh_client.dart';
import '../../mesh/mesh_desktop_open.dart';
import '../../mesh/mesh_desktop_viewer.dart';
import '../../mesh/mesh_models.dart';
import '../../projects/node_choice.dart';
import '../../projects/project_models.dart';
import '../../projects/projects_client.dart';
import '../../screens/terminal_screen.dart';
import '../../theme/pb_theme.dart';
import 'claude_accounts_dialog.dart';

/// The sidebar's 设备 page, laid out like ToDesk's and 向日葵's: every
/// computer and server of the account in a list on the left, and what can
/// be done with the one picked on the right — its screen (远程桌面), a
/// terminal on it, making it the 主节点, and its Claude Code with the
/// account it runs on and how much quota is left. rwc starts each
/// conversation on the host with the most left. Claude Code is logged in
/// only on the host itself: only this computer's panel has the buttons.
class HostsPage extends StatefulWidget {
  final ProjectsApi projects;

  /// This computer's 主机互联: how each host is reached, its screen and
  /// terminal; null leaves those out.
  final MeshNodeApi? mesh;

  /// This computer's node, for the terminal.
  final String baseUrl;
  final String? localToken;

  /// Opens the system's viewer on a session (see [openDesktopViewer]).
  final Future<bool> Function(MeshDesktopSession) openViewer;

  /// Opens a terminal on a host; a page with [TerminalScreen] when null.
  final void Function(BuildContext context, ProjectHost host)? openTerminal;

  const HostsPage({
    super.key,
    required this.projects,
    this.mesh,
    this.baseUrl = '',
    this.localToken,
    this.openViewer = openDesktopViewer,
    this.openTerminal,
  });

  @override
  State<HostsPage> createState() => _HostsPageState();
}

/// A host's name as the owner reads it: mac-mini, not mac-mini.pb.
String deviceLabel(String name) =>
    name.endsWith('.pb') ? name.substring(0, name.length - 3) : name;

class _Node {
  final ProjectHost host;
  MeshPeer? peer;
  AgentHost? info;
  ClaudeLogin? login;
  String? error;
  String? quotaError;
  bool busy = false;
  bool probing = false;
  _Node(this.host);

  String get name => host.name;
  String get label => deviceLabel(host.name);
  bool get online => host.self || host.online;
  String get os => peer?.os ?? info?.platform ?? '';

  /// Its screen can be opened from here.
  bool get desktop =>
      !host.self && host.online && (peer?.desktop.isNotEmpty ?? false);

  /// A terminal on it can be opened from here (it lets the account's hosts
  /// SSH in).
  bool get terminal => !host.self && host.online && (peer?.ssh ?? false);
}

class _HostsPageState extends State<HostsPage> {
  List<_Node> _nodes = const [];
  MeshStatus? _mesh;
  String? _selected;
  String? _error;
  bool _loading = true;
  bool _opening = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  _Node? get _current {
    for (final n in _nodes) {
      if (n.name == _selected) return n;
    }
    return _nodes.isEmpty ? null : _nodes.first;
  }

  Future<void> _load() async {
    setState(() => _loading = true);
    try {
      final hosts = await widget.projects.hosts();
      MeshStatus? st;
      if (widget.mesh case final mesh?) {
        try {
          st = await mesh.status();
        } catch (_) {
          // 主机互联 off or not up: the hosts show without their route.
        }
      }
      final peers = {
        for (final p in st?.peers ?? const <MeshPeer>[]) p.name: p
      };
      final nodes = [for (final h in hosts) _Node(h)..peer = peers[h.name]];
      if (!mounted) return;
      setState(() {
        _nodes = nodes;
        _mesh = st;
        _error = null;
        if (!nodes.any((n) => n.name == _selected)) {
          _selected = nodes.isEmpty ? null : nodes.first.name;
        }
      });
      await Future.wait([for (final n in nodes) _read(n)]);
    } catch (e) {
      if (mounted) setState(() => _error = '读不到设备：$e');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _read(_Node n) async {
    if (!n.host.online) {
      setState(() => n.error = '不在线');
      return;
    }
    try {
      final snap = await widget.projects.agents(n.host).snapshot();
      final login = await widget.projects.claudeLogin(n.host);
      if (!mounted) return;
      setState(() {
        n.info = snap.host;
        n.login = login;
        n.error = null;
      });
    } on AgentsException catch (e) {
      if (mounted) setState(() => n.error = e.message);
    } catch (e) {
      if (mounted) setState(() => n.error = '$e');
    }
  }

  Future<void> _probe(_Node n) async {
    setState(() {
      n.probing = true;
      n.quotaError = null;
    });
    try {
      final info = await widget.projects.refreshQuota(n.host);
      if (mounted) setState(() => n.info = info);
    } on AgentsException catch (e) {
      if (mounted) setState(() => n.quotaError = e.message);
    } finally {
      if (mounted) setState(() => n.probing = false);
    }
  }

  Future<void> _login(_Node n) async {
    final l = await showDialog<ClaudeLogin>(
      context: context,
      barrierDismissible: false,
      builder: (_) => ClaudeLoginDialog(api: widget.projects, host: n.host),
    );
    if (l == null || !mounted) return;
    setState(() => n.login = l);
    // A new account has its own quota.
    await _probe(n);
  }

  Future<void> _logout(_Node n) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('这台电脑退出 rwc 登录的账号？'),
        content: const Text('之后这台电脑上的对话改用它自己 Claude Code 的登录。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('退出')),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => n.busy = true);
    try {
      final l = await widget.projects.logoutClaude(n.host);
      if (mounted) setState(() => n.login = l);
    } on AgentsException catch (e) {
      if (mounted) setState(() => n.error = e.message);
    } finally {
      if (mounted) setState(() => n.busy = false);
    }
  }

  Future<void> _openDesktop(_Node n) async {
    final mesh = widget.mesh;
    if (mesh == null || _opening || !n.desktop) return;
    setState(() => _opening = true);
    await openHostDesktop(context, mesh, n.name,
        openViewer: widget.openViewer,
        onBusy: (b) => mounted ? setState(() => _opening = b) : null);
    if (mounted) setState(() => _opening = false);
  }

  void _openTerminal(_Node n) {
    if (!n.terminal) return;
    if (widget.openTerminal case final open?) {
      open(context, n.host);
      return;
    }
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => TerminalScreen(
        host: n.name,
        nodeId: n.host.nodeId,
        baseUrl: widget.baseUrl,
        localToken: widget.localToken,
      ),
    ));
  }

  Future<void> _copySSH(_Node n) async {
    await Clipboard.setData(ClipboardData(text: 'ssh ${n.name}'));
    if (mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('已复制：ssh ${n.name}')));
    }
  }

  Future<void> _makePrimary(_Node n) async {
    final mesh = widget.mesh;
    if (mesh == null) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('把 ${n.label} 设为主节点？'),
        content: const Text('主节点是主要备份：手机的照片和录音备份到这里，数据库和解析也在这里，AI 查资料会先找它。'
            '其他主机是子节点，做二级备份。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('设为主节点')),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await mesh.setPrimary(nodeId: n.host.self ? '' : n.host.nodeId);
      await _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('没改成：$e')));
      }
    }
  }

  // ── layout ──────────────────────────────────────────────────────────

  @override
  Widget build(BuildContext context) {
    final current = _current;
    return Container(
      color: PbColors.bg,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Expanded(child: _list()),
          Container(width: 1, color: PbColors.hairline),
          SizedBox(
            width: 340,
            child: current == null ? const SizedBox.shrink() : _panel(current),
          ),
        ],
      ),
    );
  }

  Widget _list() {
    const head = TextStyle(color: PbColors.text3, fontSize: 12);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(24, 22, 16, 8),
          child: Row(children: [
            const Expanded(
              child: Text('全部设备',
                  style: TextStyle(
                      color: PbColors.text,
                      fontSize: 16,
                      fontWeight: FontWeight.w600)),
            ),
            if (_opening || _loading)
              const Padding(
                padding: EdgeInsets.all(12),
                child: SizedBox(
                    width: 14,
                    height: 14,
                    child: CircularProgressIndicator(strokeWidth: 2)),
              ),
            IconButton(
              key: const ValueKey('devices-reload'),
              tooltip: '刷新',
              onPressed: _loading ? null : _load,
              icon: const Icon(Icons.refresh, size: 18, color: PbColors.text2),
            ),
          ]),
        ),
        const Padding(
          padding: EdgeInsets.fromLTRB(24, 4, 24, 8),
          child: Row(children: [
            Expanded(flex: 5, child: Text('设备名', style: head)),
            Expanded(flex: 3, child: Text('状态', style: head)),
            SizedBox(
                width: 84,
                child: Text('操作', style: head, textAlign: TextAlign.right)),
          ]),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 8),
            child: Text(_error!,
                style: const TextStyle(color: PbColors.coral, fontSize: 13)),
          ),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.symmetric(horizontal: 12),
            children: [for (final n in _nodes) _row(n)],
          ),
        ),
      ],
    );
  }

  Widget _row(_Node n) {
    final picked = n.name == _current?.name;
    return Padding(
      padding: const EdgeInsets.only(bottom: 2),
      child: Material(
        color: picked ? PbColors.surface2 : Colors.transparent,
        borderRadius: BorderRadius.circular(8),
        child: InkWell(
          key: ValueKey('device-${n.name}'),
          borderRadius: BorderRadius.circular(8),
          onTap: () => setState(() => _selected = n.name),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
            child: Row(children: [
              Expanded(
                flex: 5,
                child: Row(children: [
                  _OsIcon(os: n.os, online: n.online, size: 16),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text(n.label,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                            color: n.online ? PbColors.text : PbColors.text3,
                            fontSize: 14)),
                  ),
                  const SizedBox(width: 6),
                  if (n.host.self) const _Tag('本机'),
                  if (n.host.isPrimary) const _Tag('主节点'),
                ]),
              ),
              Expanded(
                flex: 3,
                child: Text(_reach(n),
                    style: TextStyle(
                        color: n.online ? PbColors.text2 : PbColors.text3,
                        fontSize: 13)),
              ),
              SizedBox(
                width: 84,
                height: 36,
                child: Row(mainAxisAlignment: MainAxisAlignment.end, children: [
                  if (n.desktop)
                    IconButton(
                      key: ValueKey('device-desktop-${n.name}'),
                      tooltip: '远程桌面',
                      visualDensity: VisualDensity.compact,
                      onPressed: _opening ? null : () => _openDesktop(n),
                      icon: const Icon(Icons.screen_share_outlined,
                          size: 18, color: PbColors.text2),
                    ),
                  if (n.terminal)
                    IconButton(
                      key: ValueKey('device-terminal-${n.name}'),
                      tooltip: '终端',
                      visualDensity: VisualDensity.compact,
                      onPressed: () => _openTerminal(n),
                      icon: const Icon(Icons.terminal_rounded,
                          size: 18, color: PbColors.text2),
                    ),
                ]),
              ),
            ]),
          ),
        ),
      ),
    );
  }

  String _reach(_Node n) {
    if (n.host.self) return '本机';
    if (n.peer case final p?) return p.routeLabel;
    return n.host.online ? '在线' : '离线';
  }

  String _address(_Node n) {
    if (n.host.self) return _mesh?.ip4 ?? '';
    return n.peer?.ip4 ?? '';
  }

  /// Why the screen cannot be opened, '' when it can.
  String _whyNoDesktop(_Node n) {
    if (n.host.self) return '这就是这台电脑';
    if (!n.host.online) return '不在线';
    if (widget.mesh == null || n.peer == null) return '主机互联没有连上它';
    if (!n.desktop) {
      return '那台电脑还没打开远程桌面：在它的 rwc 里打开'
          '「设置 › 主机互联 › 允许其他主机远程桌面到这台电脑」';
    }
    return '';
  }

  Widget _panel(_Node n) {
    final why = _whyNoDesktop(n);
    final addr = _address(n);
    return ListView(
      key: const ValueKey('device-panel'),
      padding: const EdgeInsets.fromLTRB(20, 22, 20, 24),
      children: [
        Row(children: [
          Expanded(
            child: Text(n.label,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 20,
                    fontWeight: FontWeight.w600)),
          ),
        ]),
        const SizedBox(height: 6),
        Wrap(
          spacing: 8,
          runSpacing: 4,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            _OsIcon(os: n.os, online: n.online, size: 16),
            if (n.host.self) const _Tag('本机'),
            if (n.host.isPrimary) const _Tag('主节点') else const _Tag('子节点'),
            Text(_reach(n),
                style: const TextStyle(color: PbColors.text2, fontSize: 12)),
            if (addr.isNotEmpty)
              Text(addr,
                  style: const TextStyle(color: PbColors.text3, fontSize: 12)),
          ],
        ),
        const SizedBox(height: 18),
        _ControlCard(
          key: const ValueKey('device-control'),
          why: why,
          busy: _opening,
          onTap: why.isEmpty ? () => _openDesktop(n) : null,
        ),
        const SizedBox(height: 10),
        Row(children: [
          Expanded(
            child: _Tile(
              key: const ValueKey('device-tile-terminal'),
              icon: Icons.terminal_rounded,
              label: '终端',
              hint: n.host.self
                  ? '这台电脑'
                  : n.terminal
                      ? null
                      : '那台电脑没打开 SSH',
              onTap: n.terminal ? () => _openTerminal(n) : null,
            ),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: _Tile(
              key: const ValueKey('device-tile-ssh'),
              icon: Icons.content_copy_rounded,
              label: '复制 SSH 命令',
              hint: n.terminal ? null : (n.host.self ? '这台电脑' : '那台电脑没打开 SSH'),
              onTap: n.terminal ? () => _copySSH(n) : null,
            ),
          ),
        ]),
        const SizedBox(height: 10),
        Row(children: [
          Expanded(
            child: _Tile(
              key: const ValueKey('device-tile-primary'),
              icon: Icons.star_outline_rounded,
              label: n.host.isPrimary ? '已是主节点' : '设为主节点',
              hint: n.host.isPrimary
                  ? null
                  : widget.mesh == null
                      ? '主机互联没打开'
                      : !n.online
                          ? '不在线'
                          : null,
              onTap: !n.host.isPrimary && widget.mesh != null && n.online
                  ? () => _makePrimary(n)
                  : null,
            ),
          ),
          const SizedBox(width: 10),
          const Expanded(child: SizedBox.shrink()),
        ]),
        const SizedBox(height: 22),
        const Text('Claude Code',
            style: TextStyle(
                color: PbColors.text2,
                fontSize: 13,
                fontWeight: FontWeight.w600)),
        const SizedBox(height: 10),
        _claude(n),
      ],
    );
  }

  Widget _claude(_Node n) {
    final info = n.info;
    final l = n.login;
    final claude = info?.claude;
    final now = DateTime.now();
    final lines = <String>[
      if (claude != null)
        claude.available
            ? 'Claude Code ${claude.version.split(' ').first}'
            : (claude.problem.isEmpty ? '没有 Claude Code' : claude.problem),
      if (l != null) describeLogin(l),
      if (l != null && !l.hasToken && !n.host.self)
        '要用 rwc 登录 Claude Code，在那台电脑上的 rwc 里点「登录」',
      if (info != null && !info.operateEnabled && !n.host.self)
        '没打开「允许手机控制 AI」：在那台电脑的设置里打开',
    ];
    final q = info?.quota;
    final quotaProblem = n.quotaError ?? info?.quotaProblem ?? '';
    return Container(
      key: ValueKey('ai-node-${n.name}'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (n.error != null)
            Text(n.error!,
                style: const TextStyle(color: PbColors.coral, fontSize: 13))
          else if (info == null)
            const Text('读取中…',
                style: TextStyle(color: PbColors.text3, fontSize: 13))
          else ...[
            for (final s in lines)
              Padding(
                padding: const EdgeInsets.only(bottom: 2),
                child: Text(s,
                    style:
                        const TextStyle(color: PbColors.text2, fontSize: 13)),
              ),
            const SizedBox(height: 10),
            if (q?.fiveHour case final w?) _QuotaBar('5 小时', w, q!, now),
            if (q?.sevenDay case final w?) _QuotaBar('7 天', w, q!, now),
            Text(
              quotaProblem.isNotEmpty
                  ? '刷新限额失败：$quotaProblem'
                  : q?.seenAt == null
                      ? '还没有限额记录：这台跑过一次 Claude Code 或点刷新后就有'
                      : '限额 ${seenText(q!.seenAt!, now)}更新',
              style: TextStyle(
                  color:
                      quotaProblem.isNotEmpty ? PbColors.coral : PbColors.text3,
                  fontSize: 12),
            ),
          ],
          const SizedBox(height: 10),
          Wrap(spacing: 8, runSpacing: 6, children: [
            if (claude?.available == true)
              n.probing
                  ? const Padding(
                      padding: EdgeInsets.all(8),
                      child: SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(strokeWidth: 2)))
                  : TextButton(
                      key: ValueKey('quota-refresh-${n.name}'),
                      onPressed: () => _probe(n),
                      child: const Text('刷新限额'),
                    ),
            if (n.busy)
              const Padding(
                  padding: EdgeInsets.all(8),
                  child: SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2)))
            else if (n.host.self && l != null) ...[
              if (l.hasToken)
                TextButton(
                    onPressed: () => _logout(n), child: const Text('退出')),
              FilledButton.tonal(
                key: ValueKey('claude-login-${n.name}'),
                onPressed: () => _login(n),
                child: Text(l.hasToken ? '换账号' : '登录 Claude Code'),
              ),
            ],
          ]),
        ],
      ),
    );
  }
}

/// The big 远程桌面 button at the top of a device's panel.
class _ControlCard extends StatelessWidget {
  final String why;
  final bool busy;
  final VoidCallback? onTap;
  const _ControlCard(
      {super.key, required this.why, required this.busy, this.onTap});

  @override
  Widget build(BuildContext context) {
    final on = onTap != null;
    return Material(
      borderRadius: BorderRadius.circular(PbRadii.card),
      clipBehavior: Clip.antiAlias,
      color: on ? null : PbColors.surface,
      child: Ink(
        decoration: on
            ? const BoxDecoration(
                gradient: LinearGradient(
                  begin: Alignment.topLeft,
                  end: Alignment.bottomRight,
                  colors: [Color(0xFF5B7CFA), Color(0xFF6A43D9)],
                ),
              )
            : null,
        child: InkWell(
          onTap: busy ? null : onTap,
          child: SizedBox(
            height: 116,
            child: Center(
              child: Column(mainAxisSize: MainAxisSize.min, children: [
                busy
                    ? const SizedBox(
                        width: 26,
                        height: 26,
                        child: CircularProgressIndicator(
                            strokeWidth: 2, color: Colors.white))
                    : Icon(Icons.screen_share_outlined,
                        size: 30, color: on ? Colors.white : PbColors.text3),
                const SizedBox(height: 10),
                Text('远程桌面',
                    style: TextStyle(
                        color: on ? Colors.white : PbColors.text3,
                        fontSize: 15,
                        fontWeight: FontWeight.w600)),
                if (why.isNotEmpty) ...[
                  const SizedBox(height: 4),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 16),
                    child: Text(why,
                        textAlign: TextAlign.center,
                        style: const TextStyle(
                            color: PbColors.text3, fontSize: 12)),
                  ),
                ],
              ]),
            ),
          ),
        ),
      ),
    );
  }
}

/// One of the smaller actions under it.
class _Tile extends StatelessWidget {
  final IconData icon;
  final String label;
  final String? hint;
  final VoidCallback? onTap;
  const _Tile(
      {super.key,
      required this.icon,
      required this.label,
      this.hint,
      this.onTap});

  @override
  Widget build(BuildContext context) {
    final on = onTap != null;
    final tile = Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.card),
        side: const BorderSide(color: PbColors.hairline),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: SizedBox(
          height: 72,
          child: Column(mainAxisAlignment: MainAxisAlignment.center, children: [
            Icon(icon, size: 20, color: on ? PbColors.text : PbColors.text3),
            const SizedBox(height: 6),
            Text(label,
                style: TextStyle(
                    color: on ? PbColors.text : PbColors.text3, fontSize: 13)),
          ]),
        ),
      ),
    );
    final h = hint;
    return h == null ? tile : Tooltip(message: h, child: tile);
  }
}

class _OsIcon extends StatelessWidget {
  final String os;
  final bool online;
  final double size;
  const _OsIcon({required this.os, required this.online, this.size = 16});

  @override
  Widget build(BuildContext context) {
    final icon = switch (os) {
      'linux' => Icons.dns_outlined,
      'darwin' || 'macos' => Icons.laptop_mac_outlined,
      _ => Icons.desktop_windows_outlined,
    };
    return Icon(icon,
        size: size, color: online ? const Color(0xFF3DBE6C) : PbColors.text3);
  }
}

class _QuotaBar extends StatelessWidget {
  final String label;
  final AgentQuotaWindow w;
  final AgentQuota q;
  final DateTime now;
  const _QuotaBar(this.label, this.w, this.q, this.now);

  @override
  Widget build(BuildContext context) {
    final reset = w.resetsAt;
    final lapsed = reset != null && reset.isBefore(now);
    final used = lapsed ? 0.0 : w.utilization.clamp(0.0, 1.0);
    final color = q.status == 'rejected' || used >= 0.95
        ? PbColors.coral
        : used >= 0.8
            ? PbColors.amber
            : PbColors.text2;
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Text(label,
              style: const TextStyle(color: PbColors.text2, fontSize: 12)),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              '已用 ${(used * 100).round()}%'
              '${reset == null || lapsed ? '' : ' · ${resetText(reset, now)}'}',
              textAlign: TextAlign.right,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(color: PbColors.text2, fontSize: 12),
            ),
          ),
        ]),
        const SizedBox(height: 4),
        ClipRRect(
          borderRadius: BorderRadius.circular(3),
          child: LinearProgressIndicator(
            value: used,
            minHeight: 6,
            color: color,
            backgroundColor: PbColors.surface2,
          ),
        ),
      ]),
    );
  }
}

class _Tag extends StatelessWidget {
  final String text;
  const _Tag(this.text);
  @override
  Widget build(BuildContext context) => Container(
        margin: const EdgeInsets.only(right: 4),
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
        decoration: BoxDecoration(
          color: PbColors.amberTint,
          borderRadius: BorderRadius.circular(PbRadii.thumb),
        ),
        child: Text(text,
            style: const TextStyle(color: PbColors.amber, fontSize: 11)),
      );
}
