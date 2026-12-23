import 'package:flutter/material.dart';
import '../services/connection_service.dart';
import '../services/plugin_service.dart';
import '../desktop/pages/plugin_webview_page.dart';
import '../theme/pb_theme.dart';

class PluginsScreen extends StatefulWidget {
  const PluginsScreen({super.key});

  @override
  State<PluginsScreen> createState() => _PluginsScreenState();
}

class _PluginsScreenState extends State<PluginsScreen> {
  List<PluginInfo> _plugins = [];
  bool _loading = true;
  String? _error;
  String? _serverUrl;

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
    _serverUrl = url;
    try {
      final plugins = await PluginService(url).listPlugins();
      if (!mounted) return;
      setState(() {
        _plugins = plugins.where((p) => p.isEnabled).toList();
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

  void _openPlugin(PluginInfo p) {
    if (_serverUrl == null) return;
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => PluginWebViewPage(plugin: p, serverUrl: _serverUrl!),
    ));
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('助手'),
        actions: [
          IconButton(icon: const Icon(Icons.refresh), onPressed: _load)
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? Center(
                  child: Text(_error!,
                      style: const TextStyle(color: PbColors.coral)))
              : _plugins.isEmpty
                  ? const _EmptyAssistantState()
                  : ListView.separated(
                      itemCount: _plugins.length,
                      separatorBuilder: (_, __) => const Divider(height: 1),
                      itemBuilder: (_, i) {
                        final p = _plugins[i];
                        return ListTile(
                          leading: const Icon(Icons.extension,
                              color: PbColors.amber),
                          title: Text(p.name),
                          subtitle: Text(
                            p.description,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: const Icon(Icons.chevron_right),
                          onTap: () => _openPlugin(p),
                        );
                      },
                    ),
    );
  }
}

class _EmptyAssistantState extends StatelessWidget {
  const _EmptyAssistantState();

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 32),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              Icons.auto_awesome_rounded,
              size: 56,
              color: PbColors.text3,
            ),
            const SizedBox(height: 14),
            const Text(
              '暂无内容助手',
              style: TextStyle(fontSize: 18, fontWeight: FontWeight.w700),
            ),
            const SizedBox(height: 8),
            Text(
              '之后 AI 搜索、图片处理、音频处理和文件处理都会从这里接入。',
              textAlign: TextAlign.center,
              style: TextStyle(color: PbColors.text2, height: 1.35),
            ),
          ],
        ),
      ),
    );
  }
}
