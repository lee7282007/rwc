import 'dart:io';
import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'mesh_client.dart';
import 'mesh_desktop_viewer.dart';
import 'mesh_models.dart';

// 远程桌面 to another host of the account, ToDesk-style: the 主机互联 card
// and the 设备 page both open a host's screen this way.

Future<bool> _ask(
    BuildContext context, String title, String body, String yes) async {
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

/// Installs RustDesk on this computer, and with [serve] sets it up for the
/// other hosts. The system asks for administrator rights meanwhile. Null
/// when it was not installed (the reason is shown).
Future<MeshRustDesk?> installRustDesk(BuildContext context, MeshNodeApi api,
    {required bool serve}) async {
  final progress = DialogRoute<void>(
    context: context,
    barrierDismissible: false,
    builder: (ctx) => AlertDialog(
      key: ValueKey('mesh-rustdesk-progress'),
      title: const Text('正在安装远程桌面组件'),
      content: Row(children: [
        SizedBox(
            width: 20,
            height: 20,
            child: CircularProgressIndicator(strokeWidth: 2)),
        SizedBox(width: 16),
        Expanded(
            child: Text(Platform.isMacOS
                ? '远程桌面组件随 rwc 带来，不用下载。系统弹出授权框时，'
                    '输入这台电脑的登录密码。'
                : '第一次要下载几十 MB。系统弹出授权框时，'
                    'Windows 上点「是」，Mac 上输入这台电脑的登录密码。')),
      ]),
    ),
  );
  final navigator = Navigator.of(context);
  final messenger = ScaffoldMessenger.maybeOf(context);
  unawaited(navigator.push(progress));
  MeshRustDesk? rd;
  try {
    rd = await api.setupRustDesk(serve: serve);
  } on MeshException catch (e) {
    messenger?.showSnackBar(SnackBar(
        content: Text(e.code == 'declined'
            ? '没有装：系统的授权框点了取消'
            : '远程桌面组件没装好：${e.message}')));
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text('远程桌面组件没装好：$e')));
  }
  if (progress.isActive) navigator.removeRoute(progress);
  return rd;
}

/// Opens [host]'s screen here through RustDesk, installing RustDesk on this
/// computer first when it is not here yet (the owner agrees to that).
/// [onInstalled] hears of an install. When RustDesk does not open by
/// itself, the address to connect to is shown instead. [onBusy] hears when
/// the caller's own progress should show: not while a dialog waits.
Future<void> openHostDesktop(
  BuildContext context,
  MeshNodeApi api,
  String host, {
  Future<bool> Function(MeshDesktopSession) openViewer = openDesktopViewer,
  void Function(MeshRustDesk)? onInstalled,
  void Function(bool busy)? onBusy,
}) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  MeshDesktopSession? unopened;
  try {
    var s = await api.openDesktop(host);
    if (s.kind == 'rustdesk' && s.viewer.isEmpty) {
      // RustDesk opens it, and is not on this computer yet.
      onBusy?.call(false);
      if (!context.mounted ||
          !await _ask(
              context,
              '这台电脑上还没有远程桌面组件',
              '要看 $host 的屏幕，这台电脑也要装 $remoteDeskName。'
                  '系统会弹出一次授权框：Windows 上点「是」，Mac 上输入这台电脑的登录密码。',
              '安装') ||
          !context.mounted) {
        return;
      }
      onBusy?.call(true);
      final rd = await installRustDesk(context, api, serve: false);
      if (rd == null) return;
      onInstalled?.call(rd);
      s = await api.openDesktop(host);
    }
    if (await openViewer(s)) {
      messenger?.showSnackBar(SnackBar(content: Text('正在打开 $host 的屏幕')));
    } else {
      unopened = s;
    }
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text('没打开：$e')));
  }
  onBusy?.call(false);
  if (unopened != null && context.mounted) {
    await showDesktopAddress(context, unopened);
  }
}

/// RustDesk did not open it by itself: show where it is instead.
Future<void> showDesktopAddress(BuildContext context, MeshDesktopSession s) {
  return showDialog<void>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text('$remoteDeskShort 没有自己打开'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text('${s.host} 的屏幕已经接到这台电脑的这个地址，在 $remoteDeskShort 里连它：'),
          const SizedBox(height: 8),
          SelectableText(s.address, key: const ValueKey('mesh-desktop-addr')),
          if (s.password.isNotEmpty) ...[
            const SizedBox(height: 8),
            SelectableText('密码：${s.password}'),
          ],
        ],
      ),
      actions: [
        TextButton(
            onPressed: () => Clipboard.setData(ClipboardData(text: s.address)),
            child: const Text('复制地址')),
        FilledButton(
            onPressed: () => Navigator.pop(ctx), child: const Text('好')),
      ],
    ),
  );
}
