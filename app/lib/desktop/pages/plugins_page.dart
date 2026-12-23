import 'package:flutter/material.dart';
import '../../services/connection_service.dart';
import '../../services/plugin_service.dart';
import '../../theme/pb_theme.dart';

class PluginsPage extends StatefulWidget {
  const PluginsPage({super.key});

  @override
  State<PluginsPage> createState() => _PluginsPageState();
}

class _PluginsPageState extends State<PluginsPage> {
  List<PluginInfo> _plugins = [];
  bool _loading = true;
  String? _error;
  late PluginService _svc;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    final url = await ConnectionService().getSavedServer();
    if (!mounted) return;
    if (url == null) {
      setState(() {
        _loading = false;
        _error = '未连接服务器';
      });
      return;
    }
    _svc = PluginService(url);
    try {
      final plugins = await _svc.listPlugins();
      if (!mounted) return;
      setState(() {
        _plugins = plugins;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.toString();
      });
    }
  }

  Future<void> _toggleStatus(PluginInfo p) async {
    final next = p.isEnabled ? 'disabled' : 'enabled';
    try {
      await _svc.setPluginStatus(p.id, next);
      if (!mounted) return;
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('操作失败: $e')));
    }
  }

  Future<void> _uninstall(PluginInfo p) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => AlertDialog(
        title: const Text('卸载插件'),
        content: Text('确认卸载 "${p.name}"？'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('取消')),
          TextButton(
              onPressed: () => Navigator.pop(context, true),
              child: const Text('卸载', style: TextStyle(color: PbColors.coral))),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await _svc.uninstallPlugin(p.id);
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('卸载失败: $e')));
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        backgroundColor: PbColors.surface,
        title: const Text('插件', style: TextStyle(color: PbColors.text)),
        actions: [
          IconButton(
              icon: const Icon(Icons.refresh, color: PbColors.text),
              onPressed: _load),
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? Center(
                  child: Text(_error!,
                      style: const TextStyle(color: PbColors.coral)))
              : _plugins.isEmpty
                  ? _emptyState()
                  : ListView.builder(
                      padding: const EdgeInsets.all(16),
                      itemCount: _plugins.length,
                      itemBuilder: (_, i) => _pluginCard(_plugins[i]),
                    ),
    );
  }

  Widget _emptyState() => Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.extension_outlined, size: 64, color: PbColors.text3),
            const SizedBox(height: 16),
            Text('暂无插件', style: TextStyle(color: PbColors.text2, fontSize: 16)),
            const SizedBox(height: 8),
            Text('通过 API 安装插件，或等待插件市场上线',
                style: TextStyle(color: PbColors.text3, fontSize: 13)),
          ],
        ),
      );

  Widget _pluginCard(PluginInfo p) => Container(
        margin: const EdgeInsets.only(bottom: 12),
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(
            color: PbColors.surface, borderRadius: BorderRadius.circular(12)),
        child: Row(
          children: [
            const Icon(Icons.extension, size: 40, color: PbColors.amber),
            const SizedBox(width: 16),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(p.name,
                      style: const TextStyle(
                          color: PbColors.text,
                          fontSize: 15,
                          fontWeight: FontWeight.w600)),
                  const SizedBox(height: 4),
                  Text(p.description,
                      style: TextStyle(color: PbColors.text2, fontSize: 12),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis),
                  const SizedBox(height: 4),
                  Row(children: [
                    _tag(p.dataFlow, PbColors.cyan),
                    const SizedBox(width: 6),
                    _tag('v${p.version}', PbColors.text2),
                  ]),
                ],
              ),
            ),
            Switch(
              value: p.isEnabled,
              onChanged: (_) => _toggleStatus(p),
            ),
            IconButton(
              icon: const Icon(Icons.delete_outline, color: PbColors.coral),
              onPressed: () => _uninstall(p),
            ),
          ],
        ),
      );

  Widget _tag(String label, Color color) => Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
        decoration: BoxDecoration(
          color: color.withValues(alpha: 0.15),
          borderRadius: BorderRadius.circular(4),
        ),
        child: Text(label, style: TextStyle(color: color, fontSize: 11)),
      );
}
