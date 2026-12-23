import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'mesh_client.dart';
import 'mesh_desktop_open.dart';
import 'mesh_desktop_viewer.dart';
import 'mesh_join_dialog.dart';
import 'mesh_models.dart';

/// The desktop's 「主机互联」 card: switch this computer into the account's
/// private network, choose whether the other hosts may SSH in, set up
/// `ssh xxx.pb` in the terminal, and see the other hosts. 远程桌面 is
/// here too: letting the others reach this computer's screen through
/// RustDesk, which rwc installs and sets up the first time, and
/// opening theirs.
class MeshDesktopCard extends StatefulWidget {
  const MeshDesktopCard(
      {super.key,
      required this.api,
      this.pollEvery = const Duration(seconds: 3),
      this.openViewer = openDesktopViewer,
      this.openSettings = openPrivacySettings});

  final MeshNodeApi api;
  final Duration pollEvery;

  /// Opens the system's viewer on a session; false when there is none.
  final Future<bool> Function(MeshDesktopSession) openViewer;

  /// Opens a Mac's privacy settings at a pane (see [openPrivacySettings]).
  final Future<void> Function(String pane) openSettings;

  @override
  State<MeshDesktopCard> createState() => _MeshDesktopCardState();
}

class _MeshDesktopCardState extends State<MeshDesktopCard> {
  MeshStatus? _status;
  String? _loadError;

  /// The 远程桌面与终端 plugin is switched off on this computer.
  bool _remoteOff = false;
  bool _busy = false;
  bool? _sshConfig;
  MeshDesktopInfo? _desktop;
  MeshRustDesk? _rustDesk;
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    _refresh();
    _timer = Timer.periodic(widget.pollEvery, (_) => _refresh());
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _refresh() async {
    try {
      final st = await widget.api.status();
      bool? cfg = _sshConfig;
      if (st.running && cfg == null) {
        cfg = await widget.api.sshConfigInstalled().catchError((_) => false);
      }
      MeshDesktopInfo? desktop = _desktop;
      var remoteOff = false;
      if (st.running && desktop == null) {
        desktop = await widget.api
            .desktopInfo()
            .then<MeshDesktopInfo?>((d) => d)
            .catchError((Object e) {
          remoteOff = e is MeshException && e.code == 'plugin_off';
          return null;
        });
      }
      MeshRustDesk? rustDesk = _rustDesk;
      if (st.running && rustDesk == null) {
        rustDesk = await widget.api
            .rustDesk()
            .then<MeshRustDesk?>((r) => r)
            .catchError((_) => null);
      }
      if (mounted) {
        setState(() {
          _status = st;
          _sshConfig = cfg;
          _desktop = desktop;
          _rustDesk = rustDesk;
          _remoteOff = remoteOff;
          _loadError = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => _loadError = e.toString());
    }
  }

  Future<bool> _confirm(String title, String body, String yes) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(title),
        content: Text(body),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true), child: Text(yes)),
        ],
      ),
    );
    return ok == true;
  }

  Future<void> _apply(MeshSettings s) async {
    setState(() => _busy = true);
    try {
      final st = await widget.api.update(s);
      if (mounted) setState(() => _status = st);
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('没改成：$e')));
      }
    }
    if (mounted) setState(() => _busy = false);
  }

  Future<void> _setEnabled(bool on) async {
    final cur = _status?.settings ?? const MeshSettings();
    if (on &&
        !await _confirm(
            '打开主机互联？',
            '这台电脑会加入你账号下的内网，分到一个固定地址（10.77.x.x）和名字（xxx.pb）。'
                '你账号下装了 rwc 的其他电脑和服务器可以连到它的 rwc；'
                '别的端口和 SSH 默认不开放，要在下面单独打开。',
            '打开')) {
      return;
    }
    await _apply(cur.copyWith(enabled: on));
  }

  Future<void> _setSSH(bool on) async {
    final cur = _status?.settings ?? const MeshSettings();
    if (on &&
        !await _confirm(
            '允许其他主机 SSH 登录这台电脑？',
            '打开后，你账号下的其他电脑和服务器不用密码就能用 SSH 登录这台电脑，'
                '以你在这台电脑上的身份运行命令（AI 也可以这样到这台电脑上干活）。'
                '只有你账号里的主机能连进来。随时可以在这里关掉。',
            '允许')) {
      return;
    }
    await _apply(cur.copyWith(ssh: on));
  }

  Future<void> _setDesktop(bool on) async {
    final cur = _status?.settings ?? const MeshSettings();
    if (on) {
      final firstTime = !(_rustDesk?.ready ?? false);
      if (!await _confirm(
          '允许其他主机远程桌面到这台电脑？',
          '打开后，你账号下的其他电脑可以看到并操作这台电脑的屏幕，只有你账号里的主机能连。'
              '${firstTime ? '\n\n第一次要安装远程桌面组件 $remoteDeskName，'
                  '系统会弹出一次授权框：Windows 上点「是」，Mac 上输入这台电脑的登录密码。' : ''}',
          firstTime ? '安装并允许' : '允许')) {
        return;
      }
      if (firstTime && !await _setUpRustDesk(serve: true)) return;
    }
    await _apply(cur.copyWith(desktop: on));
    final info = await widget.api
        .desktopInfo()
        .then<MeshDesktopInfo?>((d) => d)
        .catchError((_) => null);
    if (mounted && info != null) setState(() => _desktop = info);
    final rd = _rustDesk;
    if (on && mounted && rd != null && rd.permissions.isNotEmpty) {
      await _showPermissions(rd);
    }
  }

  /// Installs RustDesk, and with [serve] sets it up for the other hosts.
  /// The system asks for administrator rights meanwhile.
  Future<bool> _setUpRustDesk({required bool serve}) async {
    setState(() => _busy = true);
    final rd = await installRustDesk(context, widget.api, serve: serve);
    if (mounted) {
      setState(() {
        if (rd != null) _rustDesk = rd;
        _busy = false;
      });
    }
    return rd != null;
  }

  /// A Mac only lets RustDesk show and drive the screen once the owner
  /// allows it in 系统设置; nothing can do that for them.
  Future<void> _showPermissions(MeshRustDesk rd) {
    return showDialog<void>(
      context: context,
      builder: (ctx) => AlertDialog(
        key: const ValueKey('mesh-rustdesk-permissions'),
        title: Text('还差一步：在系统设置里允许 $remoteDeskShort'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('${rd.permissions}。不打开的话，其他电脑连上来只能看到黑屏，也操作不了。'),
            const SizedBox(height: 12),
            Wrap(spacing: 8, children: [
              OutlinedButton(
                  onPressed: () => widget.openSettings('Privacy_ScreenCapture'),
                  child: const Text('打开「录屏与系统录音」')),
              OutlinedButton(
                  onPressed: () => widget.openSettings('Privacy_Accessibility'),
                  child: const Text('打开「辅助功能」')),
            ]),
          ],
        ),
        actions: [
          FilledButton(
              onPressed: () => Navigator.pop(ctx), child: const Text('已打开')),
        ],
      ),
    );
  }

  Future<void> _openDesktop(MeshPeer p) async {
    setState(() => _busy = true);
    await openHostDesktop(context, widget.api, p.name,
        openViewer: widget.openViewer,
        onInstalled: (rd) => mounted ? setState(() => _rustDesk = rd) : null,
        onBusy: (b) => mounted ? setState(() => _busy = b) : null);
    if (mounted) setState(() => _busy = false);
  }

  String _desktopSubtitle() {
    final d = _desktop;
    final rd = _rustDesk;
    if (d == null || !d.allowed) return '像 ToDesk 一样看到并操作这台电脑，只有你账号里的主机能连';
    if (rd != null && rd.ready) {
      return '远程桌面组件 $remoteDeskShort 在运行，只有你账号里的主机能连';
    }
    return '远程桌面组件没有在运行';
  }

  /// Allowed, but RustDesk is not set up or not running here.
  bool get _rustDeskBroken {
    final d = _desktop;
    final rd = _rustDesk;
    return (_status?.settings.desktop ?? false) &&
        rd != null &&
        !rd.ready &&
        !(d?.listening ?? false);
  }

  Future<void> _addServer() async {
    final approved = await showMeshJoinFlow(context, widget.api);
    if (approved == true && mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('已批准，服务器一会儿就会出现在下面')));
      await _refresh();
    }
  }

  Future<void> _makePrimary(MeshStatus st) async {
    final current = st.peers.where((p) => p.isPrimary).map((p) => p.name);
    if (!await _confirm(
        '把这台电脑设为主节点？',
        '主节点是主要备份：手机的照片和录音备份到这里，数据库和解析也在这里，AI 查资料会先找它。'
            '其他主机是子节点，做二级备份。'
            '${current.isNotEmpty ? '\n\n现在的主节点 ${current.first} 会变成子节点。' : ''}',
        '设为主节点')) {
      return;
    }
    setState(() => _busy = true);
    try {
      await widget.api.setPrimary();
      await _refresh();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('没改成：$e')));
      }
    }
    if (mounted) setState(() => _busy = false);
  }

  Future<void> _setSSHConfig(bool install) async {
    setState(() => _busy = true);
    try {
      final installed = await widget.api.setSSHConfig(install);
      if (mounted) setState(() => _sshConfig = installed);
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('没改成：$e')));
      }
    }
    if (mounted) setState(() => _busy = false);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final st = _status;
    final on = st?.settings.enabled ?? false;
    final muted = theme.textTheme.bodySmall
        ?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(children: [
          Expanded(
            child: Text('账号下装了 rwc 的电脑和服务器组成一个内网，可以互相访问、互相 SSH', style: muted),
          ),
          if (_busy)
            const SizedBox(
                width: 20,
                height: 20,
                child: CircularProgressIndicator(strokeWidth: 2))
          else
            Switch(
              key: const ValueKey('mesh-enabled'),
              value: on,
              onChanged: st == null ? null : _setEnabled,
            ),
        ]),
        if (_loadError != null && st == null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text('读不到状态：$_loadError', style: muted),
          ),
        if (st != null && on) ...[
          const SizedBox(height: 12),
          _selfLine(context, st),
          const Divider(height: 24),
          SwitchListTile(
            key: const ValueKey('mesh-ssh'),
            contentPadding: EdgeInsets.zero,
            title: const Text('允许其他主机 SSH 登录这台电脑'),
            subtitle: const Text('不用密码，只有你账号里的主机能连'),
            value: st.settings.ssh,
            onChanged: _busy ? null : _setSSH,
          ),
          if (_remoteOff)
            const ListTile(
              key: ValueKey('mesh-remote-off'),
              contentPadding: EdgeInsets.zero,
              title: Text('远程桌面'),
              subtitle: Text('「远程桌面与终端」插件已关闭：到下面的「插件」里打开'),
            )
          else
            SwitchListTile(
              key: const ValueKey('mesh-desktop'),
              contentPadding: EdgeInsets.zero,
              title: const Text('允许其他主机远程桌面到这台电脑'),
              subtitle: Text(_desktopSubtitle()),
              value: st.settings.desktop,
              onChanged: _busy ? null : _setDesktop,
            ),
          if (!_remoteOff && _rustDeskBroken)
            Align(
              alignment: Alignment.centerLeft,
              child: TextButton(
                key: const ValueKey('mesh-rustdesk-repair'),
                onPressed: _busy ? null : () => _setUpRustDesk(serve: true),
                child: const Text('重新安装远程桌面组件'),
              ),
            ),
          if (!_remoteOff &&
              st.settings.desktop &&
              (_rustDesk?.permissions.isNotEmpty ?? false))
            Align(
              alignment: Alignment.centerLeft,
              child: TextButton(
                key: const ValueKey('mesh-rustdesk-permissions-button'),
                onPressed: () => _showPermissions(_rustDesk!),
                child: Text('在系统设置里允许 $remoteDeskShort 录屏和操作'),
              ),
            ),
          if (st.running)
            ListTile(
              key: const ValueKey('mesh-ssh-config'),
              contentPadding: EdgeInsets.zero,
              title: const Text('在这台电脑的终端里用 ssh xxx.pb'),
              subtitle: Text(_sshConfig == true
                  ? '已写入 ~/.ssh/config，例如 ssh ${st.peers.isNotEmpty ? st.peers.first.name : 'mac-mini.pb'}'
                  : '在 ~/.ssh/config 最前面加几行，让 ssh 经过 rwc（原文件会备份）'),
              trailing: TextButton(
                onPressed:
                    _busy ? null : () => _setSSHConfig(_sshConfig != true),
                child: Text(_sshConfig == true ? '移除' : '写入'),
              ),
            ),
          const SizedBox(height: 8),
          Row(children: [
            Expanded(child: Text('其他主机', style: theme.textTheme.titleSmall)),
            TextButton.icon(
              key: const ValueKey('mesh-add-server'),
              onPressed: _busy ? null : _addServer,
              icon: const Icon(Icons.add, size: 16),
              label: const Text('添加服务器'),
            ),
          ]),
          const SizedBox(height: 4),
          if (st.peers.isEmpty)
            Text('还没有。在别的电脑上登录同一个账号，或者在服务器上运行 rwc-server mesh up 并登录。',
                style: muted)
          else
            for (final p in st.peers) _peerRow(context, p),
        ],
      ],
    );
  }

  Widget _selfLine(BuildContext context, MeshStatus st) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.bodySmall
        ?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    switch (st.state) {
      case 'running':
        return Row(children: [
          Icon(Icons.circle,
              size: 10, color: st.relay ? Colors.green : Colors.orange),
          const SizedBox(width: 8),
          Expanded(
            child: SelectableText(
                '本机  ${st.name}  ·  ${st.ip4}  ·  ${st.isPrimary ? '主节点' : '子节点'}',
                key: const ValueKey('mesh-self')),
          ),
          IconButton(
            tooltip: '复制名字',
            icon: const Icon(Icons.copy, size: 16),
            onPressed: () => Clipboard.setData(ClipboardData(text: st.name)),
          ),
          if (!st.relay) Text('中转未连接', style: muted),
          if (!st.isPrimary)
            TextButton(
              key: const ValueKey('mesh-make-primary'),
              onPressed: _busy ? null : () => _makePrimary(st),
              child: const Text('设为主节点'),
            ),
        ]);
      case 'error':
        return Text('没连上：${st.error}',
            style: TextStyle(color: theme.colorScheme.error));
      default:
        return Row(children: [
          const SizedBox(
              width: 14,
              height: 14,
              child: CircularProgressIndicator(strokeWidth: 2)),
          const SizedBox(width: 8),
          Expanded(
              child: Text(st.error.isEmpty ? '正在加入…' : '正在加入… ${st.error}',
                  style: muted)),
        ]);
    }
  }

  Widget _peerRow(BuildContext context, MeshPeer p) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.bodySmall
        ?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final color = p.path == 'direct'
        ? Colors.green
        : p.path == 'relay'
            ? Colors.blue
            : (p.online ? Colors.orange : theme.disabledColor);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(children: [
        Icon(Icons.circle, size: 8, color: color),
        const SizedBox(width: 8),
        Expanded(child: SelectableText(p.name)),
        SizedBox(
            width: 56,
            child: Text(p.isPrimary ? '主节点' : '子节点',
                style: p.isPrimary
                    ? muted?.copyWith(
                        color: theme.colorScheme.primary,
                        fontWeight: FontWeight.w600)
                    : muted)),
        SizedBox(width: 110, child: SelectableText(p.ip4, style: muted)),
        SizedBox(width: 90, child: Text(p.routeLabel, style: muted)),
        SizedBox(
          width: 40,
          child: p.ssh ? Text('SSH', style: muted) : const SizedBox.shrink(),
        ),
        SizedBox(
          width: 36,
          child: p.desktop.isNotEmpty && p.online && !_remoteOff
              ? IconButton(
                  key: ValueKey('mesh-desktop-${p.name}'),
                  tooltip: '远程桌面',
                  padding: EdgeInsets.zero,
                  visualDensity: VisualDensity.compact,
                  icon: const Icon(Icons.desktop_windows_outlined, size: 18),
                  onPressed: _busy ? null : () => _openDesktop(p),
                )
              : const SizedBox.shrink(),
        ),
      ]),
    );
  }
}
