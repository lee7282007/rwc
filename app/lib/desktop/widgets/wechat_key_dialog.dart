import 'package:flutter/material.dart';

import '../../theme/pb_theme.dart';
import '../wechat_key_refresh.dart';

/// Shows [flow] in a dialog until the owner closes it: a spinner and the
/// helper's latest message while it works, 取消 while the helper may run,
/// and the outcome at the end. The flow is not started here.
Future<void> showWechatKeyDialog(
    BuildContext context, WechatKeyRefreshFlow flow) {
  return showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (_) => WechatKeyDialog(flow: flow),
  );
}

class WechatKeyDialog extends StatelessWidget {
  const WechatKeyDialog({super.key, required this.flow});

  final WechatKeyRefreshFlow flow;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: flow,
      builder: (context, _) {
        final phase = flow.phase;
        final (IconData? icon, Color color) = switch (phase) {
          KeyRefreshPhase.restored => (
              Icons.check_circle_rounded,
              PbColors.green
            ),
          KeyRefreshPhase.syncPending => (
              Icons.schedule_rounded,
              PbColors.amber
            ),
          KeyRefreshPhase.failed => (
              Icons.error_outline_rounded,
              PbColors.coral
            ),
          KeyRefreshPhase.cancelled => (Icons.block_rounded, PbColors.text2),
          _ => (null, PbColors.amber),
        };
        return AlertDialog(
          title: const Text('重新获取密钥', style: TextStyle(fontSize: 16)),
          content: SizedBox(
            width: 380,
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  width: 22,
                  height: 22,
                  child: icon == null
                      ? const Padding(
                          padding: EdgeInsets.all(2),
                          child: CircularProgressIndicator(strokeWidth: 2.2),
                        )
                      : Icon(icon, size: 22, color: color),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    flow.message,
                    style: TextStyle(
                      color: icon == null ? PbColors.text : color,
                      fontSize: 14,
                      height: 21 / 14,
                    ),
                  ),
                ),
              ],
            ),
          ),
          actions: [
            if (flow.canCancel)
              TextButton(
                onPressed: flow.cancel,
                child: const Text('取消'),
              )
            else if (flow.busy)
              // Syncing goes on in the node: closing only hides the dialog.
              TextButton(
                onPressed: () => Navigator.of(context).pop(),
                child: const Text('关闭'),
              )
            else
              FilledButton(
                onPressed: () => Navigator.of(context).pop(),
                child: const Text('好'),
              ),
          ],
        );
      },
    );
  }
}
