import 'dart:io';
import 'package:flutter/material.dart';
import '../services/registry_service.dart';
import '../services/api_service.dart';
import '../services/auth_service.dart';
import '../services/connection_service.dart';
import '../theme/pb_theme.dart';

class ServersScreen extends StatefulWidget {
  final String registryUrl;
  final void Function(String serverIP, String deviceId) onConnected;

  const ServersScreen({
    super.key,
    required this.registryUrl,
    required this.onConnected,
  });

  @override
  State<ServersScreen> createState() => _ServersScreenState();
}

class _ServersScreenState extends State<ServersScreen> {
  List<ServerNode> _servers = [];
  bool _loading = true;
  String? _error;
  String? _connectingId;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    if (!mounted) return;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final registry = RegistryService(baseUrl: widget.registryUrl);
      final servers = await registry.getServers();
      if (!mounted) return;
      setState(() {
        _servers = servers;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = '加载失败: $e';
        _loading = false;
      });
    }
  }

  Future<void> _connect(ServerNode server) async {
    if (!server.isReady) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('服务器尚未就绪，请先在电脑上启动 RWC')),
      );
      return;
    }

    setState(() => _connectingId = server.nodeId);

    try {
      final authService = AuthService();
      final accessToken = await authService.getAccessToken();
      if (accessToken == null || accessToken.isEmpty) {
        throw Exception('未登录');
      }

      final api = ApiService(server.baseUrl);
      final deviceName = '${Platform.operatingSystem} device';
      final platform = Platform.operatingSystem;

      final deviceId = await api.registerDevice(
        name: deviceName,
        platform: platform,
        accessToken: accessToken,
      );

      await ConnectionService().savePairing(
        instanceId: server.nodeId,
        serverIP: server.nodeAddress,
        servicePort: server.servicePort,
        deviceId: deviceId,
      );

      if (mounted) {
        Navigator.pop(context);
        widget.onConnected(server.nodeAddress, deviceId);
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _connectingId = null;
          _error = '连接失败: $e';
        });
      }
    }
  }

  IconData _platformIcon(String platform) {
    switch (platform.toLowerCase()) {
      case 'windows':
        return Icons.desktop_windows_rounded;
      case 'darwin':
      case 'macos':
        return Icons.laptop_mac_rounded;
      case 'linux':
        return Icons.computer_rounded;
      default:
        return Icons.devices_rounded;
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('选择服务器'),
        leading: IconButton(
          icon: const Icon(Icons.close),
          onPressed: () => Navigator.pop(context),
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.refresh_rounded),
            onPressed: _loading ? null : _load,
          ),
        ],
      ),
      body: SafeArea(
        child: _loading
            ? const Center(child: CircularProgressIndicator())
            : _servers.isEmpty
                ? _buildEmpty()
                : _buildList(),
      ),
    );
  }

  Widget _buildEmpty() {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(32),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.computer_outlined, size: 64, color: PbColors.text3),
            const SizedBox(height: 16),
            Text(
              '未找到服务器',
              style: TextStyle(fontSize: 20, color: PbColors.text2),
            ),
            const SizedBox(height: 8),
            Text(
              '请在电脑上启动 RWC 并登录同一账号',
              style: TextStyle(fontSize: 14, color: PbColors.text2),
              textAlign: TextAlign.center,
            ),
            const SizedBox(height: 24),
            FilledButton.icon(
              onPressed: _load,
              icon: const Icon(Icons.refresh_rounded),
              label: const Text('重新搜索'),
            ),
          ],
        ),
      ),
    );
  }

  Widget _buildList() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 20, 20, 8),
          child: Text(
            '账号下的服务器',
            style: TextStyle(fontSize: 13, color: PbColors.text2),
          ),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 4),
            child: Text(_error!,
                style: const TextStyle(color: PbColors.coral, fontSize: 13)),
          ),
        Expanded(
          child: ListView.separated(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            itemCount: _servers.length,
            separatorBuilder: (_, __) => const Divider(height: 1),
            itemBuilder: (_, i) {
              final s = _servers[i];
              final isConnecting = _connectingId == s.nodeId;
              return ListTile(
                leading: Icon(
                  _platformIcon(s.platform),
                  color: s.isReady ? PbColors.amber : PbColors.text3,
                ),
                title: Text(s.nodeName.isNotEmpty ? s.nodeName : s.platform),
                subtitle: Text(
                  s.isReady ? s.nodeAddress : '尚未就绪',
                  style: TextStyle(
                    color: s.isReady ? PbColors.text2 : PbColors.amber,
                    fontSize: 12,
                  ),
                ),
                trailing: isConnecting
                    ? const SizedBox(
                        width: 20,
                        height: 20,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.chevron_right_rounded),
                onTap: isConnecting ? null : () => _connect(s),
              );
            },
          ),
        ),
      ],
    );
  }
}
