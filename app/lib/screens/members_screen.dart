import 'package:flutter/material.dart';

import '../services/api_service.dart';
import '../services/connection_service.dart';
import '../services/members_service.dart';
import '../theme/pb_theme.dart';
import '../widgets/members_panel.dart';
import '../widgets/pb_phone.dart';

/// 我的 › 用户管理: the users of the backup server this phone uses.
class MembersScreen extends StatefulWidget {
  const MembersScreen({super.key, this.nodeId, this.service, this.api});

  /// For tests; by default the selected backup server and the saved
  /// registry.
  final String? nodeId;
  final MembersService? service;

  /// The backup server, told of changes; by default the saved one.
  final ApiService? api;

  @override
  State<MembersScreen> createState() => _MembersScreenState();
}

class _MembersScreenState extends State<MembersScreen> {
  String? _nodeId;
  MembersService? _service;
  ApiService? _api;

  @override
  void initState() {
    super.initState();
    _resolve();
  }

  Future<void> _resolve() async {
    final conn = ConnectionService();
    final nodeId = widget.nodeId ?? await conn.getInstanceId();
    _api = widget.api;
    if (_api == null && widget.service == null) {
      final url = await conn.getSavedServer();
      if (url != null && url.isNotEmpty) {
        _api = ApiService(url, deviceId: await conn.getDeviceId());
      }
    }
    final service = widget.service ??
        MembersService(registryUrl: await conn.getRegistryUrl());
    if (mounted) {
      setState(() {
        _nodeId = nodeId;
        _service = service;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final service = _service;
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: const Text('用户管理'),
        backgroundColor: PbColors.bg,
      ),
      body: service == null
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 32),
              children: [
                PbSurfaceCard(
                  child: MembersPanel(
                    nodeId: _nodeId,
                    service: service,
                    // The node takes the change at once, not at its next look.
                    onChanged: (_) => _api?.syncNodeUsers().ignore(),
                  ),
                ),
              ],
            ),
    );
  }
}
