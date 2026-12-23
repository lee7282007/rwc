import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'dispatch_client.dart';
import 'dispatch_models.dart';

/// The desktop's 「调度助手」 card: which model the phone's assistant talks
/// with, and its API key. Set here only: the key never goes to the phone.
class DispatchSettingsCard extends StatefulWidget {
  const DispatchSettingsCard({super.key, required this.api});

  final DispatchSettingsApi api;

  @override
  State<DispatchSettingsCard> createState() => _DispatchSettingsCardState();
}

class _DispatchSettingsCardState extends State<DispatchSettingsCard> {
  DispatchSettings? _saved;
  String? _problem;
  String? _note;
  bool _busy = false;

  String _provider = 'deepseek';
  String _taskMode = 'default';
  bool _confirm = true;
  final _key = TextEditingController();
  final _model = TextEditingController();
  final _baseUrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _key.dispose();
    _model.dispose();
    _baseUrl.dispose();
    super.dispose();
  }

  void _show(DispatchSettings s) {
    _saved = s;
    _provider = s.provider;
    _taskMode = s.taskMode;
    _confirm = !s.noConfirm;
    _model.text = s.provider == 'custom' ? s.model : '';
    _baseUrl.text = s.provider == 'custom' ? s.baseUrl : '';
    _key.clear();
  }

  Future<void> _load() async {
    try {
      final s = await widget.api.get();
      if (mounted) setState(() => _show(s));
    } catch (e) {
      if (mounted) setState(() => _problem = e.toString());
    }
  }

  Future<void> _save() async {
    setState(() {
      _busy = true;
      _note = null;
      _problem = null;
    });
    try {
      final custom = _provider == 'custom';
      final s = await widget.api.update(
        provider: _provider,
        apiKey: _key.text,
        baseUrl: custom ? _baseUrl.text.trim() : '',
        model: custom ? _model.text.trim() : '',
        taskMode: _taskMode,
        noConfirm: !_confirm,
      );
      if (!mounted) return;
      setState(() {
        _show(s);
        _note = s.hasKey ? '已保存。手机上「电脑上的 AI」里的「调度助手」可以用了。' : '已保存，还差 API key。';
      });
    } catch (e) {
      if (mounted) setState(() => _problem = e.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final saved = _saved;
    if (saved == null) {
      return Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Text(_problem ?? '正在读取…',
            style: TextStyle(
                color: _problem == null ? PbColors.text3 : PbColors.coral,
                fontSize: 12.5)),
      );
    }
    final custom = _provider == 'custom';
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        const Text(
          '在手机上和调度助手说话，它会把事情派给各台电脑上的 Claude Code，做完再告诉你结果。'
          '它用的大模型在这里设置，API key 只存在这台电脑上。',
          style: TextStyle(color: PbColors.text3, fontSize: 12.5, height: 1.45),
        ),
        const SizedBox(height: 12),
        _row(
          '模型服务',
          DropdownButton<String>(
            key: const ValueKey('dispatch-provider'),
            value: _provider,
            isDense: true,
            underline: const SizedBox.shrink(),
            items: [
              for (final e in dispatchProviders.entries)
                DropdownMenuItem(value: e.key, child: Text(e.value)),
            ],
            onChanged: _busy ? null : (v) => setState(() => _provider = v!),
          ),
        ),
        _row(
          'API key',
          SizedBox(
            width: 280,
            child: TextField(
              key: const ValueKey('dispatch-key'),
              controller: _key,
              obscureText: true,
              enabled: !_busy,
              decoration: InputDecoration(
                isDense: true,
                hintText: saved.hasKey && _provider == saved.provider
                    ? '已保存 ${saved.keyHint}，要换就粘贴新的'
                    : '粘贴 API key',
              ),
            ),
          ),
        ),
        if (_provider == 'deepseek')
          const Padding(
            padding: EdgeInsets.only(bottom: 8),
            child: Text('在 platform.deepseek.com 注册后创建 API key，充值几块钱能用很久。',
                style: TextStyle(color: PbColors.text4, fontSize: 12)),
          ),
        if (_provider == 'qwen')
          const Padding(
            padding: EdgeInsets.only(bottom: 8),
            child: Text('在阿里云百炼（bailian.console.aliyun.com）创建 API key。',
                style: TextStyle(color: PbColors.text4, fontSize: 12)),
          ),
        if (custom) ...[
          _row(
            '接口地址',
            SizedBox(
              width: 280,
              child: TextField(
                key: const ValueKey('dispatch-base-url'),
                controller: _baseUrl,
                enabled: !_busy,
                decoration: const InputDecoration(
                    isDense: true, hintText: 'https://…/v1'),
              ),
            ),
          ),
          _row(
            '模型名',
            SizedBox(
              width: 280,
              child: TextField(
                key: const ValueKey('dispatch-model'),
                controller: _model,
                enabled: !_busy,
                decoration: const InputDecoration(isDense: true),
              ),
            ),
          ),
        ],
        _row(
          '派出去的任务',
          DropdownButton<String>(
            key: const ValueKey('dispatch-task-mode'),
            value: _taskMode,
            isDense: true,
            underline: const SizedBox.shrink(),
            items: [
              for (final e in dispatchTaskModes.entries)
                DropdownMenuItem(value: e.key, child: Text(e.value)),
            ],
            onChanged: _busy ? null : (v) => setState(() => _taskMode = v!),
          ),
        ),
        _row(
          '派之前先复述确认',
          Switch(
            key: const ValueKey('dispatch-confirm'),
            value: _confirm,
            onChanged: _busy ? null : (v) => setState(() => _confirm = v),
          ),
        ),
        const SizedBox(height: 4),
        Row(
          children: [
            Expanded(
              child: Text(
                _problem ??
                    _note ??
                    (saved.hasKey ? '已设置好。' : '还没有 API key，手机上的调度助手还不能用。'),
                style: TextStyle(
                    color: _problem != null
                        ? PbColors.coral
                        : saved.hasKey
                            ? PbColors.green
                            : PbColors.text3,
                    fontSize: 12.5),
              ),
            ),
            FilledButton(
              key: const ValueKey('dispatch-save'),
              onPressed: _busy ? null : _save,
              child: Text(_busy ? '正在保存…' : '保存'),
            ),
          ],
        ),
      ],
    );
  }

  Widget _row(String label, Widget field) => Padding(
        padding: const EdgeInsets.only(bottom: 10),
        child: Row(
          children: [
            Expanded(
                child: Text(label,
                    style:
                        const TextStyle(color: PbColors.text, fontSize: 13.5))),
            field,
          ],
        ),
      );
}
