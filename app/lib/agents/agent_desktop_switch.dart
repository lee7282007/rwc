import 'package:dio/dio.dart';
import 'package:flutter/material.dart';

/// The desktop app's 「允许手机控制 AI」 switch. Only this computer may flip
/// it: the node accepts the change from its own desktop app alone.
class AgentOperateSwitch extends StatefulWidget {
  const AgentOperateSwitch(
      {super.key, required this.baseUrl, required this.localToken, this.dio});

  final String baseUrl;
  final String? localToken;
  final Dio? dio;

  @override
  State<AgentOperateSwitch> createState() => _AgentOperateSwitchState();
}

class _AgentOperateSwitchState extends State<AgentOperateSwitch> {
  late final Dio _dio = widget.dio ??
      Dio(BaseOptions(
        baseUrl: widget.baseUrl,
        connectTimeout: const Duration(seconds: 5),
        receiveTimeout: const Duration(seconds: 10),
        headers: {
          if (widget.localToken != null && widget.localToken!.isNotEmpty)
            'X-Local-Token': widget.localToken,
        },
      ));
  bool? _on;
  bool _saving = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final resp = await _dio.get('/api/agents');
      final host = (resp.data as Map)['host'] as Map?;
      if (mounted) setState(() => _on = host?['operate_enabled'] == true);
    } catch (_) {
      if (mounted) setState(() => _on = null);
    }
  }

  Future<void> _set(bool on) async {
    if (on) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: const Text('允许手机控制这台电脑上的 AI？'),
          content: const Text('打开后，你的手机可以让这台电脑上的 Claude Code 开对话、改文件、运行命令。'
              '它以你的身份在这台电脑上做事，所以只给你自己的手机用。随时可以在这里关掉，关掉时正在运行的对话会停下。'),
          actions: [
            TextButton(
                onPressed: () => Navigator.pop(ctx, false),
                child: const Text('取消')),
            FilledButton(
                onPressed: () => Navigator.pop(ctx, true),
                child: const Text('打开')),
          ],
        ),
      );
      if (ok != true) return;
    }
    setState(() => _saving = true);
    try {
      await _dio.put('/api/agents/settings', data: {'operate_enabled': on});
      if (mounted) setState(() => _on = on);
    } catch (_) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(const SnackBar(content: Text('没改成：节点暂时连不上')));
      }
    }
    if (mounted) setState(() => _saving = false);
  }

  @override
  Widget build(BuildContext context) {
    if (_saving) {
      return const SizedBox(
          width: 20,
          height: 20,
          child: CircularProgressIndicator(strokeWidth: 2));
    }
    return Switch(
      key: const ValueKey('agent-operate-switch'),
      value: _on ?? false,
      onChanged: _on == null ? null : _set,
    );
  }
}
