import 'dart:async';

import 'package:flutter/material.dart';

import 'mesh_client.dart';
import 'mesh_desktop_open.dart';
import 'mesh_desktop_viewer.dart';
import 'mesh_models.dart';

/// Asks once, as soon as this computer is in the account's network,
/// whether the other hosts may SSH in and whether `ssh xxx.pb` should work
/// here, both ticked, so nobody has to find the switches in settings.
/// Whatever the answer, it is not asked again (the node remembers).
///
/// [api] is called each time, as the node's address and token can change
/// when it restarts (after signing in, say).
Future<void> offerMeshSSH(BuildContext context, MeshNodeApi Function() api,
    {Duration every = const Duration(seconds: 5),
    Duration giveUpAfter = const Duration(minutes: 30)}) async {
  final deadline = DateTime.now().add(giveUpAfter);
  while (DateTime.now().isBefore(deadline)) {
    if (!context.mounted) return;
    MeshStatus? st;
    try {
      st = await api().status();
    } catch (_) {
      st = null; // the node is still starting
    }
    if (st != null && st.running) {
      if (st.settings.ssh || st.settings.sshAsked) return;
      if (!context.mounted) return;
      await _ask(context, api(), st.settings);
      return;
    }
    await Future<void>.delayed(every);
  }
}

Future<void> _ask(
    BuildContext context, MeshNodeApi api, MeshSettings settings) async {
  final answer = await showDialog<(bool, bool)>(
    context: context,
    barrierDismissible: false,
    builder: (ctx) => const _SSHDialog(),
  );
  final (allowLogin, sshHere) = answer ?? (false, false);
  try {
    await api.update(settings.copyWith(ssh: allowLogin, sshAsked: true));
    if (sshHere) await api.setSSHConfig(true);
  } catch (_) {
    // Not fatal: both can still be set in 设置 → 主机互联.
  }
}

class _SSHDialog extends StatefulWidget {
  const _SSHDialog();

  @override
  State<_SSHDialog> createState() => _SSHDialogState();
}

class _SSHDialogState extends State<_SSHDialog> {
  bool _allowLogin = true;
  bool _sshHere = true;

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      key: const ValueKey('mesh-ssh-offer'),
      title: const Text('这台电脑已加入主机互联'),
      content: Column(mainAxisSize: MainAxisSize.min, children: [
        const Text('你账号下的电脑和服务器现在连在一个内网里。要不要顺便打开 SSH？'),
        const SizedBox(height: 8),
        CheckboxListTile(
          key: const ValueKey('mesh-offer-login'),
          contentPadding: EdgeInsets.zero,
          value: _allowLogin,
          onChanged: (v) => setState(() => _allowLogin = v ?? false),
          title: const Text('允许其他主机 SSH 登录这台电脑'),
          subtitle: const Text('不用密码，只有你账号里的主机能连；AI 也能这样到这台电脑上干活'),
        ),
        CheckboxListTile(
          key: const ValueKey('mesh-offer-here'),
          contentPadding: EdgeInsets.zero,
          value: _sshHere,
          onChanged: (v) => setState(() => _sshHere = v ?? false),
          title: const Text('在这台电脑上直接 ssh 其他主机'),
          subtitle:
              const Text('在 ~/.ssh/config 最前面加几行（原文件会备份），之后 ssh 名字.pb 就能用'),
        ),
        const SizedBox(height: 4),
        const Text('以后可以在「设置」→「主机互联」里改。', style: TextStyle(fontSize: 12)),
      ]),
      actions: [
        TextButton(
            key: const ValueKey('mesh-offer-later'),
            onPressed: () => Navigator.pop(context, (false, false)),
            child: const Text('以后再说')),
        FilledButton(
            key: const ValueKey('mesh-offer-ok'),
            onPressed: () => Navigator.pop(context, (_allowLogin, _sshHere)),
            child: const Text('确定')),
      ],
    );
  }
}

/// Asks once whether the account's other computers may reach this one's
/// screen (远程桌面), the way ToDesk asks for it on install. Allowed,
/// RustDesk is installed and set up here, and on a Mac the owner is shown
/// where to let it record and drive the screen. Whatever the answer, it is
/// not asked again (the node remembers). Nothing is asked while the
/// 远程桌面与终端 plugin is off.
Future<void> offerMeshDesktop(BuildContext context, MeshNodeApi Function() api,
    {Duration every = const Duration(seconds: 5),
    Duration giveUpAfter = const Duration(minutes: 30),
    Future<void> Function(String pane) openSettings =
        openPrivacySettings}) async {
  final deadline = DateTime.now().add(giveUpAfter);
  while (DateTime.now().isBefore(deadline)) {
    if (!context.mounted) return;
    MeshStatus? st;
    try {
      st = await api().status();
    } catch (_) {
      st = null; // the node is still starting
    }
    if (st != null && st.running) {
      final s = st.settings;
      if (s.desktop || s.desktopAsked) return;
      try {
        await api().desktopInfo();
      } on MeshException catch (e) {
        if (e.code == 'plugin_off') return;
      } catch (_) {}
      if (!context.mounted) return;
      final yes = await showDialog<bool>(
        context: context,
        barrierDismissible: false,
        builder: (ctx) => const _DesktopDialog(),
      );
      final node = api();
      if (yes != true || !context.mounted) {
        try {
          await node.update(s.copyWith(desktopAsked: true));
        } catch (_) {}
        return;
      }
      final rd = await installRustDesk(context, node, serve: true);
      try {
        await node.update(s.copyWith(desktop: rd != null, desktopAsked: true));
      } catch (_) {
        // Not fatal: it can still be switched on in 设置 → 主机互联.
      }
      if (rd != null && rd.permissions.isNotEmpty && context.mounted) {
        await _showDesktopPermissions(context, rd, openSettings);
      }
      return;
    }
    await Future<void>.delayed(every);
  }
}

class _DesktopDialog extends StatelessWidget {
  const _DesktopDialog();

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      key: const ValueKey('mesh-desktop-offer'),
      title: const Text('允许其他电脑远程桌面到这台电脑？'),
      content: Text('像 ToDesk 一样：你账号里的其他电脑可以看到并操作这台电脑的屏幕，'
          '只有你账号里的主机能连。\n\n'
          '第一次要装远程桌面组件 $remoteDeskName。系统弹出授权框时，'
          'Windows 上点「是」，Mac 上输入这台电脑的登录密码。\n\n'
          '以后可以在「设置」→「主机互联」里关掉。'),
      actions: [
        TextButton(
            key: const ValueKey('mesh-desktop-offer-later'),
            onPressed: () => Navigator.pop(context, false),
            child: const Text('以后再说')),
        FilledButton(
            key: const ValueKey('mesh-desktop-offer-ok'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('允许')),
      ],
    );
  }
}

/// A Mac only lets RustDesk show and drive the screen once the owner
/// allows it in 系统设置; nothing can do that for them.
Future<void> _showDesktopPermissions(BuildContext context, MeshRustDesk rd,
    Future<void> Function(String pane) openSettings) {
  return showDialog<void>(
    context: context,
    builder: (ctx) => AlertDialog(
      key: const ValueKey('mesh-desktop-offer-permissions'),
      title: Text('还差一步：在系统设置里允许 $remoteDeskShort'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text('${rd.permissions}。不打开的话，其他电脑连上来只能看到黑屏，也操作不了。'),
          const SizedBox(height: 12),
          Wrap(spacing: 8, runSpacing: 8, children: [
            OutlinedButton(
                onPressed: () => openSettings('Privacy_ScreenCapture'),
                child: const Text('打开「录屏与系统录音」')),
            OutlinedButton(
                onPressed: () => openSettings('Privacy_Accessibility'),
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
