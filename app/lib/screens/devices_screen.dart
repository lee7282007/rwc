import 'dart:async';
import 'package:flutter/material.dart';
import '../services/api_service.dart';
import '../theme/pb_theme.dart';

class DevicesScreen extends StatefulWidget {
  final String serverUrl;
  const DevicesScreen({super.key, required this.serverUrl});

  @override
  State<DevicesScreen> createState() => _DevicesScreenState();
}

class _DevicesScreenState extends State<DevicesScreen> {
  List<Map<String, dynamic>> _devices = [];
  bool _loading = true;
  String? _error;
  Timer? _refreshTimer;

  @override
  void initState() {
    super.initState();
    _load();
    // Auto-refresh every 10 seconds for online status updates
    _refreshTimer = Timer.periodic(
      const Duration(seconds: 10),
      (_) => _load(silent: true),
    );
  }

  @override
  void dispose() {
    _refreshTimer?.cancel();
    super.dispose();
  }

  Future<void> _load({bool silent = false}) async {
    if (!silent) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    try {
      final api = ApiService(widget.serverUrl);
      final devices = await api.getDevices();
      if (mounted) {
        setState(() {
          _devices = devices;
          _loading = false;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _loading = false;
          _error = silent ? _error : '无法获取设备列表';
        });
      }
    }
  }

  bool _isOnline(Map<String, dynamic> d) {
    final ls = d['last_sync'] as String?;
    if (ls == null) return false;
    final dt = DateTime.tryParse(ls);
    if (dt == null) return false;
    return DateTime.now().difference(dt).inMinutes < 5;
  }

  IconData _platformIcon(String platform) {
    switch (platform.toLowerCase()) {
      case 'ios':
        return Icons.phone_iphone_rounded;
      case 'android':
        return Icons.phone_android_rounded;
      case 'windows':
        return Icons.desktop_windows_rounded;
      case 'macos':
      case 'mac':
        return Icons.laptop_mac_rounded;
      case 'linux':
        return Icons.computer_rounded;
      default:
        return Icons.devices_rounded;
    }
  }

  String _platformLabel(String platform) {
    switch (platform.toLowerCase()) {
      case 'ios':
        return 'iPhone';
      case 'android':
        return 'Android';
      case 'windows':
        return 'Windows';
      case 'macos':
        return 'macOS';
      case 'linux':
        return 'Linux';
      default:
        return platform;
    }
  }

  String _formatTime(String? iso) {
    if (iso == null) return '从未同步';
    final dt = DateTime.tryParse(iso);
    if (dt == null) return iso;
    final diff = DateTime.now().difference(dt);
    if (diff.inMinutes < 1) return '刚刚';
    if (diff.inMinutes < 60) return '${diff.inMinutes} 分钟前';
    if (diff.inHours < 24) return '${diff.inHours} 小时前';
    if (diff.inDays < 7) return '${diff.inDays} 天前';
    return '${dt.year}-${dt.month.toString().padLeft(2, '0')}-${dt.day.toString().padLeft(2, '0')}';
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title:
            const Text('设备列表', style: TextStyle(fontWeight: FontWeight.w600)),
        actions: [
          IconButton(
            icon: const Icon(Icons.refresh_rounded),
            onPressed: _load,
            tooltip: '刷新',
          ),
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? _buildError()
              : _devices.isEmpty
                  ? _buildEmpty()
                  : _buildList(),
    );
  }

  Widget _buildError() {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.error_outline_rounded, size: 56, color: PbColors.text3),
          const SizedBox(height: 16),
          Text(_error!, style: TextStyle(fontSize: 16, color: PbColors.text2)),
          const SizedBox(height: 16),
          FilledButton.tonal(
            onPressed: _load,
            child: const Text('重试'),
          ),
        ],
      ),
    );
  }

  Widget _buildEmpty() {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.devices_rounded, size: 64, color: PbColors.text3),
          const SizedBox(height: 16),
          Text('暂无设备', style: TextStyle(fontSize: 18, color: PbColors.text2)),
          const SizedBox(height: 8),
          Text('扫描电脑上的二维码配对设备',
              style: TextStyle(fontSize: 14, color: PbColors.text3)),
        ],
      ),
    );
  }

  Widget _buildList() {
    // Sort: online first, then by last_sync descending
    final sorted = List<Map<String, dynamic>>.from(_devices)
      ..sort((a, b) {
        final aOn = _isOnline(a);
        final bOn = _isOnline(b);
        if (aOn != bOn) return aOn ? -1 : 1;
        final aSync = a['last_sync'] as String? ?? '';
        final bSync = b['last_sync'] as String? ?? '';
        return bSync.compareTo(aSync);
      });

    final onlineCount = sorted.where(_isOnline).length;

    return Column(
      children: [
        // Summary bar
        Container(
          width: double.infinity,
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 12),
          color: Theme.of(context)
              .colorScheme
              .surfaceContainerHighest
              .withValues(alpha: 0.3),
          child: Text(
            '共 ${sorted.length} 台设备，$onlineCount 台在线',
            style: TextStyle(fontSize: 13, color: PbColors.text2),
          ),
        ),
        Expanded(
          child: RefreshIndicator(
            onRefresh: _load,
            child: ListView.builder(
              padding: const EdgeInsets.symmetric(vertical: 8),
              itemCount: sorted.length,
              itemBuilder: (_, i) => _buildDeviceCard(sorted[i]),
            ),
          ),
        ),
      ],
    );
  }

  Widget _buildDeviceCard(Map<String, dynamic> d) {
    final name = d['name'] as String? ?? '未知设备';
    final platform = d['platform'] as String? ?? '';
    final online = _isOnline(d);

    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
      child: Container(
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(
          color: Theme.of(context).colorScheme.surface,
          borderRadius: BorderRadius.circular(14),
          border: Border.all(
            color: online
                ? PbColors.green.withValues(alpha: 0.3)
                : PbColors.hairline,
          ),
          boxShadow: [
            BoxShadow(
              color: Colors.black.withValues(alpha: 0.04),
              blurRadius: 8,
              offset: const Offset(0, 2),
            ),
          ],
        ),
        child: Row(
          children: [
            // Platform icon with online indicator
            Stack(
              children: [
                Container(
                  width: 50,
                  height: 50,
                  decoration: BoxDecoration(
                    color: (online ? PbColors.amber : PbColors.text3)
                        .withValues(alpha: 0.1),
                    borderRadius: BorderRadius.circular(14),
                  ),
                  child: Icon(
                    _platformIcon(platform),
                    color: online ? PbColors.amber : PbColors.text3,
                    size: 26,
                  ),
                ),
                // Online dot
                Positioned(
                  right: 0,
                  bottom: 0,
                  child: Container(
                    width: 14,
                    height: 14,
                    decoration: BoxDecoration(
                      shape: BoxShape.circle,
                      color: online ? PbColors.green : PbColors.text3,
                      border: Border.all(
                        color: Theme.of(context).colorScheme.surface,
                        width: 2.5,
                      ),
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(width: 14),
            // Device info
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(name,
                      style: const TextStyle(
                          fontSize: 16, fontWeight: FontWeight.w600)),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      Container(
                        padding: const EdgeInsets.symmetric(
                            horizontal: 8, vertical: 2),
                        decoration: BoxDecoration(
                          color: PbColors.surface2,
                          borderRadius: BorderRadius.circular(6),
                        ),
                        child: Text(
                          _platformLabel(platform),
                          style: TextStyle(fontSize: 11, color: PbColors.text2),
                        ),
                      ),
                      const SizedBox(width: 8),
                      Text(
                        online ? '在线' : '离线',
                        style: TextStyle(
                          fontSize: 12,
                          color: online ? PbColors.green : PbColors.text2,
                          fontWeight: FontWeight.w500,
                        ),
                      ),
                    ],
                  ),
                ],
              ),
            ),
            // Last sync
            Column(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
                Text('最近活动',
                    style: TextStyle(fontSize: 11, color: PbColors.text2)),
                const SizedBox(height: 3),
                Text(
                  _formatTime(d['last_sync'] as String?),
                  style: TextStyle(fontSize: 13, color: PbColors.text2),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}
