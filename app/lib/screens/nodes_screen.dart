import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/material.dart';
import '../apps/apps_screen.dart';
import 'members_screen.dart';
import 'logs_screen.dart';
import '../projects/phone_hosts_screen.dart';
import '../projects/project_models.dart';
import '../projects/projects_client.dart';
import '../services/p2p_transport.dart';
import '../services/connection_service.dart';
import '../services/ios_background_upload_service.dart';
import '../services/registry_service.dart';
import '../services/shared_photos_pref.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_glyph.dart';
import '../widgets/pb_phone.dart';
import '../widgets/phone_data_sync_section.dart';

bool nodesCanEnableAutoBackup({required bool hasServer}) => hasServer;

bool nodesCanBackupTo(RegistryNode node) {
  final platform = node.platform.toLowerCase();
  return node.nodeType == 'server' &&
      node.hasIP &&
      node.backupEnabled &&
      (platform == 'darwin' || platform == 'windows' || platform == 'linux');
}

bool nodesShowTerminalAction() => false;

List<RegistryNode> nodesVisibleNodes(
  List<RegistryNode> nodes, {
  required String? currentNodeId,
}) {
  final currentId = currentNodeId ?? '';
  final visible = nodes
      .where((node) => nodesCanBackupTo(node) || node.nodeId == currentId)
      .toList();

  visible.sort((a, b) {
    final aCurrent = currentId.isNotEmpty && a.nodeId == currentId;
    final bCurrent = currentId.isNotEmpty && b.nodeId == currentId;
    if (aCurrent != bCurrent) return aCurrent ? -1 : 1;
    final aBackup = nodesCanBackupTo(a);
    final bBackup = nodesCanBackupTo(b);
    if (aBackup != bBackup) return aBackup ? -1 : 1;
    final aSeen = a.lastSeen ?? DateTime.fromMillisecondsSinceEpoch(0);
    final bSeen = b.lastSeen ?? DateTime.fromMillisecondsSinceEpoch(0);
    return bSeen.compareTo(aSeen);
  });
  return visible;
}

bool nodesIsOnline(RegistryNode node, {required String? currentNodeId}) {
  if (currentNodeId != null &&
      currentNodeId.isNotEmpty &&
      node.nodeId == currentNodeId) {
    return true;
  }
  return node.isOnline;
}

String nodesAutoBackupSubtitle({
  required bool enabled,
  required bool hasServer,
}) {
  if (!hasServer) return '请先选择备份服务器';
  if (enabled) return '已开启，连接到服务器后会自动开始';
  return '已关闭';
}

class NodesScreen extends StatefulWidget {
  const NodesScreen({super.key});

  @override
  State<NodesScreen> createState() => _NodesScreenState();
}

class _NodesScreenState extends State<NodesScreen> {
  List<RegistryNode> _nodes = [];
  bool _loading = true;
  String? _error;
  String? _selectedServerIP;
  String? _currentNodeId;
  String _registryUrl = ConnectionService.defaultRegistryUrl;
  bool _autoBackupEnabled = false;
  String _appVersion = '';

  /// 「在时间线显示共享给我的照片」, on unless turned off.
  bool _includeShared = true;

  @override
  void initState() {
    super.initState();
    _load();
    _loadAppVersion();
    SharedPhotosPref.load().then((on) {
      if (mounted) setState(() => _includeShared = on);
    });
  }

  Future<void> _loadAppVersion() async {
    final v = await IosBackgroundUploadService().appVersion();
    if (mounted && v.isNotEmpty) setState(() => _appVersion = v);
  }

  Future<void> _load() async {
    unawaited(_loadMesh());
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final conn = ConnectionService();
      final registryUrl = await conn.getRegistryUrl();
      final svc = RegistryService(baseUrl: registryUrl);
      final currentNodeId = await conn.getOrCreateNodeId();
      await svc.heartbeat(currentNodeId);
      final nodes = await svc.getNodes();
      final selectedIP = await conn.getPairedServerIP();
      final autoBackupEnabled = await conn.isBackupEnabled();
      if (mounted) {
        setState(() {
          _registryUrl = registryUrl;
          _nodes = nodes;
          _selectedServerIP = selectedIP;
          _currentNodeId = currentNodeId;
          _autoBackupEnabled = autoBackupEnabled;
          _loading = false;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = '加载失败: $e';
          _loading = false;
        });
      }
    }
  }

  Future<void> _toggleAutoBackup(bool enabled) async {
    if (enabled && !nodesCanEnableAutoBackup(hasServer: _hasSelectedServer)) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('请先选择备份服务器'),
          duration: Duration(seconds: 2),
        ),
      );
      return;
    }

    final conn = ConnectionService();
    await conn.setBackupEnabled(enabled);
    ConnectionService.serverChanged.value++;
    if (mounted) setState(() => _autoBackupEnabled = enabled);
  }

  Future<void> _selectAsBackupServer(RegistryNode node) async {
    final conn = ConnectionService();
    await conn.saveSelectedServer(
      instanceId: node.nodeId,
      serverIP: node.nodeAddress,
      servicePort: node.servicePort,
      notify: false,
    );
    await conn.setBackupEnabled(true);
    ConnectionService.serverChanged.value++;
    if (mounted) {
      setState(() {
        _selectedServerIP = node.nodeAddress;
        _autoBackupEnabled = true;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('已连接备份服务器：${_nodeTitle(node)}，自动备份已开启'),
          duration: const Duration(seconds: 2),
        ),
      );
    }
  }

  RegistryNode? get _selectedServer {
    for (final node in _visibleNodes) {
      if (nodesCanBackupTo(node) && node.nodeAddress == _selectedServerIP) {
        return node;
      }
    }
    return null;
  }

  bool get _hasSelectedServer =>
      _selectedServerIP != null && _selectedServerIP!.isNotEmpty;

  List<RegistryNode> get _visibleNodes =>
      nodesVisibleNodes(_nodes, currentNodeId: _currentNodeId);

  int get _onlineCount => _visibleNodes
      .where((node) => nodesIsOnline(node, currentNodeId: _currentNodeId))
      .length;

  String _shortId(String id) => id.length <= 8 ? id : id.substring(0, 8);

  String _nodeTitle(RegistryNode node) {
    if (node.nodeName.isNotEmpty) return node.nodeName;
    return _shortId(node.nodeId);
  }

  String _relTime(DateTime? t) {
    if (t == null) return '从未在线';
    final s = DateTime.now().difference(t).inSeconds;
    if (s < 60) return '刚刚在线';
    if (s < 3600) return '${s ~/ 60}分钟前在线';
    if (s < 86400) return '${s ~/ 3600}小时前在线';
    return '${s ~/ 86400}天前在线';
  }

  String _nodeRelativeTime(RegistryNode node) {
    if (_currentNodeId != null &&
        _currentNodeId!.isNotEmpty &&
        node.nodeId == _currentNodeId) {
      return '在线';
    }
    return _relTime(node.lastSeen);
  }

  String _platformLabel(String p) {
    switch (p.toLowerCase()) {
      case 'windows':
        return 'Windows';
      case 'darwin':
        return 'macOS';
      case 'linux':
        return 'Linux';
      case 'android':
        return 'Android';
      case 'ios':
        return 'iOS';
      default:
        return p.isEmpty ? '未知设备' : p;
    }
  }

  bool _isServer(RegistryNode node) => node.nodeType == 'server';

  IconData _platformIcon(RegistryNode node) {
    if (_isServer(node)) return Icons.dns_rounded;
    switch (node.platform.toLowerCase()) {
      case 'ios':
      case 'android':
        return Icons.phone_iphone_rounded;
      case 'windows':
      case 'darwin':
      case 'linux':
        return Icons.computer_rounded;
      default:
        return Icons.devices_other_rounded;
    }
  }

  /// 主机互联's hosts, read through the paired node; null until read, or
  /// when the node is too old or unreachable (the count then falls back to
  /// the registry's backup servers).
  List<ProjectHost>? _meshHosts;

  Future<void> _loadMesh() async {
    try {
      final api = await pairedProjectsApi();
      if (api == null) return;
      final hosts = await api.hosts();
      if (mounted) setState(() => _meshHosts = hosts);
    } catch (_) {
      // Keep what was read last.
    }
  }

  String _nodesSubtitle() {
    final hosts = _meshHosts;
    if (hosts != null && hosts.isNotEmpty) {
      final on = hosts.where((h) => h.online).length;
      return '主机互联 ${hosts.length} 台，$on 台在线';
    }
    return '${_visibleNodes.length} 台，$_onlineCount 台在线';
  }

  Future<void> _openNodes() async {
    await Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => NodesListScreen(
        initial: _meshHosts,
        backupTargets: _backupTargets,
      ),
    ));
    if (mounted) unawaited(_loadMesh());
  }

  /// 手机备份到, on the 节点 page: the registry's servers that take the
  /// phone's backup; picking one here keeps it 我的's business.
  Widget _backupTargets(BuildContext context, VoidCallback changed) {
    final nodes = _visibleNodes;
    if (nodes.isEmpty) {
      return const Padding(
        padding: EdgeInsets.all(24),
        child: Center(
          child: Text('没有能接手机备份的服务器', style: TextStyle(color: PbColors.text2)),
        ),
      );
    }
    return Column(
      children: [
        for (var i = 0; i < nodes.length; i++) ...[
          _NodeRow(
            node: nodes[i],
            title: _nodeTitle(nodes[i]),
            platform: _platformLabel(nodes[i].platform),
            relativeTime: _nodeRelativeTime(nodes[i]),
            icon: _platformIcon(nodes[i]),
            online: nodesIsOnline(nodes[i], currentNodeId: _currentNodeId),
            isServer: _isServer(nodes[i]),
            backupCapable: nodesCanBackupTo(nodes[i]),
            selected: nodesCanBackupTo(nodes[i]) &&
                nodes[i].nodeAddress == _selectedServerIP,
            canSelect: nodesCanBackupTo(nodes[i]),
            onSelect: () async {
              await _selectAsBackupServer(nodes[i]);
              changed();
            },
          ),
          if (i != nodes.length - 1) const PbRowDivider(),
        ],
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    final visibleNodes = _visibleNodes;
    final selected = _selectedServer;
    final transport = transportLabel(p2pActive: P2pTransport.instance.isActive);
    return Scaffold(
      body: SafeArea(
        bottom: false,
        child: _loading
            ? const Center(child: CircularProgressIndicator())
            : _error != null
                ? _ErrorState(message: _error!, onRetry: _load)
                : RefreshIndicator(
                    onRefresh: _load,
                    child: CustomScrollView(
                      slivers: [
                        SliverToBoxAdapter(
                          child: PbPhoneHeader(
                            title: '我的',
                            actions: [
                              PbCircleButton(
                                icon: const Icon(Icons.refresh_rounded),
                                onTap: _load,
                              ),
                            ],
                          ),
                        ),
                        SliverToBoxAdapter(
                          child: _ConnectionCard(
                            nodeCount: visibleNodes.length,
                            onlineCount: _onlineCount,
                            selectedServer: selected == null
                                ? '未选择备份服务器'
                                : _nodeTitle(selected),
                            hasServer: selected != null,
                            online: selected != null &&
                                nodesIsOnline(selected,
                                    currentNodeId: _currentNodeId),
                            transport: transport,
                            transportHost: selected == null
                                ? ''
                                : Uri.tryParse(selected.baseUrl)?.host ?? '',
                            nodePlatform: selected == null
                                ? ''
                                : _platformLabel(selected.platform),
                            nodeSeen: selected == null
                                ? ''
                                : _nodeRelativeTime(selected),
                          ),
                        ),
                        SliverToBoxAdapter(
                          child: _Section(
                            title: '配置',
                            child: Column(
                              children: [
                                PbSettingRow(
                                  icon: Icons.backup_rounded,
                                  title: '备份服务器',
                                  subtitle:
                                      selected == null ? '在「节点」里选一台' : null,
                                  subtitleWidget: selected == null
                                      ? null
                                      : Text.rich(
                                          TextSpan(
                                            text: '$transport · ',
                                            children: [
                                              TextSpan(
                                                text: selected.baseUrl,
                                                style: pbPhoneMono(size: 11.5),
                                              ),
                                            ],
                                          ),
                                          maxLines: 1,
                                          overflow: TextOverflow.ellipsis,
                                          style: PbSettingRow.subtitleStyle,
                                        ),
                                  trailing: selected == null
                                      ? null
                                      : const Padding(
                                          padding: EdgeInsets.only(right: 6),
                                          child: Icon(
                                            Icons.check_circle_rounded,
                                            color: PbColors.green,
                                            size: 20,
                                          ),
                                        ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  icon: Icons.cloud_sync_rounded,
                                  title: '自动备份',
                                  subtitle: nodesAutoBackupSubtitle(
                                    enabled: _autoBackupEnabled,
                                    hasServer: _hasSelectedServer,
                                  ),
                                  trailing: Switch.adaptive(
                                    value: _autoBackupEnabled,
                                    onChanged: _hasSelectedServer
                                        ? _toggleAutoBackup
                                        : null,
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  icon: Icons.hub_rounded,
                                  title: '注册中心',
                                  subtitleWidget: Text(
                                    _registryUrl,
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: pbPhoneMono(
                                        size: 11.5, height: 17 / 11.5),
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  key: const ValueKey('me-nodes'),
                                  icon: Icons.devices_rounded,
                                  title: '节点',
                                  subtitle: _nodesSubtitle(),
                                  trailing: const PbChevron(),
                                  onTap: _openNodes,
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  key: const ValueKey('me-members'),
                                  icon: Icons.group_rounded,
                                  title: '用户管理',
                                  subtitle: '邀请其他用户一起备份到这台电脑',
                                  trailing: const PbChevron(),
                                  onTap: () => Navigator.of(context).push(
                                    MaterialPageRoute(
                                      builder: (_) => const MembersScreen(),
                                    ),
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  key: const ValueKey('me-include-shared'),
                                  icon: Icons.photo_library_outlined,
                                  title: '显示共享给我的照片',
                                  subtitle: '别人共享给你的相册里的照片，按日期混进时间线',
                                  trailing: Switch.adaptive(
                                    value: _includeShared,
                                    onChanged: (on) {
                                      setState(() => _includeShared = on);
                                      SharedPhotosPref.save(on);
                                    },
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  key: const ValueKey('me-hosts'),
                                  icon: Icons.computer_outlined,
                                  title: '电脑',
                                  subtitle: '各台电脑的 Claude 账号和剩余限额',
                                  trailing: const PbChevron(),
                                  onTap: () => Navigator.of(context).push(
                                    MaterialPageRoute(
                                      builder: (_) => const PhoneHostsScreen(),
                                    ),
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  icon: Icons.widgets_rounded,
                                  title: '应用',
                                  subtitle: 'tab 页里的小应用和它们的权限',
                                  trailing: const PbChevron(),
                                  onTap: () => Navigator.of(context).push(
                                    MaterialPageRoute(
                                      builder: (_) => const AppsScreen(),
                                    ),
                                  ),
                                ),
                                const PbRowDivider(),
                                PbSettingRow(
                                  icon: Icons.article_rounded,
                                  title: '运行日志',
                                  subtitle: '备份过程与错误记录，可复制',
                                  trailing: const PbChevron(),
                                  onTap: () => Navigator.of(context).push(
                                    MaterialPageRoute(
                                      builder: (_) => const LogsScreen(),
                                    ),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                        SliverToBoxAdapter(
                          child: _Section(
                            title: '日历和通讯录',
                            footnote:
                                phoneDataSyncFootnote(ios: Platform.isIOS),
                            child: const PhoneDataSyncSection(),
                          ),
                        ),
                        if (_appVersion.isNotEmpty)
                          SliverToBoxAdapter(
                            child: Padding(
                              padding: const EdgeInsets.only(top: 4),
                              child: Text(
                                '版本 $_appVersion',
                                textAlign: TextAlign.center,
                                style: pbPhoneMono(
                                  size: 11.5,
                                  height: 16 / 11.5,
                                  color: PbColors.text3,
                                ),
                              ),
                            ),
                          ),
                        const SliverToBoxAdapter(child: SizedBox(height: 118)),
                      ],
                    ),
                  ),
      ),
    );
  }
}

/// The connection card of the PhoneMe board: the app and the node it backs
/// up to, then this phone → 中转/直连 → the node. Amber-edged and glowing
/// while the node is online, coral when it is not, plain before a node is
/// chosen.
class _ConnectionCard extends StatelessWidget {
  final int nodeCount;
  final int onlineCount;
  final String selectedServer;
  final bool hasServer;
  final bool online;
  final String transport;
  final String transportHost;
  final String nodePlatform;
  final String nodeSeen;

  const _ConnectionCard({
    required this.nodeCount,
    required this.onlineCount,
    required this.selectedServer,
    required this.hasServer,
    required this.online,
    required this.transport,
    required this.transportHost,
    required this.nodePlatform,
    required this.nodeSeen,
  });

  @override
  Widget build(BuildContext context) {
    final radius = BorderRadius.circular(26);
    final link = online
        ? PbColors.amber.withValues(alpha: 0.55)
        : PbColors.coral.withValues(alpha: 0.45);
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 10, 16, 0),
      child: Container(
        decoration: BoxDecoration(
          color: PbColors.surface,
          borderRadius: radius,
          border: Border.all(
            color: !hasServer
                ? PbColors.hairline
                : online
                    ? PbColors.amberTintBorder
                    : PbColors.coralBorder,
          ),
        ),
        child: DecoratedBox(
          // radial-gradient(120% 130% at 100% 100%): amber from the
          // bottom-right corner, under the node.
          decoration: BoxDecoration(
            borderRadius: radius,
            gradient: hasServer && online
                ? RadialGradient(
                    center: Alignment.bottomRight,
                    radius: 1.3,
                    colors: [
                      PbColors.amber.withValues(alpha: 0.20),
                      PbColors.amber.withValues(alpha: 0),
                    ],
                    stops: const [0, 0.6],
                  )
                : null,
          ),
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Row(
                  children: [
                    Container(
                      width: 48,
                      height: 48,
                      decoration: BoxDecoration(
                        color: PbColors.amber,
                        borderRadius: BorderRadius.circular(16),
                      ),
                      alignment: Alignment.center,
                      child: const PbGlyph(PbGlyphShape.app,
                          size: 26, color: PbColors.onAmber, strokeWidth: 1.9),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          const Text(
                            '任我存',
                            style: TextStyle(
                              color: PbColors.text,
                              fontSize: 20,
                              height: 26 / 20,
                              fontWeight: FontWeight.w700,
                            ),
                          ),
                          const SizedBox(height: 2),
                          Text(
                            selectedServer,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: hasServer
                                ? pbPhoneMono(height: 18 / 12)
                                : const TextStyle(
                                    color: PbColors.text2,
                                    fontSize: 13,
                                    height: 18 / 13,
                                  ),
                          ),
                        ],
                      ),
                    ),
                    if (hasServer) ...[
                      const SizedBox(width: 8),
                      online
                          ? const PbChip(
                              label: '已连接',
                              color: PbColors.amber,
                              dot: true,
                              glow: true,
                              height: 26,
                            )
                          : const PbChip(
                              label: '离线',
                              color: PbColors.coral,
                              dot: true,
                              height: 26,
                            ),
                    ],
                  ],
                ),
                const SizedBox(height: 18),
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    _FlowStop(
                      width: 84,
                      icon: const PbGlyph(PbGlyphShape.phone,
                          size: 20, color: PbColors.text),
                      label: '这台手机',
                      detail: '$nodeCount 台设备 · $onlineCount 在线',
                    ),
                    if (hasServer) ...[
                      Expanded(child: _DashedLink(color: link)),
                      _FlowStop(
                        width: 108,
                        icon: const PbGlyph(PbGlyphShape.relay,
                            size: 20, color: PbColors.text),
                        label: transport,
                        detail: transportHost,
                        monoDetail: true,
                      ),
                      Expanded(child: _DashedLink(color: link)),
                      _FlowStop(
                        width: 84,
                        icon: PbGlyph(
                          online ? PbGlyphShape.home : PbGlyphShape.homeHollow,
                          size: 22,
                          color: online ? PbColors.amber : PbColors.coral,
                        ),
                        iconBackground: online
                            ? PbColors.amber.withValues(alpha: 0.16)
                            : PbColors.coral.withValues(alpha: 0.12),
                        iconGlow: online,
                        label: nodePlatform,
                        detail: nodeSeen,
                      ),
                    ],
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A stop on the card's phone → relay → node line.
class _FlowStop extends StatelessWidget {
  final double width;
  final Widget icon;
  final Color? iconBackground;
  final bool iconGlow;
  final String label;
  final String detail;
  final bool monoDetail;

  const _FlowStop({
    required this.width,
    required this.icon,
    this.iconBackground,
    this.iconGlow = false,
    required this.label,
    required this.detail,
    this.monoDetail = false,
  });

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: width,
      child: Column(
        children: [
          Container(
            width: 44,
            height: 44,
            decoration: BoxDecoration(
              color: iconBackground ?? PbColors.surface2,
              shape: BoxShape.circle,
              border: iconBackground == null
                  ? Border.all(color: const Color(0x1AFFFFFF)) // white 10%
                  : null,
              boxShadow: iconGlow
                  ? [
                      BoxShadow(
                        color: PbColors.amber.withValues(alpha: 0.45),
                        blurRadius: 22,
                      ),
                    ]
                  : null,
            ),
            alignment: Alignment.center,
            child: icon,
          ),
          const SizedBox(height: 6),
          Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
              color: PbColors.text,
              fontSize: 12,
              height: 17 / 12,
              fontWeight: FontWeight.w600,
            ),
          ),
          const SizedBox(height: 2),
          Text(
            detail,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            textAlign: TextAlign.center,
            style: monoDetail
                ? pbPhoneMono(size: 10, height: 15 / 10, color: PbColors.text4)
                : const TextStyle(
                    color: PbColors.text4,
                    fontSize: 10.5,
                    height: 15 / 10.5,
                  ),
          ),
        ],
      ),
    );
  }
}

/// The dashed line between two stops, level with their icons' centres.
class _DashedLink extends StatelessWidget {
  final Color color;

  const _DashedLink({required this.color});

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(top: 21),
      child: CustomPaint(
        size: const Size.fromHeight(2),
        painter: _DashPainter(color),
      ),
    );
  }
}

class _DashPainter extends CustomPainter {
  final Color color;

  const _DashPainter(this.color);

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()
      ..color = color
      ..strokeWidth = 2;
    const dash = 6.0, gap = 4.0;
    for (var x = 0.0; x < size.width; x += dash + gap) {
      final end = (x + dash).clamp(0.0, size.width);
      canvas.drawLine(Offset(x, 1), Offset(end, 1), paint);
    }
  }

  @override
  bool shouldRepaint(_DashPainter old) => old.color != color;
}

class _Section extends StatelessWidget {
  final String title;
  final Widget child;
  final String? footnote;

  const _Section({
    required this.title,
    required this.child,
    this.footnote,
  });

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 20, 16, 0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 0, 4, 8),
            child: Text(
              title,
              style: const TextStyle(
                color: PbColors.text2,
                fontSize: 13,
                height: 18 / 13,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
          PbSurfaceCard(child: child),
          if (footnote != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 8, 4, 0),
              child: Text(
                footnote!,
                style: const TextStyle(
                  color: PbColors.text3,
                  fontSize: 12,
                  height: 17 / 12,
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _NodeRow extends StatelessWidget {
  final RegistryNode node;
  final String title;
  final String platform;
  final String relativeTime;
  final IconData icon;
  final bool online;
  final bool isServer;
  final bool backupCapable;
  final bool selected;
  final bool canSelect;
  final VoidCallback onSelect;

  const _NodeRow({
    required this.node,
    required this.title,
    required this.platform,
    required this.relativeTime,
    required this.icon,
    required this.online,
    required this.isServer,
    required this.backupCapable,
    required this.selected,
    required this.canSelect,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    return InkWell(
      onTap: canSelect ? onSelect : null,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
        child: Row(
          children: [
            Stack(
              clipBehavior: Clip.none,
              children: [
                PbIconSquare(
                  icon: icon,
                  color: isServer ? PbColors.amber : PbColors.text2,
                ),
                Positioned(
                  right: -2,
                  bottom: -2,
                  child: Container(
                    width: 11,
                    height: 11,
                    decoration: BoxDecoration(
                      color: online ? PbColors.green : PbColors.text3,
                      shape: BoxShape.circle,
                      border: Border.all(color: PbColors.surface, width: 2),
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Flexible(
                        child: Text(
                          title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            color: PbColors.text,
                            fontSize: 15,
                            height: 21 / 15,
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                      ),
                      if (selected) ...[
                        const SizedBox(width: 6),
                        const Icon(
                          Icons.check_circle_rounded,
                          color: PbColors.green,
                          size: 18,
                        ),
                      ],
                      if (backupCapable) ...[
                        const SizedBox(width: 6),
                        const PbChip(
                          label: '可备份',
                          color: PbColors.amber,
                          height: 20,
                        ),
                      ],
                    ],
                  ),
                  const SizedBox(height: 1),
                  Text(
                    '$platform · $relativeTime',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: PbSettingRow.subtitleStyle,
                  ),
                  if (node.hasIP) ...[
                    const SizedBox(height: 2),
                    Text(
                      node.baseUrl,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: pbPhoneMono(
                          size: 11.5, height: 16 / 11.5, color: PbColors.text3),
                    ),
                  ],
                ],
              ),
            ),
            if (isServer && node.hasIP) ...[
              const SizedBox(width: 8),
              FilledButton.tonal(
                onPressed: onSelect,
                style: FilledButton.styleFrom(
                  backgroundColor:
                      selected ? PbColors.amberTint : PbColors.surface2,
                  foregroundColor: selected ? PbColors.amber : PbColors.text,
                  padding: const EdgeInsets.symmetric(horizontal: 14),
                  minimumSize: const Size(0, 36),
                  shape: const StadiumBorder(),
                  // A button's text style replaces the theme's rather than
                  // merging with it, so it names the phone font itself.
                  textStyle: const TextStyle(
                      fontFamily: PbFonts.phoneText,
                      fontFamilyFallback: PbFonts.fallback,
                      fontSize: 13,
                      fontWeight: FontWeight.w600),
                ),
                child: Text(selected ? '已连接' : '连接'),
              ),
              if (nodesShowTerminalAction())
                IconButton(
                  onPressed: null,
                  icon: const Icon(Icons.terminal_rounded),
                  color: PbColors.amber,
                  tooltip: '终端',
                ),
            ],
          ],
        ),
      ),
    );
  }
}

class _ErrorState extends StatelessWidget {
  final String message;
  final VoidCallback onRetry;

  const _ErrorState({required this.message, required this.onRetry});

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Icon(
              Icons.warning_amber_rounded,
              size: 44,
              color: PbColors.coral,
            ),
            const SizedBox(height: 12),
            Text(
              message,
              textAlign: TextAlign.center,
              style: const TextStyle(color: PbColors.coral),
            ),
            const SizedBox(height: 16),
            FilledButton(onPressed: onRetry, child: const Text('重试')),
          ],
        ),
      ),
    );
  }
}

/// 我的 › 节点: every host on 主机互联 (主节点 and 子节点, online or not), then
/// the servers the phone can back up to, to pick one.
class NodesListScreen extends StatefulWidget {
  const NodesListScreen({
    super.key,
    this.api,
    this.initial,
    required this.backupTargets,
  });

  /// Null: the paired node.
  final ProjectsApi? api;

  /// What 我的 read already, shown until this page's own read is back.
  final List<ProjectHost>? initial;

  /// 手机备份到's rows; [changed] redraws this page after a pick.
  final Widget Function(BuildContext context, VoidCallback changed)
      backupTargets;

  @override
  State<NodesListScreen> createState() => _NodesListScreenState();
}

class _NodesListScreenState extends State<NodesListScreen> {
  List<ProjectHost>? _hosts;
  String? _error;
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _hosts = widget.initial;
    unawaited(_load());
  }

  Future<void> _load() async {
    setState(() => _loading = true);
    try {
      final api = widget.api ?? await pairedProjectsApi();
      if (api == null) {
        if (mounted) setState(() => _error = '还没有连上电脑');
        return;
      }
      final hosts = await api.hosts();
      if (mounted) {
        setState(() {
          _hosts = hosts;
          _error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => _error = '读不到主机互联：$e');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final hosts = [...?_hosts]..sort((a, b) {
        // 主节点 first, then the online ones, then by name.
        if (a.isPrimary != b.isPrimary) return a.isPrimary ? -1 : 1;
        if (a.online != b.online) return a.online ? -1 : 1;
        return a.name.compareTo(b.name);
      });
    final on = hosts.where((h) => h.online).length;
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: const Text('节点'),
        actions: [
          IconButton(
            tooltip: '刷新',
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh_rounded),
          ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          physics: const AlwaysScrollableScrollPhysics(),
          padding: const EdgeInsets.only(bottom: 40),
          children: [
            _Section(
              title:
                  hosts.isEmpty ? '主机互联' : '主机互联 · ${hosts.length} 台，$on 台在线',
              footnote: '主节点放主要备份、数据库和解析；子节点放二级备份，也可以跑任务。',
              child: hosts.isEmpty
                  ? Padding(
                      padding: const EdgeInsets.all(24),
                      child: Center(
                        child: _loading
                            ? const SizedBox(
                                width: 20,
                                height: 20,
                                child:
                                    CircularProgressIndicator(strokeWidth: 2.5))
                            : Text(_error ?? '主机互联里还没有主机',
                                key: const ValueKey('mesh-hosts-empty'),
                                textAlign: TextAlign.center,
                                style: const TextStyle(color: PbColors.text2)),
                      ),
                    )
                  : Column(
                      children: [
                        for (var i = 0; i < hosts.length; i++) ...[
                          _MeshHostRow(host: hosts[i]),
                          if (i != hosts.length - 1) const PbRowDivider(),
                        ],
                      ],
                    ),
            ),
            _Section(
              title: '手机备份到',
              footnote: '点选一台服务器，手机的照片和录音就备份到它。',
              child: widget.backupTargets(context, () => setState(() {})),
            ),
          ],
        ),
      ),
    );
  }
}

class _MeshHostRow extends StatelessWidget {
  const _MeshHostRow({required this.host});

  final ProjectHost host;

  @override
  Widget build(BuildContext context) {
    final role = host.isPrimary ? '主节点 · 主要备份' : '子节点 · 二级备份';
    return Padding(
      key: ValueKey('mesh-host-${host.name}'),
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
      child: Row(
        children: [
          Icon(host.isPrimary ? Icons.dns_rounded : Icons.computer_rounded,
              size: 22, color: PbColors.text2),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(host.name,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 15,
                        fontWeight: FontWeight.w600)),
                const SizedBox(height: 3),
                Text(host.self ? '$role · 手机连的就是它' : role,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style:
                        const TextStyle(color: PbColors.text3, fontSize: 12.5)),
              ],
            ),
          ),
          const SizedBox(width: 8),
          Container(
            width: 8,
            height: 8,
            decoration: BoxDecoration(
              color: host.online ? PbColors.green : PbColors.text3,
              shape: BoxShape.circle,
            ),
          ),
          const SizedBox(width: 6),
          Text(host.online ? '在线' : '离线',
              style: TextStyle(
                  color: host.online ? PbColors.green : PbColors.text3,
                  fontSize: 12.5)),
        ],
      ),
    );
  }
}
