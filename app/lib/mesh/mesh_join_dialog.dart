import 'package:flutter/material.dart';

import 'mesh_client.dart';
import 'mesh_models.dart';

/// 「添加服务器」 on the desktop. A server normally joins by signing in to the
/// account itself (`rwc-server mesh up`); one that cannot shows a code
/// instead, and the owner approves it here with this computer's account.
/// True when approved.
Future<bool?> showMeshJoinFlow(BuildContext context, MeshNodeApi api) async {
  final code = await showDialog<String>(
    context: context,
    builder: (ctx) => const _CodeDialog(),
  );
  if (code == null || code.trim().isEmpty || !context.mounted) return null;
  MeshJoinRequest req;
  try {
    req = await api.lookupJoin(code.trim());
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.toString())));
    }
    return null;
  }
  if (!context.mounted) return null;
  final approve = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text('让「${req.hostname}」加入主机互联？'),
      content: Text([
        if (req.os.isNotEmpty) '系统：${meshOsLabel(req.os)}',
        if (req.ip.isNotEmpty) '来自：${req.ip}',
        '',
        '批准后，这台服务器会用你的账号登录 rwc，加入你的内网。'
            '如果你没有在这台服务器上运行过 rwc-server mesh up --code，请拒绝。',
      ].join('\n')),
      actions: [
        TextButton(
            key: const ValueKey('mesh-join-decline'),
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('拒绝')),
        FilledButton(
            key: const ValueKey('mesh-join-approve'),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('批准')),
      ],
    ),
  );
  if (approve == null || !context.mounted) return null;
  try {
    await api.answerJoin(req.code, approve: approve);
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('没成功：$e')));
    }
    return null;
  }
  return approve;
}

class _CodeDialog extends StatefulWidget {
  const _CodeDialog();

  @override
  State<_CodeDialog> createState() => _CodeDialogState();
}

class _CodeDialogState extends State<_CodeDialog> {
  final _ctrl = TextEditingController();

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('添加服务器'),
      content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const SelectableText(
                '在服务器上运行 rwc-server mesh up，登录你的账号，它就会自己出现在这里。\n\n'
                '不方便在服务器上登录时，运行 rwc-server mesh up --code，把它显示的代码填在这里：'),
            const SizedBox(height: 12),
            TextField(
              key: const ValueKey('mesh-join-code'),
              controller: _ctrl,
              autofocus: true,
              textCapitalization: TextCapitalization.characters,
              decoration: const InputDecoration(
                  hintText: 'ABCD-EFGH', border: OutlineInputBorder()),
              onSubmitted: (v) => Navigator.pop(context, v),
            ),
          ]),
      actions: [
        TextButton(
            onPressed: () => Navigator.pop(context), child: const Text('取消')),
        FilledButton(
            key: const ValueKey('mesh-join-next'),
            onPressed: () => Navigator.pop(context, _ctrl.text),
            child: const Text('下一步')),
      ],
    );
  }
}
