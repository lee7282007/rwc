import 'package:flutter/material.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';

class DevicesPage extends StatefulWidget {
  final ApiService api;
  const DevicesPage({super.key, required this.api});

  @override
  State<DevicesPage> createState() => _DevicesPageState();
}

class _DevicesPageState extends State<DevicesPage> {
  List<Map<String, dynamic>> _devices = [];
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() => _loading = true);
    try {
      final devices = await widget.api.getDevices();
      setState(() {
        _devices = devices;
        _loading = false;
      });
    } catch (_) {
      setState(() => _loading = false);
    }
  }

  Future<void> _removeDevice(Map<String, dynamic> device) async {
    final name = device['name'] ?? 'Unknown';
    final id = device['id'] as String?;
    if (id == null) return;

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Remove Device'),
        content: Text('Remove "$name" from this server?'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: FilledButton.styleFrom(
                backgroundColor: PbColors.coral,
                foregroundColor: const Color(0xFF2B0B04)),
            child: const Text('Remove'),
          ),
        ],
      ),
    );

    if (confirmed == true) {
      try {
        await widget.api.deleteDevice(id);
        await _load();
      } catch (e) {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
                content: Text('Failed: $e'),
                backgroundColor: const Color(0xFF45231E)),
          );
        }
      }
    }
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
      default:
        return Icons.devices_rounded;
    }
  }

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.all(24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              const Text('Devices',
                  style: TextStyle(fontSize: 24, fontWeight: FontWeight.w700)),
              const Spacer(),
              IconButton(
                icon: const Icon(Icons.refresh_rounded, size: 20),
                onPressed: _load,
                tooltip: 'Refresh',
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            'Phones and computers connected to this RWC server',
            style: TextStyle(color: PbColors.text2, fontSize: 13),
          ),
          const SizedBox(height: 24),
          if (_loading)
            const Expanded(child: Center(child: CircularProgressIndicator()))
          else if (_devices.isEmpty)
            Expanded(
              child: Center(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(Icons.devices_outlined,
                        size: 64, color: PbColors.text3),
                    const SizedBox(height: 16),
                    Text('No devices connected',
                        style: TextStyle(fontSize: 16, color: PbColors.text2)),
                    const SizedBox(height: 8),
                    Text(
                      'Open RWC on your phone and sign in with the same account to connect',
                      style: TextStyle(fontSize: 13, color: PbColors.text3),
                    ),
                  ],
                ),
              ),
            )
          else
            Expanded(
              child: ListView.separated(
                itemCount: _devices.length,
                separatorBuilder: (_, __) => const SizedBox(height: 8),
                itemBuilder: (_, i) {
                  final d = _devices[i];
                  return Container(
                    padding: const EdgeInsets.all(16),
                    decoration: BoxDecoration(
                      color: PbColors.surface,
                      borderRadius: BorderRadius.circular(12),
                      border: Border.all(color: PbColors.hairline, width: 1),
                    ),
                    child: Row(
                      children: [
                        Container(
                          width: 48,
                          height: 48,
                          decoration: BoxDecoration(
                            color: PbColors.amberTint,
                            borderRadius: BorderRadius.circular(12),
                          ),
                          child: Icon(
                            _platformIcon(d['platform'] ?? ''),
                            color: PbColors.amber,
                            size: 24,
                          ),
                        ),
                        const SizedBox(width: 16),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                d['name'] ?? 'Unknown Device',
                                style: const TextStyle(
                                    fontSize: 15, fontWeight: FontWeight.w600),
                              ),
                              const SizedBox(height: 4),
                              Row(
                                children: [
                                  Text(
                                    d['platform'] ?? '',
                                    style: TextStyle(
                                        color: PbColors.text2, fontSize: 13),
                                  ),
                                  if (d['node_address'] != null &&
                                      (d['node_address'] as String)
                                          .isNotEmpty) ...[
                                    const SizedBox(width: 8),
                                    Text(
                                      d['node_address'],
                                      style: TextStyle(
                                          color: PbColors.text3,
                                          fontSize: 12,
                                          fontFamily: PbFonts.mono,
                                          fontFamilyFallback:
                                              PbFonts.monoFallback),
                                    ),
                                  ],
                                ],
                              ),
                            ],
                          ),
                        ),
                        if (d['last_sync'] != null) ...[
                          Column(
                            crossAxisAlignment: CrossAxisAlignment.end,
                            children: [
                              Text('Last sync',
                                  style: TextStyle(
                                      color: PbColors.text3, fontSize: 11)),
                              const SizedBox(height: 2),
                              Text(
                                _formatTime(d['last_sync']),
                                style: TextStyle(
                                    color: PbColors.text2, fontSize: 13),
                              ),
                            ],
                          ),
                        ],
                        const SizedBox(width: 8),
                        IconButton(
                          icon: Icon(Icons.delete_outline_rounded,
                              color: PbColors.text3, size: 18),
                          tooltip: 'Remove device',
                          onPressed: () => _removeDevice(d),
                        ),
                      ],
                    ),
                  );
                },
              ),
            ),
        ],
      ),
    );
  }

  String _formatTime(String? iso) {
    if (iso == null) return '';
    final dt = DateTime.tryParse(iso);
    if (dt == null) return iso;
    final now = DateTime.now();
    final diff = now.difference(dt);
    if (diff.inMinutes < 1) return 'Just now';
    if (diff.inHours < 1) return '${diff.inMinutes}m ago';
    if (diff.inDays < 1) return '${diff.inHours}h ago';
    if (diff.inDays < 7) return '${diff.inDays}d ago';
    return '${dt.year}-${dt.month.toString().padLeft(2, '0')}-${dt.day.toString().padLeft(2, '0')}';
  }
}
