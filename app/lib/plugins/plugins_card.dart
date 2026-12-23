import 'dart:async';

import 'package:flutter/material.dart';

import 'plugins_client.dart';

/// 设置 › 插件: every plugin, by kind. Built-in ones have a switch; each one
/// says how it is doing and what it may do. A plugin that is starting is
/// looked at again shortly, until it settles.
class PluginsCard extends StatefulWidget {
  final PluginsApi api;

  const PluginsCard({super.key, required this.api});

  @override
  State<PluginsCard> createState() => _PluginsCardState();
}

class _PluginsCardState extends State<PluginsCard> {
  List<PluginInfo>? _plugins;
  String? _error;
  final _busy = <String>{};
  Timer? _again;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _again?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final list = await widget.api.list();
      if (!mounted) return;
      setState(() {
        _plugins = list;
        _error = null;
      });
      _again?.cancel();
      if (list.any((p) => p.state == 'starting')) {
        _again = Timer(const Duration(seconds: 2), _load);
      }
    } catch (e) {
      if (mounted) setState(() => _error = '$e');
    }
  }

  Future<void> _set(PluginInfo p, bool on) async {
    setState(() => _busy.add(p.id));
    try {
      await widget.api.setEnabled(p.id, on);
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text('$e')));
      }
    } finally {
      if (mounted) setState(() => _busy.remove(p.id));
      await _load();
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final quiet = theme.textTheme.bodySmall?.copyWith(
      color: theme.colorScheme.onSurfaceVariant,
    );
    if (_error != null) {
      return ListTile(
        title: Text(_error!),
        trailing: TextButton(onPressed: _load, child: const Text('重试')),
      );
    }
    final plugins = _plugins;
    if (plugins == null) {
      return const Padding(
        padding: EdgeInsets.all(16),
        child: Center(child: CircularProgressIndicator()),
      );
    }
    if (plugins.isEmpty) {
      return Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Text('还没有可以单独开关的插件。备份、相册、录音这些核心功能一直开着，不在这里。', style: quiet),
      );
    }
    const sections = [
      (pluginKindBuiltin, '内置插件'),
      (pluginKindProcess, '单独安装的程序'),
      (pluginKindWeb, '手机小应用'),
    ];
    final shown = [
      for (final (kind, title) in sections)
        if (plugins.any((p) => p.kind == kind))
          (title, plugins.where((p) => p.kind == kind).toList()),
    ];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        for (final (title, list) in shown) ...[
          if (shown.length > 1)
            Padding(
              padding: const EdgeInsets.only(top: 8, bottom: 2),
              child: Text(
                title,
                style: theme.textTheme.labelLarge?.copyWith(
                  color: theme.colorScheme.primary,
                ),
              ),
            ),
          for (final p in list) _tile(p, theme, quiet),
        ],
      ],
    );
  }

  Widget _tile(PluginInfo p, ThemeData theme, TextStyle? quiet) {
    final lines = [
      if (p.description.isNotEmpty) p.description,
      if (p.permissionLine.isNotEmpty) p.permissionLine,
      p.statusLine,
    ];
    final subtitle = Text(
      lines.join('\n'),
      style: p.state == 'failed'
          ? quiet?.copyWith(color: theme.colorScheme.error)
          : quiet,
    );
    if (!p.switchable && p.kind != pluginKindBuiltin) {
      return ListTile(
        key: ValueKey('plugin-${p.kind}-${p.id}'),
        contentPadding: EdgeInsets.zero,
        title: Text(p.name),
        subtitle: subtitle,
        isThreeLine: lines.length > 1,
      );
    }
    return SwitchListTile(
      key: ValueKey('plugin-${p.id}'),
      contentPadding: EdgeInsets.zero,
      title: Text(p.name),
      subtitle: subtitle,
      isThreeLine: lines.length > 1,
      value: p.enabled,
      onChanged: !p.switchable || !p.supported || _busy.contains(p.id)
          ? null
          : (on) => _set(p, on),
    );
  }
}
