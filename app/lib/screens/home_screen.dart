import 'dart:async';
import 'dart:io' show Platform;
import 'dart:ui';
import 'package:cached_network_image/cached_network_image.dart';
import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:intl/intl.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:video_player/video_player.dart';
import '../models/local_album.dart';
import '../models/photo.dart';
import '../models/timeline_photo.dart';
import '../services/api_service.dart';
import '../services/photo_selection.dart';
import '../services/burst_index.dart';
import '../services/document_index.dart';
import '../services/document_protector.dart';
import '../services/remote_bursts.dart';
import '../services/thumb_cache.dart';
import '../services/shared_photos_pref.dart';
import '../services/timeline_pager.dart';
import '../services/node_credentials.dart';
import 'albums_screen.dart';
import 'main_screen.dart';
import '../widgets/album_sharing.dart';
import '../widgets/pb_phone.dart';
import '../widgets/backup_issue_views.dart';
import '../widgets/live_photo_view.dart';
import '../services/app_logger.dart';
import '../services/ios_background_upload_service.dart';
import '../services/p2p_transport.dart';
import 'package:flutter_foreground_task/flutter_foreground_task.dart';
import '../services/backup_issue_store.dart';
import '../services/backup_service.dart';
import '../services/connection_service.dart';
import '../services/foreground_backup_service.dart';
import '../services/auth_service.dart';
import '../services/registry_service.dart';
import '../services/current_node.dart';
import '../services/phone_sync_service.dart';
import '../services/relay_cert_status.dart';
import '../services/storage_health_status.dart';
import '../widgets/relay_cert_banner.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_glyph.dart';
import 'nodes_screen.dart' show nodesAutoBackupSubtitle;

bool homeBackupControlVisible({required String? serverUrl}) {
  return serverUrl != null && serverUrl.isNotEmpty;
}

String? homeConnectionNotice({required bool isIosRelay}) {
  return null;
}

const double homeLibraryTitleFontSize = 30;
const double homeLibraryDateFontSize = 17;
const double homeCollectionsTitleFontSize = 36;
const double homeCollectionsSectionFontSize = 26;
const double homeCollectionsCardWidth = 108;
const double homeCollectionsCardHeight = 118;
const double homeCollectionsCircleButtonSize = 46;

bool homeLibraryHeaderImmersive({required double scrollOffset}) {
  return scrollOffset > 48;
}

/// Room a node warning (relay certificate or 移动硬盘) takes under the
/// library header: two lines of the phone's dark [RelayCertBanner] and the
/// gap above it.
const double homeRelayCertBannerExtent = 60;

/// Where the scrolling content (the backup status card, then the photo
/// grid) starts: below the status bar and the library header, with its
/// search field and a node warning (relay certificate or 移动硬盘) when they
/// show.
double homeLibraryHeaderExtent({
  required double topPadding,
  required bool searchActive,
  required bool relayWarning,
}) =>
    topPadding +
    (searchActive ? 118 : 62) +
    (relayWarning ? homeRelayCertBannerExtent : 0);

/// How far down the scroll view the floating date range used to reckon the
/// grid's first row starts: an older estimate of the header (18 pt more than
/// [homeLibraryHeaderExtent]), plus a node warning (relay certificate or
/// 移动硬盘) when it shows, which pushes the grid down by
/// [homeRelayCertBannerExtent]. The day-sectioned grid now measures where its
/// lines start instead (_updateDateRange).
double homeDateRangeTopPad({
  required double topPadding,
  required bool searchActive,
  required bool relayWarning,
}) =>
    topPadding +
    (searchActive ? 136 : 80) +
    (relayWarning ? homeRelayCertBannerExtent : 0);

bool homeShouldRefreshLocalPhotosOnResume({
  required AppLifecycleState state,
}) {
  return state == AppLifecycleState.resumed;
}

/// Whether backgrounding should hand the backlog to the iOS native background
/// session.
///
/// Only a P2P run needs this: it uploads over the in-app loopback proxy, which
/// iOS suspends with the isolate the moment we leave the foreground, so it only
/// advances one burst per app open and must be handed over to the native
/// session (on the relay). A relay or LAN-direct run already feeds the native
/// background queue itself and keeps going while locked — nothing to hand off.
bool homeShouldHandOffToBackgroundQueue({
  required AppLifecycleState state,
  required bool backupEnabled,
  required String? serverUrl,
}) {
  if (state != AppLifecycleState.paused) return false;
  if (!backupEnabled) return false;
  final url = serverUrl?.toLowerCase() ?? '';
  if (url.isEmpty) return false;
  // Every foreground-only transport must hand over: the P2P loopback dies with
  // the isolate, and a LAN address is unreachable from the background session's
  // system daemon. Both get handed to the native queue on the https relay. A
  // run already on the relay feeds that queue itself — nothing to do.
  return !url.startsWith('https://');
}

bool homeShouldStartBackupAfterServerChange({
  required bool backupEnabled,
  required bool serverOnline,
  required bool isAnyBackupRunning,
  required String? serverUrl,
}) {
  return backupEnabled &&
      serverOnline &&
      !isAnyBackupRunning &&
      serverUrl != null &&
      serverUrl.isNotEmpty;
}

/// Whether a backup run may start now, given the node's last word on its
/// drive (移动硬盘状态提醒). The Android task runs in its own isolate and
/// cannot see NodeStorageWatch, so this gate is what keeps it from starting.
bool homeMayStartBackup({required String? nodeStorageState}) =>
    !storageBlocks(nodeStorageState);

/// Whether a heartbeat's status check should restart backup: the drive
/// blocked before the check and does not now, and a start is otherwise due.
bool homeShouldResumeAfterStorageCheck({
  required bool wasBlocked,
  required String? nodeStorageState,
  required bool backupEnabled,
  required bool serverOnline,
  required bool isAnyBackupRunning,
  required String? serverUrl,
}) =>
    wasBlocked &&
    !storageBlocks(nodeStorageState) &&
    homeShouldStartBackupAfterServerChange(
      backupEnabled: backupEnabled,
      serverOnline: serverOnline,
      isAnyBackupRunning: isAnyBackupRunning,
      serverUrl: serverUrl,
    );

void _homeBackupDebug(String message) {
  appLog('home', message);
  assert(() {
    debugPrint('[backup-home] $message');
    return true;
  }());
}

enum PhotoTimelineSortOrder { newestFirst, oldestFirst, largestFirst }

class LocalAlbumSummary {
  final String id;
  final String name;
  final int count;

  const LocalAlbumSummary({
    required this.id,
    required this.name,
    required this.count,
  });
}

class LocalAlbumPickerEntry {
  final String id;
  final String title;
  final String subtitle;

  const LocalAlbumPickerEntry({
    required this.id,
    required this.title,
    required this.subtitle,
  });
}

class LocalCollectionsSection {
  final String title;
  final List<LocalAlbumPickerEntry> albums;

  const LocalCollectionsSection({
    required this.title,
    required this.albums,
  });
}

List<LocalAlbumPickerEntry> homeLocalAlbumPickerEntries(
  List<LocalAlbumSummary> albums,
) {
  return albums
      .map((album) => LocalAlbumPickerEntry(
            id: album.id,
            title: album.name.isEmpty ? '未命名相册' : album.name,
            subtitle: '${album.count} 项',
          ))
      .toList();
}

List<LocalCollectionsSection> homeLocalCollectionsSections(
  List<LocalAlbumSummary> albums,
) {
  return [
    LocalCollectionsSection(
      title: 'Albums',
      albums: homeLocalAlbumPickerEntries(albums),
    ),
  ];
}

List<TimelinePhoto> homeVisibleTimelinePhotos(
  List<TimelinePhoto> photos, {
  required String searchQuery,
  required PhotoTimelineSortOrder sortOrder,
}) {
  final query = searchQuery.trim().toLowerCase();
  final visible = query.isEmpty
      ? photos.toList()
      : photos
          .where((photo) => (photo.title ?? '').toLowerCase().contains(query))
          .toList();

  visible.sort((a, b) {
    if (sortOrder == PhotoTimelineSortOrder.largestFirst) {
      final bySize = b.sizeBytes.compareTo(a.sizeBytes);
      // Same size (or both unknown): keep it stable by falling back to date.
      if (bySize != 0) return bySize;
      return -a.displayDate.compareTo(b.displayDate);
    }
    final compared = a.displayDate.compareTo(b.displayDate);
    return sortOrder == PhotoTimelineSortOrder.oldestFirst
        ? compared
        : -compared;
  });
  return visible;
}

String homeTimelinePhotoIdentity(TimelinePhoto photo) {
  final localId = photo.localAsset?.id;
  if (localId != null && localId.isNotEmpty) return 'local:$localId';

  final serverId = photo.serverPhoto?.id;
  if (serverId != null && serverId.isNotEmpty) {
    return photo.source == PhotoSource.remoteOnly
        ? 'remote:$serverId'
        : 'server:$serverId';
  }

  return '${photo.source}:${photo.displayDate.toIso8601String()}:${photo.title ?? ''}';
}

String? homeIosSimulatorLoopbackUrl({
  required bool isSimulator,
  required int servicePort,
  required bool loopbackReachable,
}) {
  if (!isSimulator || !loopbackReachable) return null;
  return ConnectionService.buildServerUrl('127.0.0.1',
      servicePort: servicePort);
}

ServerNode? homeAutoSelectBackupServer(List<ServerNode> servers) {
  final ready = servers.where((server) {
    final platform = server.platform.toLowerCase();
    return server.backupEnabled &&
        server.isReady &&
        (platform == 'darwin' || platform == 'windows' || platform == 'linux');
  }).toList();
  return ready.length == 1 ? ready.single : null;
}

class HomeScreen extends StatefulWidget {
  const HomeScreen({super.key});

  /// Screenshot tests only: makes the backup service the screen would start,
  /// so a run can be pictured without uploading anything. Null in the app.
  @visibleForTesting
  static BackupService Function(String serverUrl, {String? deviceId})?
      debugBackupServiceFactory;

  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> with WidgetsBindingObserver {
  List<AssetEntity> _assets = [];
  List<AssetEntity> _allLocalAssets = [];
  List<AssetPathEntity> _localAlbums = [];
  AssetPathEntity? _selectedLocalAlbum;
  Map<String, List<LocalAlbumInfo>> _albumMembershipsByAssetId = {};
  List<TimelinePhoto> _timeline = [];
  List<Photo> _serverPhotos = [];
  bool _loading = true;
  bool _permissionDenied = false;
  bool _searchActive = false;
  String _searchQuery = '';
  PhotoTimelineSortOrder _sortOrder = PhotoTimelineSortOrder.newestFirst;

  // Multi-select for freeing space, like the iOS Photos picker: tap to toggle
  // once selection is on, long press on the grid to enter it.
  bool _selecting = false;
  final Set<String> _selectedIds = {};

  BackupService? _backup;

  /// Burst detection: which local photos are near-identical neighbours of
  /// another. Loaded asynchronously; until then nothing is collapsed.
  BurstIndex? _burstIndex;

  /// Which local photos are personal documents (ID card, passport, licence,
  /// bank card): shown with a badge and never freed from the phone.
  DocumentIndex? _documentIndex;

  /// The merged timeline before burst extras are hidden, so a hidden extra can
  /// still be found when its representative is deleted.
  List<TimelinePhoto> _mergedTimeline = [];
  ForegroundBackupService? _fgBackup;
  // Shared so 我的 → 立即同步 uses the same connection.
  String? get _serverUrl => CurrentNode.url.value;
  set _serverUrl(String? url) => CurrentNode.url.value = url;
  bool _backupEnabled = false;
  bool _serverOnline = false;

  /// Whether the node has been checked since the screen opened: until then
  /// the status card does not call it offline.
  bool _serverChecked = false;
  final GlobalKey _statusCardKey = GlobalKey();

  /// The selected node's last check of the relay certificate (中转证书到期提醒).
  /// Forgotten when another node is selected: what one node saw says nothing
  /// about the relay another one is reached through.
  RelayCertInfo? _nodeRelayCert;
  String? _deviceId;
  String? _nodeId;
  Timer? _heartbeatTimer;
  Timer? _registryHeartbeatTimer;
  Timer? _rescanTimer;
  Timer? _refreshTimer;
  Timer? _photoLibraryRefreshTimer;
  Timer? _lanUpgradeTimer;

  // Unified backup state helpers (work for both foreground and legacy backup)
  bool get _isAnyBackupRunning =>
      (Platform.isAndroid && _fgBackup != null && _fgBackup!.isBackingUp) ||
      (!Platform.isAndroid && _backup != null && _backup!.isBackingUp);

  // Scroll + floating date range
  final ScrollController _scrollController = ScrollController();
  String _dateRangeText = '';
  bool _libraryHeaderImmersive = false;

  // Pinch-to-zoom state
  int _columns = 4;
  final Map<int, Offset> _pointers = {};
  double? _pinchStartDist;
  int _pinchStartCols = 4;

  // Registry-selected storage node state
  String? _pairedServerIP;
  String? _instanceId;
  String _registryUrl = ConnectionService.defaultRegistryUrl;

  @override
  void initState() {
    super.initState();
    unawaited(_openBurstIndex());
    unawaited(_openDocumentIndex());
    WidgetsBinding.instance.addObserver(this);
    _scrollController.addListener(_updateDateRange);
    ConnectionService.serverChanged.addListener(_onServerChanged);
    PhotoManager.addChangeCallback(_onPhotoLibraryChanged);
    unawaited(PhotoManager.startChangeNotify());
    RelayTlsWatch.failing.addListener(_onRelayTlsChanged);
    NodeStorageWatch.state.addListener(_onNodeStorageChanged);
    _init();
  }

  void _onRelayTlsChanged() {
    if (mounted) setState(() {});
  }

  void _onNodeStorageChanged() {
    if (mounted) setState(() {});
  }

  /// The one node warning to show, if any (phoneNodeWarning): the node's
  /// drive stopping backup (移动硬盘状态提醒), then the relay certificate
  /// (中转证书到期提醒: the phone's own refused handshakes, then the node's
  /// check), then the drive low on space.
  String? get _nodeWarning => phoneNodeWarning(
        storageState: NodeStorageWatch.state.value,
        relayTlsFailing: RelayTlsWatch.failing.value,
        relayCert: _nodeRelayCert,
      );

  /// [child] with the node warning above it when there is one, for the
  /// screens without the photo header: no permission, no photos.
  Widget _withNodeWarning(Widget child) {
    final warning = _nodeWarning;
    if (warning == null) return child;
    return Column(
      children: [
        Padding(
          padding: EdgeInsets.fromLTRB(
              20, MediaQuery.of(context).padding.top + 8, 20, 0),
          child: RelayCertBanner(text: warning),
        ),
        Expanded(child: child),
      ],
    );
  }

  Future<void> _init() async {
    await _loadLocalPhotos();

    // Request notification permission on Android 13+
    if (Platform.isAndroid) {
      await _requestNotificationPermission();
      // Check if foreground service is already running (app reopened)
      _reconnectForegroundService();
    }

    final conn = ConnectionService();
    final currentNodeId = await conn.getOrCreateNodeId();
    _nodeId = currentNodeId;
    _registryUrl = await conn.getRegistryUrl();
    _startRegistryHeartbeat();
    _pairedServerIP = await conn.getPairedServerIP();
    _selectNode(await conn.getInstanceId());
    _deviceId = await conn.getDeviceId();

    // If paired, try to connect to the selected storage node. The registry
    // knows its current address and lets us prefer LAN-direct, so this runs on
    // both phones; only the fallback below uses a remembered address.
    if (_pairedServerIP != null &&
        _pairedServerIP!.isNotEmpty &&
        await _initSelectedStorageNode(conn)) {
      // resolved
    } else {
      var saved = await conn.getSavedServer();
      // 历史版本可能把会话级 loopback 地址存了盘 —— 弃用,重新解析。
      if (saved != null && saved.contains('127.0.0.1')) {
        saved = null;
      }
      if (saved != null) {
        // Cold start lands here with the saved relay URL — still try the
        // direct connection first, same as the registry-resolve path.
        final url = await _withP2pUpgrade(conn, saved);
        _serverUrl = url;
        _backupEnabled = await conn.isBackupEnabled();
        setState(() {});
        _buildTimeline();
        await _checkServer();
        if (_serverOnline) {
          await _fetchServerPhotos();
          _startHeartbeat();
          unawaited(_syncPhoneData());
        }
        if (_backupEnabled && _serverOnline) {
          _startBackup(url);
        }
      } else {
        _buildTimeline();
      }
    }
  }

  /// Resolve the selected storage node through the registry, which knows its
  /// current address and whether a LAN route exists. iOS simulator debug builds
  /// short-circuit to localhost.
  ///
  /// Returns false when nothing could be resolved — registry unreachable, or no
  /// node selected — so the caller can fall back to the last known address
  /// rather than leaving the library unreachable.
  Future<bool> _initSelectedStorageNode(ConnectionService conn) async {
    var instanceId = _instanceId ?? await conn.getInstanceId() ?? '';
    var pairedIP = _pairedServerIP;
    final reg = RegistryService(baseUrl: _registryUrl);
    final List<ServerNode> servers;
    try {
      servers = await reg.getServers();
    } catch (e) {
      _homeBackupDebug('registry node resolve failed: $e');
      return false;
    }
    if (pairedIP == null || pairedIP.isEmpty) {
      final autoSelected = homeAutoSelectBackupServer(servers);
      if (autoSelected == null) {
        _buildTimeline();
        return false;
      }
      instanceId = autoSelected.nodeId;
      pairedIP = autoSelected.nodeAddress;
      await conn.saveSelectedServer(
        instanceId: autoSelected.nodeId,
        serverIP: autoSelected.nodeAddress,
        servicePort: autoSelected.servicePort,
        notify: false,
      );
      await conn.setBackupEnabled(true);
      _selectNode(instanceId);
      _pairedServerIP = pairedIP;
    }

    String hostIp = pairedIP;
    var hostPort = await conn.getPairedServerPort();
    final match = RegistryService.selectPairedServer(
      servers,
      pairedIP: pairedIP,
      instanceId: instanceId,
    );
    if (match != null) {
      if (match.nodeAddress.isNotEmpty) hostIp = match.nodeAddress;
      hostPort = match.servicePort;
      if (match.nodeId.isNotEmpty) {
        instanceId = match.nodeId;
        _selectNode(instanceId);
      }
      if (match.nodeId.isNotEmpty && match.nodeAddress.isNotEmpty) {
        await conn.saveSelectedServer(
          instanceId: match.nodeId,
          serverIP: match.nodeAddress,
          servicePort: match.servicePort,
          notify: false,
        );
        _pairedServerIP = match.nodeAddress;
      }
    }
    if (instanceId.isEmpty) {
      _buildTimeline();
      return false;
    }

    final loopbackUrl = await _iosSimulatorLoopbackUrl(hostPort);
    if (loopbackUrl != null) {
      await _useResolvedServerUrl(conn, loopbackUrl);
      return true;
    }

    final relayUrl =
        ConnectionService.buildServerUrl(hostIp, servicePort: hostPort);

    // Fastest path first: if the node advertises a LAN address and we're on the
    // same Wi-Fi (reachable), upload straight to it — direct, and it keeps
    // working from the iOS background session (no relay detour, no P2P
    // handshake). Falls through to P2P/relay when off-network.
    final lanUrl = await _tryLanDirect(relayUrl);
    if (lanUrl != null) {
      await _useResolvedServerUrl(conn, lanUrl);
      return true;
    }

    await _useResolvedServerUrl(conn, await _withP2pUpgrade(conn, relayUrl));
    return true;
  }

  /// Ask the node (via the relay) for its LAN address, then confirm we can
  /// reach it directly on this network. Returns the LAN base URL or null.
  Future<String?> _tryLanDirect(String relayUrl) async {
    try {
      final status = await ApiService(relayUrl).getNetworkStatus();
      final lan = (status['lan_address'] as String?)?.trim() ?? '';
      if (lan.isEmpty || lan.startsWith('127.')) return null;
      // Use the node's OWN LAN listen port (default 18081) — NOT the port we
      // reach the relay on (443), which would build https://<lan> and never
      // connect to the node's plain-http LAN service.
      final lanPort = (status['service_port'] as num?)?.toInt() ??
          ConnectionService.defaultServicePort;
      final lanUrl =
          ConnectionService.buildServerUrl(lan, servicePort: lanPort);
      // Short-timeout reachability probe — a miss (different network) must not
      // stall the connect flow.
      final probe = Dio(BaseOptions(
        connectTimeout: const Duration(seconds: 2),
        receiveTimeout: const Duration(seconds: 2),
      ));
      final resp = await probe.get('$lanUrl/api/system/status');
      if (resp.statusCode == 200) {
        _homeBackupDebug('LAN direct available: $lanUrl');
        return lanUrl;
      }
    } catch (e) {
      _homeBackupDebug('LAN direct unavailable: $e');
    }
    return null;
  }

  /// Poll (while on a non-LAN transport) for the node becoming reachable on the
  /// local network — e.g. the phone joining the same Wi-Fi — and switch to
  /// LAN-direct automatically, without needing an app restart.
  void _startLanUpgradeWatch() {
    _lanUpgradeTimer?.cancel();
    _lanUpgradeTimer = Timer.periodic(
        const Duration(seconds: 20), (_) => _maybeUpgradeToLan());
  }

  Future<void> _maybeUpgradeToLan() async {
    if (!mounted) return;
    final current = _serverUrl;
    if (current == null || isLanHttpUrl(current)) return; // already LAN-direct
    if (!_backupEnabled || !_serverOnline) return;

    try {
      // Ask the node (over whatever transport we're on) for its LAN address,
      // then confirm we can now reach it directly on this network.
      final status = await ApiService(current).getNetworkStatus();
      final lan = (status['lan_address'] as String?)?.trim() ?? '';
      if (lan.isEmpty || lan.startsWith('127.')) return;
      final port = await ConnectionService().getPairedServerPort();
      final lanUrl = ConnectionService.buildServerUrl(lan, servicePort: port);
      final probe = Dio(BaseOptions(
        connectTimeout: const Duration(seconds: 2),
        receiveTimeout: const Duration(seconds: 2),
      ));
      final resp = await probe.get('$lanUrl/api/system/status');
      if (resp.statusCode != 200) return;
      if (!mounted || isLanHttpUrl(_serverUrl ?? '')) return;
      _homeBackupDebug('network changed → switching to LAN direct: $lanUrl');
      _backup?.stopBackup(); // let _useResolvedServerUrl restart on the LAN url
      await _useResolvedServerUrl(ConnectionService(), lanUrl);
    } catch (_) {
      // Not reachable on this network — stay on P2P/relay.
    }
  }

  /// Try to upgrade [relayUrl] to a P2P loopback URL. Wires the death
  /// handler so a dropped session falls back to the relay AND restarts the
  /// backup run — otherwise the in-flight loop keeps hammering a dead proxy.
  Future<String> _withP2pUpgrade(
      ConnectionService conn, String relayUrl) async {
    if (relayUrl.contains('127.0.0.1')) return relayUrl;
    final nodeId = _instanceId ?? await conn.getInstanceId();
    if (nodeId == null || nodeId.isEmpty) return relayUrl;

    final p2pUrl = await P2pTransport.instance.tryConnect(nodeId: nodeId);
    P2pTransport.instance.onDied = () async {
      _homeBackupDebug('p2p died, falling back to relay');
      // Always stop the running loop first — it's bound to the now-dead
      // loopback and would otherwise keep hammering it every video.
      _backup?.stopBackup();
      if (!mounted) return;
      // Switch to the relay and resume IMMEDIATELY. Do NOT gate on a fresh
      // reachability probe: P2P usually dies during a network hiccup, which is
      // exactly when that probe would fail and leave backup permanently
      // stopped. The relay is the always-available endpoint, and its https
      // uploads run on the iOS native background session, so they keep going
      // even if the app is suspended.
      _serverUrl = relayUrl;
      await conn.saveServer(relayUrl);
      if (mounted) setState(() {});
      if (_backupEnabled) {
        _startBackup(relayUrl);
      }
      // Refresh the online indicator + device registration in the background,
      // without blocking (or gating) the resume above.
      unawaited(_checkServer());
      unawaited(_ensureDeviceRegistered(conn));
    };
    return p2pUrl ?? relayUrl;
  }

  Future<String?> _iosSimulatorLoopbackUrl(int servicePort) async {
    // Test hook: force the P2P path even on the simulator.
    if (const bool.fromEnvironment('RWC_FORCE_P2P')) return null;
    final isSimulator =
        Platform.isIOS && !const bool.fromEnvironment('dart.vm.product');
    if (!isSimulator) return null;
    final url = ConnectionService.buildServerUrl(
      '127.0.0.1',
      servicePort: servicePort,
    );
    final reachable = await ApiService(url).ping();
    return homeIosSimulatorLoopbackUrl(
      isSimulator: isSimulator,
      servicePort: servicePort,
      loopbackReachable: reachable,
    );
  }

  Future<void> _useResolvedServerUrl(
    ConnectionService conn,
    String url,
  ) async {
    // Session/network-specific addresses (P2P loopback, LAN IP) must not be
    // persisted — a cold start off-network would otherwise cling to a dead
    // address. Only the stable relay address is saved.
    if (!url.contains('127.0.0.1') && !isLanHttpUrl(url)) {
      await conn.saveServer(url);
    }
    _serverUrl = url;
    _backupEnabled = await conn.isBackupEnabled();
    setState(() {});
    _buildTimeline();
    await _checkServer();
    _homeBackupDebug(
      'resolved url=$url enabled=$_backupEnabled online=$_serverOnline running=$_isAnyBackupRunning',
    );
    if (_serverOnline) {
      await _ensureDeviceRegistered(conn);
      await _fetchServerPhotos();
      _startHeartbeat();
      unawaited(_syncPhoneData());
    }
    if (homeShouldStartBackupAfterServerChange(
      backupEnabled: _backupEnabled,
      serverOnline: _serverOnline,
      isAnyBackupRunning: _isAnyBackupRunning,
      serverUrl: _serverUrl,
    )) {
      _startBackup(_serverUrl!);
    }
    // Keep watching for a LAN-direct upgrade unless we're already on it.
    if (_serverUrl != null && !isLanHttpUrl(_serverUrl!)) {
      _startLanUpgradeWatch();
    } else {
      _lanUpgradeTimer?.cancel();
    }
  }

  // The server URL we've already upserted our device record against. Lets us
  // re-register when (re)connecting or switching nodes without POSTing on every
  // home refresh.
  String? _registeredForServer;

  Future<void> _ensureDeviceRegistered(ConnectionService conn) async {
    if (_serverUrl == null || !_serverOnline) return;
    // Do NOT gate on already holding a local id. The device record lives on the
    // NODE, and the node may not have it (record deleted on the desktop, or a
    // freshly reset node) even though this phone already knows its own stable,
    // Keychain-persisted id. registerDevice is an idempotent upsert on that id,
    // so re-registering once per (re)connect is cheap and self-heals the node's
    // device list — one physical device stays exactly one record.
    if (_registeredForServer == _serverUrl && _deviceId != null) return;

    final accessToken = await AuthService().getAccessToken();
    if (accessToken == null || accessToken.isEmpty) return;

    try {
      // Stable, device-bound id (IDFV-seeded, Keychain-persisted).
      final stableId = await conn.getOrCreateDeviceId();
      // Append the device hostname only when it's meaningful (real devices
      // report their name; the simulator reports "localhost" which is noise).
      final host = Platform.localHostname.trim();
      final label = (host.isEmpty || host.toLowerCase().startsWith('localhost'))
          ? '任我存 iPhone'
          : '任我存 iPhone ($host)';
      final deviceId = await ApiService(_serverUrl!).registerDevice(
        name: label,
        platform: 'ios',
        accessToken: accessToken,
        deviceId: stableId,
      );
      if (deviceId.isEmpty) {
        _homeBackupDebug('device register returned empty id');
        return;
      }
      await conn.saveDeviceId(deviceId);
      _deviceId = deviceId;
      _registeredForServer = _serverUrl;
      _homeBackupDebug('device registered id=$deviceId');
    } catch (e) {
      _homeBackupDebug('device register failed: $e');
    }
  }

  Future<void> _requestNotificationPermission() async {
    // Use flutter_foreground_task's built-in permission request
    final notiPerm = await FlutterForegroundTask.checkNotificationPermission();
    if (notiPerm != NotificationPermission.granted) {
      await FlutterForegroundTask.requestNotificationPermission();
    }
  }

  Future<void> _reconnectForegroundService() async {
    if (!Platform.isAndroid) return;
    if (await FlutterForegroundTask.isRunningService) {
      // Ensure _backup exists for timeline queries
      if (_serverUrl != null && _backup == null) {
        _backup = _newBackupService(_serverUrl!);
        _configureBackupInputs();
      }
      _fgBackup?.removeListener(_onFgChanged);
      _fgBackup = ForegroundBackupService();
      _fgBackup!.addListener(_onFgChanged);
      await _fgBackup!.reconnectToRunningService();
    }
  }

  ApiService _makeApi() => ApiService(_serverUrl!, deviceId: _deviceId);

  BackupService _newBackupService(String url) =>
      HomeScreen.debugBackupServiceFactory?.call(url, deviceId: _deviceId) ??
      BackupService(url, deviceId: _deviceId);

  Future<void> _loadLocalPhotos() async {
    final permission = await PhotoManager.requestPermissionExtend();
    if (!permission.isAuth) {
      setState(() {
        _permissionDenied = true;
        _loading = false;
      });
      return;
    }

    final albums = await PhotoManager.getAssetPathList(
      type: RequestType.common,
      hasAll: true,
    );
    if (albums.isEmpty) {
      setState(() => _loading = false);
      return;
    }

    final allAlbum = albums.firstWhere(
      (album) => album.isAll,
      orElse: () => albums.first,
    );
    final allCount = await allAlbum.assetCountAsync;
    final allAssets = await allAlbum.getAssetListRange(start: 0, end: allCount);
    final membershipsByAssetId = await _buildLocalAlbumMemberships(albums);

    final selected = _selectedLocalAlbum == null
        ? albums.first
        : albums.firstWhere(
            (album) => album.id == _selectedLocalAlbum!.id,
            orElse: () => albums.first,
          );
    final count = await selected.assetCountAsync;
    final assets = await selected.getAssetListRange(start: 0, end: count);
    if (!mounted) return;
    setState(() {
      _localAlbums = albums;
      _selectedLocalAlbum = selected;
      _allLocalAssets = allAssets;
      _albumMembershipsByAssetId = membershipsByAssetId;
      _assets = assets;
      _loading = false;
    });
  }

  Future<Map<String, List<LocalAlbumInfo>>> _buildLocalAlbumMemberships(
    List<AssetPathEntity> albums,
  ) async {
    final memberships = <String, List<LocalAlbumInfo>>{};
    for (final album in albums) {
      if (album.isAll) continue;
      final count = await album.assetCountAsync;
      if (count == 0) continue;

      final albumInfo = LocalAlbumInfo(
        id: album.id,
        name: album.name.isEmpty ? '未命名相册' : album.name,
      );
      final assets = await album.getAssetListRange(start: 0, end: count);
      for (final asset in assets) {
        memberships
            .putIfAbsent(asset.id, () => <LocalAlbumInfo>[])
            .add(albumInfo);
      }
    }
    return memberships;
  }

  void _configureBackupInputs() {
    _backup?.setAssets(_allLocalAssets.isEmpty ? _assets : _allLocalAssets);
    _backup?.setAlbumMemberships(_albumMembershipsByAssetId);
    _backup?.setBurstIndex(_burstIndex);
    _backup?.setDocumentIndex(_documentIndex);
    _refreshBurstIndex();
    _refreshDocumentIndex();
  }

  Future<void> _openDocumentIndex() async {
    try {
      final index = await DocumentIndex.open();
      if (!mounted) return;
      _documentIndex = index;
      index.addListener(_onDocumentIndexChanged);
      _backup?.setDocumentIndex(index);
      _refreshDocumentIndex();
      setState(() {});
    } catch (e) {
      _homeBackupDebug('document index unavailable: $e');
    }
  }

  /// Reads the text of photos the index hasn't seen. Foreground only: the
  /// index pauses itself when the app leaves the screen and picks up here.
  void _refreshDocumentIndex() {
    final index = _documentIndex;
    final assets = _allLocalAssets.isEmpty ? _assets : _allLocalAssets;
    if (index == null || assets.isEmpty || index.paused) return;
    unawaited(index.update(assets));
  }

  void _onDocumentIndexChanged() {
    if (mounted) setState(() {});
  }

  Set<String> get _protectedIds => _documentIndex?.protectedIds ?? const {};

  Future<void> _openBurstIndex() async {
    try {
      final index = await BurstIndex.open();
      if (!mounted) return;
      _burstIndex = index;
      index.addListener(_onBurstIndexChanged);
      _backup?.setBurstIndex(index);
      _refreshBurstIndex();
      _buildTimeline();
    } catch (e) {
      _homeBackupDebug('burst index unavailable: $e');
    }
  }

  /// Hashes whatever the index hasn't seen. Cheap after the first pass; the
  /// first pass over a big library runs in the background and the grid
  /// collapses bursts as it goes.
  void _refreshBurstIndex() {
    final index = _burstIndex;
    final assets = _allLocalAssets.isEmpty ? _assets : _allLocalAssets;
    if (index == null || assets.isEmpty) return;
    unawaited(index.update(assets));
  }

  void _onBurstIndexChanged() {
    if (mounted) _buildTimeline();
  }

  AssetEntity? _localAssetById(String id) {
    for (final a in _allLocalAssets.isEmpty ? _assets : _allLocalAssets) {
      if (a.id == id) return a;
    }
    return null;
  }

  /// Extras covered by each representative, as timeline photos, for the
  /// delete flow: they are hidden from the grid, so the representative has to
  /// carry them.
  Map<String, List<TimelinePhoto>> _burstExtrasByRepresentative() {
    final index = _burstIndex;
    if (index == null || index.groupCount == 0) return const {};
    final byLocalId = <String, TimelinePhoto>{
      for (final p in _mergedTimeline)
        if (p.localAsset != null) p.localAsset!.id: p,
    };
    final out = <String, List<TimelinePhoto>>{};
    for (final p in _mergedTimeline) {
      final id = p.localAsset?.id;
      if (id == null || !index.isRepresentative(id)) continue;
      final extras = [
        for (final m in index.membersOf(id))
          if (m != id && index.isExtra(m) && byLocalId[m] != null)
            byLocalId[m]!,
      ];
      if (extras.isNotEmpty) out[id] = extras;
    }
    return out;
  }

  Future<void> _showRemoteBurstGroup(Photo representative) async {
    final members = remoteBurstMembers(representative, _serverPhotos);
    final url = _serverUrl;
    if (members.length < 2 || url == null) return;
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => _RemoteBurstSheet(
        members: members,
        representativeId: representative.id,
        serverUrl: url,
        headers: _photoRequestHeaders(_deviceId),
      ),
    );
  }

  Future<void> _showBurstGroup(String representativeId) async {
    final index = _burstIndex;
    if (index == null) return;
    final members = [
      for (final id in index.membersOf(representativeId))
        if (_localAssetById(id) != null) _localAssetById(id)!,
    ];
    if (members.isEmpty) return;
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => _BurstGroupSheet(
        members: members,
        representativeId: representativeId,
        index: index,
        isBackedUp: (id) => _backup?.isBackedUp(id) ?? false,
        onForce: (id) async {
          await index.forceBackup(id);
          if (!mounted) return;
          _buildTimeline();
          // Upload it now if a run isn't already going.
          final backup = _backup;
          if (backup != null &&
              !backup.isBackingUp &&
              _backupEnabled &&
              _serverOnline) {
            backup.startBackup();
          }
        },
      ),
    );
  }

  void _onPhotoLibraryChanged(MethodCall call) {
    _schedulePhotoLibraryRefresh();
  }

  void _schedulePhotoLibraryRefresh() {
    _photoLibraryRefreshTimer?.cancel();
    _photoLibraryRefreshTimer = Timer(const Duration(milliseconds: 500), () {
      unawaited(_refreshPhotoSources());
    });
  }

  Future<void> _refreshPhotoSources() async {
    await _loadLocalPhotos();
    if (!mounted) return;

    _configureBackupInputs();
    if (_serverOnline) {
      await _fetchServerPhotos();
    } else {
      _buildTimeline();
    }

    if (homeShouldStartBackupAfterServerChange(
      backupEnabled: _backupEnabled,
      serverOnline: _serverOnline,
      isAnyBackupRunning: _isAnyBackupRunning,
      serverUrl: _serverUrl,
    )) {
      _startBackup(_serverUrl!);
    }
  }

  Future<void> _fetchServerPhotos() async {
    if (_serverUrl == null || !_serverOnline) return;

    try {
      final pager = TimelinePager(_makeApi(),
          pageSize: 200,
          scope: 'all',
          includeShared: await SharedPhotosPref.load());
      while (pager.hasMore && pager.photos.length <= 50000) {
        await pager.loadMore();
      }

      _serverPhotos = pager.photos;
    } catch (e) {
      debugPrint('Failed to fetch server photos: $e');
    }

    _buildTimeline();
  }

  void _buildTimeline() {
    final backedUpIds = <String>{};
    if (_backup != null) {
      for (final a in _assets) {
        if (_backup!.isBackedUp(a.id)) backedUpIds.add(a.id);
      }
    }

    final merged =
        TimelinePhoto.mergeTimeline(_assets, _serverPhotos, backedUpIds);
    _mergedTimeline = merged;
    final index = _burstIndex;
    // Burst extras collapse into their representative's tile.
    final withoutExtras = index == null || index.extraCount == 0
        ? merged
        : merged
            .where(
                (p) => p.localAsset == null || !index.isExtra(p.localAsset!.id))
            .toList();
    // Runs the node grouped among photos that live only there collapse too.
    final collapsed = collapseRemoteBursts(withoutExtras);
    final albumFiltered = _selectedLocalAlbum?.isAll == false
        ? collapsed.where((photo) => photo.localAsset != null).toList()
        : collapsed;
    final visible = homeVisibleTimelinePhotos(
      albumFiltered,
      searchQuery: _searchQuery,
      sortOrder: _sortOrder,
    );
    setState(() {
      _timeline = visible;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scrollController.hasClients) _updateDateRange();
    });
  }

  /// Note which storage node is selected (its node id), forgetting the last
  /// one's check of the relay certificate and its word on its drive when it
  /// is another node.
  void _selectNode(String? instanceId) {
    if (instanceId != _instanceId) {
      _nodeRelayCert = null;
      NodeStorageWatch.reset();
    }
    _instanceId = instanceId;
  }

  /// Read the node's status: whether it answers, and its word on the relay
  /// certificate and on its drive. With [keepOnlineOnFailure], a read that
  /// gets no answer leaves [_serverOnline] as it was: the heartbeat's
  /// re-check uses it, and calling the node offline over one missed answer
  /// would end the very heartbeat that re-checks (移动硬盘状态提醒).
  Future<void> _checkServer({bool keepOnlineOnFailure = false}) async {
    if (_serverUrl == null) return;
    final node = _instanceId;
    try {
      final api = _makeApi();
      final status = await api.pingStatus();
      if (mounted) {
        setState(() {
          if (status != null || !keepOnlineOnFailure) {
            _serverOnline = status != null;
            _serverChecked = true;
          }
          // An unreachable node keeps its last word on the certificate; an
          // answer from a node no longer selected is not this node's word.
          if (status != null && node == _instanceId) {
            _nodeRelayCert = RelayCertInfo.fromStatus(status);
            NodeStorageWatch.fromStatus(status);
          }
        });
      }
    } catch (e) {
      if (mounted && !keepOnlineOnFailure) {
        setState(() {
          _serverOnline = false;
          _serverChecked = true;
        });
      }
    }
  }

  void _startBackup(String url) {
    if (!homeMayStartBackup(nodeStorageState: NodeStorageWatch.state.value)) {
      _homeBackupDebug(
          'startBackup skipped: node storage ${NodeStorageWatch.state.value}');
      return;
    }
    _homeBackupDebug(
      'startBackup url=$url android=${Platform.isAndroid} assets=${_allLocalAssets.length} timelineAssets=${_assets.length}',
    );
    _serverUrl = url;

    if (Platform.isAndroid) {
      _startForegroundBackup(url);
    } else {
      _startLegacyBackup(url);
    }
  }

  Future<void> _startForegroundBackup(String url) async {
    _fgBackup?.removeListener(_onFgChanged);
    _fgBackup?.dispose();

    // Keep a BackupService instance for isBackedUp() queries
    if (_backup == null || _backup!.serverUrl != url) {
      _backup?.removeListener(_onChanged);
      _backup = _newBackupService(url);
      _configureBackupInputs();
    }
    // Pre-load backed up IDs so backedUpCount is accurate
    await _backup!.loadBackedUpIds();

    _fgBackup = ForegroundBackupService();
    _fgBackup!.addListener(_onFgChanged);
    _fgBackup!.startBackup();

    _refreshTimer?.cancel();
    _refreshTimer = Timer.periodic(const Duration(seconds: 30), (_) {
      if (_serverOnline && _fgBackup != null && _fgBackup!.isBackingUp) {
        _fetchServerPhotos();
        // Sync backed-up IDs from SharedPrefs into _backup for timeline badges
        _backup?.loadBackedUpIds().then((_) => _buildTimeline());
      } else {
        _refreshTimer?.cancel();
      }
    });
  }

  void _startLegacyBackup(String url) {
    _backup?.removeListener(_onChanged);
    _backup?.stopBackup();

    _backup = _newBackupService(url);
    _configureBackupInputs();
    _backup!.addListener(_onChanged);
    _backup!.startBackup();

    _refreshTimer?.cancel();
    _refreshTimer = Timer.periodic(const Duration(seconds: 30), (_) async {
      final backingUp = _backup != null && _backup!.isBackingUp;
      // The iOS background URLSession keeps uploading after the enqueue loop
      // ends; keep draining completions so timeline badges advance instead of
      // freezing on the last enqueued item.
      var draining = false;
      if (Platform.isIOS) {
        draining =
            (await IosBackgroundUploadService().queuedAssetIds()).isNotEmpty;
      }
      if (_serverOnline && (backingUp || draining)) {
        _fetchServerPhotos();
        await _backup?.loadBackedUpIds();
        if (mounted) {
          setState(() {});
          _buildTimeline();
        }
      } else {
        _refreshTimer?.cancel();
      }
    });
  }

  void _onChanged() {
    if (mounted) {
      setState(() {});
      _buildTimeline();

      // After backup completes, refresh photos from server
      if (_backup != null && !_backup!.isBackingUp) {
        _rescanTimer?.cancel();
        _rescanTimer = Timer(const Duration(seconds: 3), () async {
          if (_serverOnline) await _fetchServerPhotos();
          _buildTimeline();
        });
      }
    }
  }

  void _onFgChanged() {
    if (!mounted) return;
    setState(() {});

    // Sync backed-up IDs from SharedPrefs when foreground service reports progress
    _backup?.loadBackedUpIds().then((_) {
      if (mounted) {
        _buildTimeline();
      }
    });

    // When foreground backup is done, reload backed-up IDs and refresh
    if (_fgBackup != null && !_fgBackup!.isBackingUp) {
      // Immediately reload backed-up IDs so count shows correctly
      _backup?.loadBackedUpIds().then((_) {
        if (mounted) setState(() {});
      });
      _rescanTimer?.cancel();
      _rescanTimer = Timer(const Duration(seconds: 3), () async {
        if (_serverOnline) await _fetchServerPhotos();
        _buildTimeline();
      });
    }
  }

  void _startHeartbeat() {
    if (_deviceId == null || _serverUrl == null) return;
    _heartbeatTimer?.cancel();
    _sendHeartbeat();
    _heartbeatTimer = Timer.periodic(
      const Duration(seconds: 60),
      (_) => _sendHeartbeat(),
    );
  }

  void _startRegistryHeartbeat() {
    if (_nodeId == null || _nodeId!.isEmpty) return;
    _registryHeartbeatTimer?.cancel();
    _sendRegistryHeartbeat();
    _registryHeartbeatTimer = Timer.periodic(
      const Duration(seconds: 60),
      (_) => _sendRegistryHeartbeat(),
    );
  }

  Future<void> _sendRegistryHeartbeat() async {
    if (_nodeId == null || _nodeId!.isEmpty) return;
    try {
      await RegistryService(baseUrl: _registryUrl).heartbeat(_nodeId!);
    } catch (_) {}
  }

  Future<void> _sendHeartbeat() async {
    if (_deviceId == null || _serverUrl == null || !_serverOnline) return;
    try {
      await _makeApi().heartbeat(_deviceId!);
    } catch (_) {}
    // 移动硬盘状态提醒: while a run is going or the node's drive blocks
    // backup, read its status once a minute, so the banner clears and backup
    // resumes on its own once the drive is fixed.
    final wasBlocked = NodeStorageWatch.blocking;
    if (wasBlocked || _isAnyBackupRunning) {
      await _checkServer(keepOnlineOnFailure: true);
    }
    if (mounted &&
        homeShouldResumeAfterStorageCheck(
          wasBlocked: wasBlocked,
          nodeStorageState: NodeStorageWatch.state.value,
          backupEnabled: _backupEnabled,
          serverOnline: _serverOnline,
          isAnyBackupRunning: _isAnyBackupRunning,
          serverUrl: _serverUrl,
        )) {
      _startBackup(_serverUrl!);
    }
  }

  Future<void> _onServerChanged() async {
    final conn = ConnectionService();
    final pairedIP = await conn.getPairedServerIP();
    _backupEnabled = await conn.isBackupEnabled();
    if (pairedIP == null || pairedIP.isEmpty) return;
    _pairedServerIP = pairedIP;
    _selectNode(await conn.getInstanceId());
    _deviceId = await conn.getDeviceId();
    _nodeId = await conn.getOrCreateNodeId();
    _startRegistryHeartbeat();
    if (_backupEnabled) {
      await _loadLocalPhotos();
      _configureBackupInputs();
    }

    // Resolve the selected node before starting backup. The registry holds its
    // current address, which a remembered one goes stale against every time the
    // Mac's LAN address changes.
    if (mounted) setState(() {});
    if (await _initSelectedStorageNode(conn)) return;

    // Registry unreachable, or nothing selected there: fall back to the last
    // address that worked, so a node on this Wi-Fi stays usable offline.
    final url = await conn.getSavedServer();
    if (url == null || url.isEmpty) return;
    final changedServer = _serverUrl != url;
    _serverUrl = url;
    if (mounted) setState(() {});
    await _checkServer();
    if (_serverOnline && mounted) {
      unawaited(_syncPhoneData());
      if (changedServer) {
        await _fetchServerPhotos();
        _buildTimeline();
        _startHeartbeat();
      }
      if (homeShouldStartBackupAfterServerChange(
        backupEnabled: _backupEnabled,
        serverOnline: _serverOnline,
        isAnyBackupRunning: _isAnyBackupRunning,
        serverUrl: url,
      )) {
        _startBackup(url);
      } else if (_isAnyBackupRunning) {
        if (Platform.isAndroid) {
          _fgBackup?.stopBackup();
        } else {
          _backup?.stopBackup();
        }
      }
    }
  }

  @override
  void dispose() {
    _burstIndex?.removeListener(_onBurstIndexChanged);
    _documentIndex?.removeListener(_onDocumentIndexChanged);
    // Never leave the app's navigation hidden behind us.
    hideMainNavigation.value = false;
    ConnectionService.serverChanged.removeListener(_onServerChanged);
    RelayTlsWatch.failing.removeListener(_onRelayTlsChanged);
    NodeStorageWatch.state.removeListener(_onNodeStorageChanged);
    // Nothing holds a live connection once this screen is gone; 立即同步
    // then falls back to the saved address.
    CurrentNode.url.value = null;
    WidgetsBinding.instance.removeObserver(this);
    _heartbeatTimer?.cancel();
    _registryHeartbeatTimer?.cancel();
    _rescanTimer?.cancel();
    _refreshTimer?.cancel();
    _photoLibraryRefreshTimer?.cancel();
    _lanUpgradeTimer?.cancel();
    _scrollController.removeListener(_updateDateRange);
    _scrollController.dispose();
    PhotoManager.removeChangeCallback(_onPhotoLibraryChanged);
    unawaited(PhotoManager.stopChangeNotify());
    _fgBackup?.removeListener(_onFgChanged);
    _fgBackup?.dispose();
    _backup?.removeListener(_onChanged);
    _backup?.stopBackup();
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    final docs = _documentIndex;
    if (docs != null) {
      docs.paused = state != AppLifecycleState.resumed;
      if (!docs.paused) _refreshDocumentIndex();
    }
    if (Platform.isIOS &&
        homeShouldHandOffToBackgroundQueue(
          state: state,
          backupEnabled: _backupEnabled,
          serverUrl: _backup?.serverUrl,
        )) {
      // The native side begins extended execution on backgrounding, which is
      // the window this runs in — don't await it, just let it enqueue what it
      // can before we're suspended.
      unawaited(_handOffBackupToBackground());
    }
    if (homeShouldRefreshLocalPhotosOnResume(state: state)) {
      if (!Platform.isIOS) unawaited(_syncPhoneData());
      unawaited(_sendRegistryHeartbeat());
      _schedulePhotoLibraryRefresh();
      // Reconnect to foreground service if it's still running
      if (Platform.isAndroid && _backupEnabled) {
        _reconnectForegroundService();
        // Sync backed-up IDs in case foreground service uploaded while app was away
        _backup?.loadBackedUpIds().then((_) {
          if (mounted) _buildTimeline();
        });
      } else if (Platform.isIOS) {
        _backup?.loadBackedUpIds().then((_) {
          if (mounted) {
            setState(() {});
            _buildTimeline();
          }
        });
        // The foreground run was stopped when we backgrounded (handed off to
        // the native queue) and P2P dies while suspended. On return, rebuild
        // the direct connection and resume the fast foreground run — otherwise
        // backup limps along on the iOS-throttled background relay only.
        // Calendar and contacts sync after the connection is rebuilt: the URL
        // held from before the suspend is often a dead P2P loopback.
        unawaited(_resumeIosForegroundBackup().whenComplete(_syncPhoneData));
      }
    }
  }

  /// Re-establish the node connection (P2P) and restart the foreground backup
  /// after returning from the background, unless one is already running.
  Future<void> _resumeIosForegroundBackup() async {
    if (!Platform.isIOS) return;
    if (_isAnyBackupRunning) return;
    final conn = ConnectionService();
    if (!await conn.isBackupEnabled()) return;
    if (_pairedServerIP == null || _pairedServerIP!.isEmpty) return;
    _homeBackupDebug('foreground resume: reconnecting + restarting backup');
    await _initSelectedStorageNode(conn);
  }

  /// Calendar and contacts ride along with every launch and resume; the
  /// service throttles each kind to once per 10 minutes.
  Future<void> _syncPhoneData() async {
    final url = _serverUrl;
    if (url == null) return;
    await PhoneSyncService.instance.syncIfDue(url, deviceId: _deviceId);
  }

  /// Move a P2P (loopback) backup onto the relay-backed native background queue
  /// so it keeps uploading while the phone is locked.
  Future<void> _handOffBackupToBackground() async {
    final backup = _backup;
    if (backup == null) return;
    final relayUrl = ConnectionService.buildServerUrl(
      ConnectionService.publicBackupHost,
      servicePort: ConnectionService.publicBackupPort,
    );
    try {
      final handed = await backup.handOffToIosBackgroundQueue(
        relayUrl: relayUrl,
      );
      _homeBackupDebug('background handoff handed=$handed relay=$relayUrl');
    } catch (e) {
      _homeBackupDebug('background handoff failed: $e');
    }
  }

  // ── Pinch-to-zoom pointer tracking ──

  void _onPointerDown(PointerDownEvent e) {
    _pointers[e.pointer] = e.position;
    if (_pointers.length == 2) {
      final pts = _pointers.values.toList();
      _pinchStartDist = (pts[0] - pts[1]).distance;
      _pinchStartCols = _columns;
    }
  }

  void _onPointerMove(PointerMoveEvent e) {
    _pointers[e.pointer] = e.position;
    if (_pointers.length >= 2 &&
        _pinchStartDist != null &&
        _pinchStartDist! > 0) {
      final pts = _pointers.values.toList();
      final dist = (pts[0] - pts[1]).distance;
      final scale = dist / _pinchStartDist!;
      int newCols;
      if (scale > 1.8) {
        newCols = _pinchStartCols - 2;
      } else if (scale > 1.3) {
        newCols = _pinchStartCols - 1;
      } else if (scale < 0.55) {
        newCols = _pinchStartCols + 2;
      } else if (scale < 0.7) {
        newCols = _pinchStartCols + 1;
      } else {
        newCols = _pinchStartCols;
      }
      newCols = newCols.clamp(2, 7);
      if (newCols != _columns) {
        HapticFeedback.selectionClick();
        setState(() => _columns = newCols);
      }
    }
  }

  void _onPointerUp(PointerUpEvent e) {
    _pointers.remove(e.pointer);
    if (_pointers.length < 2) _pinchStartDist = null;
  }

  void _onPointerCancel(PointerCancelEvent e) {
    _pointers.remove(e.pointer);
    if (_pointers.length < 2) _pinchStartDist = null;
  }

  // ── Timeline helpers ──

  void _updateDateRange() {
    if (!_scrollController.hasClients) return;

    final pos = _scrollController.position;
    final immersive =
        homeLibraryHeaderImmersive(scrollOffset: _scrollController.offset);
    if (immersive != _libraryHeaderImmersive && mounted) {
      setState(() => _libraryHeaderImmersive = immersive);
    }

    if (_timeline.isEmpty) return;

    final lines = _gridLinesFor(_timeline);
    if (lines.isEmpty) return;
    final tile = _tileSize(MediaQuery.of(context).size.width);
    final headerExtent = homeLibraryHeaderExtent(
      topPadding: MediaQuery.of(context).padding.top,
      searchActive: _searchActive,
      relayWarning: _nodeWarning != null,
    );
    final card = _statusCardKey.currentContext?.findRenderObject();
    final cardHeight = card is RenderBox && card.hasSize ? card.size.height : 0;
    // The lines start under the header and the status card; what the
    // header leaves visible, in the lines' own coordinates.
    final listTop = headerExtent + cardHeight;
    final scrollOff = _scrollController.offset;
    final top = scrollOff + headerExtent - listTop;
    final bottom = scrollOff + pos.viewportDimension - listTop;

    int? firstIdx;
    var lastIdx = 0;
    var y = 0.0;
    for (final line in lines) {
      if (y >= bottom) break;
      final h = line.isHeading ? _headingExtent : tile + _tileGap;
      if (firstIdx == null && y + h > top) firstIdx = line.start;
      lastIdx = line.isHeading ? line.start : line.end - 1;
      y += h;
    }
    firstIdx ??= lastIdx;

    // Timeline sorted newest first: firstIdx is newest, lastIdx is oldest
    final newest = _timeline[firstIdx].displayDate;
    final oldest = _timeline[lastIdx].displayDate;

    final text = _formatDateRange(oldest, newest);
    if (text != _dateRangeText) {
      setState(() => _dateRangeText = text);
    }
  }

  String _formatDateRange(DateTime early, DateTime late) {
    final now = DateTime.now();

    if (early.year == late.year &&
        early.month == late.month &&
        early.day == late.day) {
      if (early.year == now.year) return DateFormat('M月d日').format(early);
      return DateFormat('yyyy年M月d日').format(early);
    }

    if (early.year == late.year && early.month == late.month) {
      if (early.year == now.year) {
        return '${DateFormat('M月').format(early)}${early.day}日 - ${late.day}日';
      }
      return '${DateFormat('yyyy年M月').format(early)}${early.day}日 - ${late.day}日';
    }

    if (early.year == late.year) {
      if (early.year == now.year) {
        return '${DateFormat('M月d日').format(early)} - ${DateFormat('M月d日').format(late)}';
      }
      return '${DateFormat('yyyy年M月').format(early)} - ${DateFormat('M月').format(late)}';
    }

    return '${DateFormat('yyyy年M月').format(early)} - ${DateFormat('yyyy年M月').format(late)}';
  }

  void _openPhoto(int idx) {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => _FullScreenViewer(
        timeline: _timeline,
        initialIndex: idx,
        serverUrl: _serverUrl,
        deviceId: _deviceId,
      ),
    ));
  }

  void _toggleSearch() {
    setState(() => _searchActive = !_searchActive);
  }

  void _setSearchQuery(String value) {
    _searchQuery = value;
    _buildTimeline();
  }

  /// Cycles 最新 → 最旧 → 最大, so freeing space is one more tap rather than a
  /// separate menu.
  void _toggleSelected(String identity) {
    setState(() {
      if (!_selectedIds.remove(identity)) _selectedIds.add(identity);
      // Leaving nothing selected exits the mode, so there's no way to get
      // stranded in a selection bar with nothing to act on.
      if (_selectedIds.isEmpty) {
        _selecting = false;
        hideMainNavigation.value = false;
      }
    });
  }

  void _enterSelection() {
    setState(() => _selecting = true);
    hideMainNavigation.value = true;
  }

  void _exitSelection() {
    setState(() {
      _selecting = false;
      _selectedIds.clear();
    });
    hideMainNavigation.value = false;
  }

  /// Photos the phone can actually free: on this device and confirmed stored.
  List<TimelinePhoto> get _deletableInView => summarizeSelection(
        _timeline,
        backedUpAssetIds: _backup?.backedUpIds ?? const {},
        burstExtras: _burstExtrasByRepresentative(),
        protectedIds: _protectedIds,
      ).deletable;

  /// Select-all picks only what can be deleted. Selecting items that will then
  /// be reported as "kept" would just be a count that doesn't match the action.
  void _selectAllDeletable() {
    final all = _deletableInView.map(homeTimelinePhotoIdentity).toSet();
    setState(() {
      if (_selectedIds.length >= all.length && all.isNotEmpty) {
        _selectedIds.clear();
      } else {
        _selectedIds
          ..clear()
          ..addAll(all);
      }
    });
  }

  /// The selected photos, resolved from the identities the grid holds.
  List<TimelinePhoto> get _selectedPhotos => _timeline
      .where((p) => _selectedIds.contains(homeTimelinePhotoIdentity(p)))
      .toList();

  /// Puts the selected photos in an album. What is not on the node yet cannot
  /// be shared, and is said so rather than dropped.
  Future<void> _addSelectedToAlbum() async {
    final selected = _selectedPhotos;
    final ids = shareablePhotoIds(selected);
    final left = selected.length - ids.length;
    if (ids.isEmpty || _serverUrl == null) {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('只能添加自己的、已经备份好的照片')));
      return;
    }
    final added = await showAddToAlbum(context, api: _makeApi(), photoIds: ids);
    if (!added || !mounted) return;
    if (left > 0) {
      ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('已加入 ${ids.length} 项，另外 $left 项还没备份好或不是你的')));
    }
    _exitSelection();
  }

  Future<void> _deleteSelected() async {
    final summary = summarizeSelection(
      _selectedPhotos,
      backedUpAssetIds: _backup?.backedUpIds ?? const {},
      burstExtras: _burstExtrasByRepresentative(),
      protectedIds: _protectedIds,
    );

    if (!summary.hasDeletable) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text(summary.protectedDocs.isNotEmpty
            ? '选中的是证件照片,会一直留在手机里,不会删除'
            : '选中的照片都还没确认备份,或本机已经没有了'),
      ));
      return;
    }

    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('从本机删除?'),
        content: Text(
          // Only mention items that are on this phone and unconfirmed. Ones
          // already freed from the phone are backed up and have nothing left
          // to delete — calling them out would be both wrong and alarming.
          (summary.notBackedUp.isEmpty
                  ? '将删除 ${summary.deletable.length} 项,'
                      '释放约 ${formatBytes(summary.freedBytes)}。'
                      '服务器上的备份会保留。'
                  : '将删除 ${summary.deletable.length} 项,'
                      '释放约 ${formatBytes(summary.freedBytes)};'
                      '另有 ${summary.notBackedUp.length} 项尚未确认备份,'
                      '会保留在手机上。服务器上的备份会保留。') +
              (summary.burstExtraCount > 0
                  ? '其中 ${summary.burstExtraCount} 张是连拍里没有单独备份的多余照片,'
                      '由已备份的那一张代表。'
                  : '') +
              (summary.protectedDocs.isNotEmpty
                  ? '另外 ${summary.protectedDocs.length} 张证件照片'
                      '(身份证、护照等)会留在手机里,不会删除。'
                  : ''),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(ctx).pop(false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.of(ctx).pop(true),
              child: const Text('删除')),
        ],
      ),
    );
    if (ok != true) return;

    try {
      final ids = summary.deletable
          .map((p) => p.localAsset!.id)
          .toList(growable: false);
      final deleted = await PhotoManager.editor.deleteWithIds(ids);
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text('已删除 ${deleted.length} 项,'
            '释放约 ${formatBytes(summary.freedBytes)}'),
      ));
      _exitSelection();
      await _loadLocalPhotos();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('删除失败: $e')));
      }
    }
  }

  static String sortOrderLabel(PhotoTimelineSortOrder order) => switch (order) {
        PhotoTimelineSortOrder.newestFirst => '按时间 · 最新在前',
        PhotoTimelineSortOrder.oldestFirst => '按时间 · 最旧在前',
        PhotoTimelineSortOrder.largestFirst => '按大小 · 最大在前',
      };

  static IconData sortOrderIcon(PhotoTimelineSortOrder order) =>
      switch (order) {
        PhotoTimelineSortOrder.newestFirst => Icons.south_rounded,
        PhotoTimelineSortOrder.oldestFirst => Icons.north_rounded,
        PhotoTimelineSortOrder.largestFirst => Icons.data_usage_rounded,
      };

  /// Sort options as a menu with the current one ticked, rather than a button
  /// that cycles: cycling hides what the choices are, and reaching a given one
  /// can take three taps.
  Future<void> _chooseSortOrder() async {
    final picked = await showModalBottomSheet<PhotoTimelineSortOrder>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final order in PhotoTimelineSortOrder.values)
              ListTile(
                leading: Icon(sortOrderIcon(order)),
                title: Text(sortOrderLabel(order)),
                trailing: _sortOrder == order
                    ? const Icon(Icons.check_rounded, color: PbColors.amber)
                    : null,
                onTap: () => Navigator.of(ctx).pop(order),
              ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
    if (picked == null || picked == _sortOrder) return;
    setState(() => _sortOrder = picked);
    _buildTimeline();
  }

  Future<void> _showAlbumPicker() async {
    if (_localAlbums.isEmpty) {
      await _loadLocalPhotos();
      if (!mounted) return;
    }
    final selectedId = await Navigator.of(context).push<String>(
      MaterialPageRoute(
        builder: (_) => LocalCollectionsScreen(
          albums: _localAlbums,
          selectedAlbumId: _selectedLocalAlbum?.id,
          sharedApi: _serverUrl == null ? null : _makeApi(),
        ),
      ),
    );
    if (selectedId == null || !mounted) return;
    await _selectLocalAlbum(selectedId);
  }

  Future<void> _selectLocalAlbum(String albumId) async {
    AssetPathEntity? match;
    for (final album in _localAlbums) {
      if (album.id == albumId) {
        match = album;
        break;
      }
    }
    if (match == null) return;
    setState(() {
      _selectedLocalAlbum = match;
      _loading = true;
    });
    await _loadLocalPhotos();
    if (!mounted) return;
    _configureBackupInputs();
    _buildTimeline();
  }

  // ── Build ──

  /// The reason a tile's "!" stands for, with 重试.
  Future<void> _showBackupIssue(
      String assetId, BackupIssue issue, bool isVideo) {
    return showBackupIssueSheet(
      context,
      issue: issue,
      isVideo: isVideo,
      onRetry: () => _retryBackupIssues([assetId]),
    );
  }

  /// Everything a run gave up on (the header's 「K 项未能备份 · 查看」).
  Future<void> _showBackupIssues() async {
    final backup = _backup;
    if (backup == null) return;
    final entries = <BackupIssueEntry>[
      for (final asset in backup.issueAssets)
        if (backup.issueFor(asset.id) != null)
          BackupIssueEntry(
            assetId: asset.id,
            label: (asset.title?.isNotEmpty ?? false)
                ? asset.title!
                : DateFormat('yyyy年M月d日 HH:mm').format(asset.createDateTime),
            isVideo: asset.type == AssetType.video,
            issue: backup.issueFor(asset.id)!,
          ),
    ];
    if (entries.isEmpty) return;
    await showBackupIssuesListSheet(
      context,
      entries: entries,
      onRetry: (id) => _retryBackupIssues([id]),
      onRetryAll: () =>
          _retryBackupIssues([for (final e in entries) e.assetId]),
    );
  }

  /// Clear the recorded reasons and back these items up first: next in the
  /// running backup, or in a run started now.
  Future<void> _retryBackupIssues(List<String> assetIds) async {
    final backup = _backup;
    if (backup == null) return;
    var queued = true;
    // Retried in reverse so the first asked ends up first in the queue.
    for (final id in assetIds.reversed) {
      queued = await backup.retryAsset(id) && queued;
    }
    if (!mounted) return;
    setState(() {});
    if (!queued &&
        !backup.isBackingUp &&
        !Platform.isAndroid &&
        _backupEnabled &&
        _serverOnline) {
      unawaited(backup.startBackup());
    }
  }

  Widget _buildLibraryHeader({String? relayWarning}) {
    final immersive = _libraryHeaderImmersive;
    final dateText = _dateRangeText.isNotEmpty
        ? _dateRangeText
        : DateFormat('M月d日').format(DateTime.now());

    final header = Container(
      // The title row is 52 high, right under the status bar, as in the
      // design; the scrolling content starts 10 below it
      // (homeLibraryHeaderExtent).
      padding: EdgeInsets.fromLTRB(
        20,
        MediaQuery.of(context).padding.top,
        16,
        immersive ? 10 : 0,
      ),
      decoration: BoxDecoration(
        // At rest the header sits on the plain background; scrolled, it is
        // frosted glass over the photos, so the title keeps its contrast
        // whatever is underneath.
        color: immersive ? PbColors.bg.withValues(alpha: 0.78) : PbColors.bg,
        border: immersive
            ? const Border(bottom: BorderSide(color: PbColors.hairline))
            : null,
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            height: 52,
            child: Row(
              children: [
                const Expanded(
                  child: Text(
                    '图片',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      color: PbColors.text,
                      fontSize: homeLibraryTitleFontSize,
                      height: 38 / homeLibraryTitleFontSize,
                      fontWeight: FontWeight.w700,
                      letterSpacing: 0.5,
                    ),
                  ),
                ),
                const SizedBox(width: 10),
                if (!_selecting)
                  _GlassIconButton(
                    icon: Icons.check_circle_outline_rounded,
                    semanticLabel: '选择',
                    onTap: _enterSelection,
                  ),
                if (!_selecting) const SizedBox(width: 8),
                _GlassIconButton(
                  icon: Icons.search_rounded,
                  semanticLabel: '搜索',
                  selected: _searchActive || _searchQuery.isNotEmpty,
                  onTap: _toggleSearch,
                ),
                const SizedBox(width: 8),
                _GlassIconButton(
                  icon: sortOrderIcon(_sortOrder),
                  semanticLabel: '排序',
                  selected: _sortOrder != PhotoTimelineSortOrder.newestFirst,
                  onTap: _chooseSortOrder,
                ),
                const SizedBox(width: 8),
                _GlassIconButton(
                  icon: Icons.photo_album_rounded,
                  semanticLabel: '相册',
                  onTap: _showAlbumPicker,
                ),
              ],
            ),
          ),
          // Scrolled past the day headings: which days are on screen.
          if (immersive)
            Text(
              dateText,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                color: PbColors.text2,
                fontSize: 13,
                height: 18 / 13,
                fontWeight: FontWeight.w600,
                letterSpacing: 0,
              ),
            ),
          if (_searchActive) ...[
            const SizedBox(height: 4),
            _LibrarySearchField(
              initialValue: _searchQuery,
              onChanged: _setSearchQuery,
              onClear: () => _setSearchQuery(''),
            ),
          ],
          // Backup is about to stop, or has (the relay certificate, or the
          // node's 移动硬盘): say so here instead of failing silently.
          if (relayWarning != null) ...[
            const SizedBox(height: 4),
            RelayCertBanner(text: relayWarning),
          ],
        ],
      ),
    );

    return Positioned(
      top: 0,
      left: 0,
      right: 0,
      child: immersive
          // Blur only while scrolled: at rest the header sits on the plain
          // background and a backdrop filter would cost a save layer for
          // nothing.
          ? ClipRect(
              child: BackdropFilter(
                filter: ImageFilter.blur(sigmaX: 22, sigmaY: 22),
                child: header,
              ),
            )
          : header,
    );
  }

  /// The backup status card above the grid (design: PhoneMain, PhoneBackingUp,
  /// PhoneOffline): what the header's progress line used to say, as a card.
  /// Null when no node is chosen, or while the first check of it is still
  /// out and there is nothing to say yet.
  Widget? _buildStatusCard() {
    final url = _serverUrl;
    if (url == null || url.isEmpty) return null;
    final backup = _backup;
    final issueCount = backup?.issueCount ?? 0;
    // Items a run gave up on, so N/M is never left unexplained.
    final issues = issueCount > 0
        ? BackupIssuesSummaryLink(
            count: issueCount,
            onTap: _showBackupIssues,
          )
        : null;
    final done = backup?.backedUpLibraryCount ?? 0;
    final target = backup?.backupTargetCount ?? 0;

    if (_isAnyBackupRunning) {
      final current = backup?.currentAsset?.title ?? backup?.currentFile;
      final fraction = target > 0 ? (done / target).clamp(0.0, 1.0) : null;
      return _BackupStatusCard(
        tone: _StatusTone.active,
        title: '正在备份到家里',
        subtitle: backup == null
            ? null
            : ValueListenableBuilder<double?>(
                // An original downloading from iCloud says so, instead of a
                // count that doesn't move for minutes.
                valueListenable: backup.icloudDownloadProgress,
                builder: (_, download, __) => _StatusLine(
                  download != null
                      ? '从 iCloud 下载原件 ${(download * 100).round()}%'
                      // Current-library completeness. backedUpLibraryCount
                      // only counts current assets (not motion-clip ids or
                      // deleted photos), so it never exceeds the total.
                      : done >= target
                          ? '已全部备份'
                          : '已完成 $done / $target 项',
                ),
              ),
        progress: fraction,
        detail: current == null && fraction == null
            ? null
            : Row(
                children: [
                  Expanded(
                    child: Text(
                      current ?? '',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: _statusMono(PbColors.text2),
                    ),
                  ),
                  if (fraction != null)
                    Text('${(fraction * 100).floor()}%',
                        style: _statusMono(PbColors.cyan)),
                ],
              ),
        footer: issues,
      );
    }

    if (!_serverChecked) return null;

    if (!_serverOnline) {
      final waiting = backup != null && target > done ? target - done : 0;
      return _BackupStatusCard(
        tone: _StatusTone.offline,
        title: '家里的节点离线了',
        badge: '离线',
        subtitle:
            _StatusLine(waiting > 0 ? '$waiting 项等待备份，照片仍保存在手机里' : '照片仍保存在手机里'),
        footer: issues,
      );
    }

    if (backup != null && target > 0 && done >= target) {
      return _BackupStatusCard(
        tone: _StatusTone.ok,
        title: '全部已备份到家里',
        subtitle: _StatusLine(
            '${NumberFormat.decimalPattern().format(target)} 项 · 在线'),
        footer: issues,
      );
    }

    // On line and idle with work left: automatic backup is off, or a run
    // stopped short (a 移动硬盘 warning or failed items say why).
    return _BackupStatusCard(
      tone: _StatusTone.idle,
      title: '自动备份',
      subtitle: _StatusLine(_backupEnabled && backup != null && target > 0
          ? '已完成 $done / $target 项'
          : nodesAutoBackupSubtitle(enabled: _backupEnabled, hasServer: true)),
      footer: issues,
    );
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      body: _buildPhotosTab(),
    );
  }

  // ── Tab 1: Photos ──
  Widget _buildPhotosTab() {
    if (_loading) {
      return const Center(
          child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          CircularProgressIndicator(color: PbColors.amber),
          SizedBox(height: 16),
          Text('正在读取相册...', style: TextStyle(color: PbColors.text2))
        ],
      ));
    }
    if (_permissionDenied) {
      return _withNodeWarning(Center(
          child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          const Icon(Icons.photo_library_outlined,
              size: 72, color: PbColors.text3),
          const SizedBox(height: 16),
          const Text(
            '需要相册访问权限',
            style: TextStyle(fontSize: 18, color: PbColors.text),
          ),
          const SizedBox(height: 8),
          const Text(
            '请在设置中允许任我存访问照片',
            style: TextStyle(color: PbColors.text2),
          ),
          const SizedBox(height: 24),
          FilledButton(
              onPressed: () => PhotoManager.openSetting(),
              child: const Text('打开设置')),
        ],
      )));
    }
    return _timeline.isEmpty && _assets.isEmpty ? _buildEmpty() : _buildGrid();
  }

  Widget _buildEmpty() => _withNodeWarning(const Center(
          child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.photo_library_outlined, size: 72, color: PbColors.text3),
          SizedBox(height: 16),
          Text('相册是空的', style: TextStyle(fontSize: 18, color: PbColors.text2)),
        ],
      )));

  /// A row of tiles is this much taller than a tile: the gap under it.
  static const double _tileGap = 4;

  /// A day's heading: 20 above, a 24 line, 10 below.
  static const double _headingExtent = 54;

  /// The grid's sides.
  static const double _gridInset = 12;

  double _tileSize(double width) =>
      (width - 2 * _gridInset - (_columns - 1) * _tileGap) / _columns;

  List<_GridLine>? _lines;
  List<TimelinePhoto>? _linesTimeline;
  int _linesColumns = 0;
  PhotoTimelineSortOrder? _linesOrder;

  /// The grid as lines — a day's heading, then its rows — rebuilt only when
  /// the timeline, the column count or the order changes. Sorted by size,
  /// days are scattered, so it is rows only.
  List<_GridLine> _gridLinesFor(List<TimelinePhoto> photos) {
    if (identical(photos, _linesTimeline) &&
        _linesColumns == _columns &&
        _linesOrder == _sortOrder) {
      return _lines!;
    }
    _lines = _buildGridLines(photos, _columns,
        byDay: _sortOrder != PhotoTimelineSortOrder.largestFirst);
    _linesTimeline = photos;
    _linesColumns = _columns;
    _linesOrder = _sortOrder;
    return _lines!;
  }

  static const _weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'];

  /// A day heading's labels: the date, and 今天/昨天 or the weekday.
  (String, String) _dayLabels(DateTime day) {
    final now = DateTime.now();
    final ago = DateTime.utc(now.year, now.month, now.day)
        .difference(DateTime.utc(day.year, day.month, day.day))
        .inDays;
    final date =
        DateFormat(day.year == now.year ? 'M月d日' : 'yyyy年M月d日').format(day);
    return (
      date,
      switch (ago) {
        0 => '今天',
        1 => '昨天',
        _ => _weekdays[day.weekday - 1],
      },
    );
  }

  Widget _buildDayHeading(_GridLine line) {
    final (date, weekday) = _dayLabels(line.day!);
    return Padding(
      padding: const EdgeInsets.fromLTRB(20, 20, 20, 10),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.baseline,
        textBaseline: TextBaseline.alphabetic,
        children: [
          Text(
            date,
            style: const TextStyle(
              color: PbColors.text,
              fontSize: homeLibraryDateFontSize,
              height: 24 / homeLibraryDateFontSize,
              fontWeight: FontWeight.w700,
              letterSpacing: 0,
            ),
          ),
          const SizedBox(width: 8),
          Text(
            weekday,
            style: const TextStyle(color: PbColors.text3, fontSize: 13),
          ),
          const Spacer(),
          Text(
            '${line.end - line.start} 项',
            style: _statusMono(PbColors.text3, size: 12),
          ),
        ],
      ),
    );
  }

  Widget _buildGrid() {
    final photos = _timeline;
    final relayWarning = _nodeWarning;
    final headerExtent = homeLibraryHeaderExtent(
      topPadding: MediaQuery.of(context).padding.top,
      searchActive: _searchActive,
      relayWarning: relayWarning != null,
    );
    final lines = _gridLinesFor(photos);
    final card = _buildStatusCard();

    return Listener(
      onPointerDown: _onPointerDown,
      onPointerMove: _onPointerMove,
      onPointerUp: _onPointerUp,
      onPointerCancel: _onPointerCancel,
      child: Stack(
        children: [
          CustomScrollView(
            controller: _scrollController,
            slivers: [
              SliverToBoxAdapter(child: SizedBox(height: headerExtent)),
              if (card != null)
                SliverToBoxAdapter(
                  child: Padding(
                    key: _statusCardKey,
                    padding: const EdgeInsets.symmetric(horizontal: 16),
                    child: card,
                  ),
                ),
              SliverVariedExtentList.builder(
                itemCount: lines.length,
                itemExtentBuilder: (i, dimensions) => i >= lines.length
                    ? null
                    : lines[i].isHeading
                        ? _headingExtent
                        : _tileSize(dimensions.crossAxisExtent) + _tileGap,
                itemBuilder: (ctx, i) {
                  final line = lines[i];
                  if (line.isHeading) return _buildDayHeading(line);
                  final tile = _tileSize(MediaQuery.sizeOf(ctx).width);
                  return Padding(
                    padding: const EdgeInsets.symmetric(horizontal: _gridInset),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        for (var j = line.start; j < line.end; j++) ...[
                          if (j > line.start) const SizedBox(width: _tileGap),
                          SizedBox.square(
                            dimension: tile,
                            child: _buildTile(photos, j),
                          ),
                        ],
                      ],
                    ),
                  );
                },
              ),
              const SliverToBoxAdapter(child: SizedBox(height: 124)),
            ],
          ),
          _buildLibraryHeader(relayWarning: relayWarning),
          if (_selecting) _buildSelectionBar(),
        ],
      ),
    );
  }

  Widget _buildTile(List<TimelinePhoto> photos, int i) {
    // Upload ring: shown while a tile's asset is actually still
    // uploading. On the foreground path the current item shows real
    // byte progress; items handed to the iOS background session show a
    // spinning (indeterminate) ring until the native session confirms
    // them — so the ring only clears when the item is truly stored,
    // then the tile drops its waiting arrow.
    final tp = photos[i];
    // The current tile listens to byte progress on its own, so the
    // grid is not rebuilt for every chunk sent.
    ValueListenable<double>? uploadProgress;
    var inFlight = false;
    BackupIssue? issue;
    final id = tp.localAsset?.id;
    if (_backup != null && id != null && !_backup!.isBackedUp(id)) {
      if (_backup!.isBackingUp && _backup!.currentAsset?.id == id) {
        uploadProgress = _backup!.uploadProgress;
      } else if (_backup!.isInFlight(id)) {
        inFlight = true; // indeterminate spinner (background queue)
      }
      // A run gave up on it: a "!" that says why.
      final recorded = _backup!.issueFor(id);
      if (showBackupIssueBadge(
        issue: recorded,
        backedUp: false,
        uploading: uploadProgress != null || inFlight,
      )) {
        issue = recorded;
      }
    }
    // A burst is the phone's when the photo is still on the phone,
    // and the node's when only the node has it.
    final remoteRep = tp.source == PhotoSource.remoteOnly &&
            (tp.serverPhoto?.isBurstRepresentative ?? false)
        ? tp.serverPhoto
        : null;
    final burstCount = remoteRep != null
        ? remoteRep.burstCount
        : id != null && (_burstIndex?.isRepresentative(id) ?? false)
            ? _burstIndex!.membersOf(id).length
            : 0;
    final documentKind = id != null ? _documentIndex?.kindOf(id) : null;
    final identity = homeTimelinePhotoIdentity(photos[i]);
    final isSelected = _selectedIds.contains(identity);
    return GestureDetector(
      onTap: () => _selecting ? _toggleSelected(identity) : _openPhoto(i),
      onLongPress: () {
        if (!_selecting) _enterSelection();
        _toggleSelected(identity);
      },
      child: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: _PhotoTile(
          key: ValueKey(homeTimelinePhotoIdentity(photos[i])),
          photo: photos[i],
          serverUrl: _serverUrl,
          deviceId: _deviceId,
          uploadProgress: uploadProgress,
          inFlight: inFlight,
          backupIssue: issue,
          onBackupIssueTap: issue != null && id != null
              ? () => _showBackupIssue(id, issue!, tp.isVideo)
              : null,
          burstCount: burstCount,
          onBurstTap: burstCount > 1
              ? remoteRep != null
                  ? () => _showRemoteBurstGroup(remoteRep)
                  : id != null
                      ? () => _showBurstGroup(id)
                      : null
              : null,
          documentKind: documentKind,
          selecting: _selecting,
          selected: isSelected,
        ),
      ),
    );
  }

  /// Bottom bar for multi-select, in place of the app's navigation while it is
  /// open — laid out like the iOS Photos picker: select-all on the left, the
  /// count in the middle, delete on the right.
  Widget _buildSelectionBar() {
    final summary = summarizeSelection(
      _selectedPhotos,
      backedUpAssetIds: _backup?.backedUpIds ?? const {},
      burstExtras: _burstExtrasByRepresentative(),
      protectedIds: _protectedIds,
    );
    final allDeletable = _deletableInView.length;
    final allSelected = allDeletable > 0 && _selectedIds.length >= allDeletable;

    return Positioned(
      left: 0,
      right: 0,
      bottom: 0,
      child: Container(
        padding: const EdgeInsets.fromLTRB(12, 10, 12, 26),
        decoration: BoxDecoration(
          color: PbColors.surface.withValues(alpha: 0.97),
          border: const Border(top: BorderSide(color: PbColors.hairline)),
        ),
        child: SafeArea(
          top: false,
          child: Row(
            children: [
              TextButton(
                onPressed: allDeletable == 0 ? null : _selectAllDeletable,
                child: Text(allSelected ? '取消全选' : '全选'),
              ),
              Expanded(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(
                      _selectedIds.isEmpty
                          ? '选择项目'
                          : '已选择 ${_selectedIds.length} 项',
                      style: const TextStyle(
                          color: PbColors.text, fontWeight: FontWeight.w600),
                    ),
                    if (summary.hasDeletable)
                      Text('可释放 ${formatBytes(summary.freedBytes)}',
                          style: const TextStyle(
                              color: PbColors.text2, fontSize: 12)),
                  ],
                ),
              ),
              IconButton(
                key: const ValueKey('selection-add-to-album'),
                onPressed: _selectedIds.isEmpty ? null : _addSelectedToAlbum,
                icon: const Icon(Icons.add_photo_alternate_outlined),
                color: PbColors.amber,
                tooltip: '加到相册',
              ),
              IconButton(
                onPressed: summary.hasDeletable ? _deleteSelected : null,
                icon: const Icon(Icons.delete_outline_rounded),
                color: PbColors.coral,
                tooltip: '删除',
              ),
              TextButton(onPressed: _exitSelection, child: const Text('完成')),
            ],
          ),
        ),
      ),
    );
  }
}

/// One line of the photo grid: a day's heading, or a row of tiles.
class _GridLine {
  const _GridLine.heading(this.start, this.end, DateTime this.day)
      : isHeading = true;
  const _GridLine.row(this.start, this.end)
      : isHeading = false,
        day = null;

  final bool isHeading;

  /// Indices into the timeline, end exclusive: a heading spans its day.
  final int start;
  final int end;
  final DateTime? day;
}

List<_GridLine> _buildGridLines(List<TimelinePhoto> photos, int columns,
    {required bool byDay}) {
  final lines = <_GridLine>[];
  void rows(int start, int end) {
    for (var i = start; i < end; i += columns) {
      lines.add(_GridLine.row(i, i + columns < end ? i + columns : end));
    }
  }

  if (!byDay) {
    rows(0, photos.length);
    return lines;
  }
  var start = 0;
  while (start < photos.length) {
    final d = photos[start].displayDate.toLocal();
    final day = DateTime(d.year, d.month, d.day);
    var end = start + 1;
    while (end < photos.length) {
      final e = photos[end].displayDate.toLocal();
      if (e.year != day.year || e.month != day.month || e.day != day.day) {
        break;
      }
      end++;
    }
    lines.add(_GridLine.heading(start, end, day));
    rows(start, end);
    start = end;
  }
  return lines;
}

TextStyle _statusMono(Color color, {double size = 11.5}) => TextStyle(
      fontFamily: PbFonts.mono,
      fontFamilyFallback: PbFonts.phoneMonoFallback,
      fontSize: size,
      height: 16 / 11.5,
      color: color,
      letterSpacing: 0,
    );

enum _StatusTone { ok, active, offline, idle }

/// The card's second line, in text2.
class _StatusLine extends StatelessWidget {
  const _StatusLine(this.text);

  final String text;

  @override
  Widget build(BuildContext context) => Text(
        text,
        maxLines: 2,
        overflow: TextOverflow.ellipsis,
        style: const TextStyle(
          color: PbColors.text2,
          fontSize: 12.5,
          height: 18 / 12.5,
          letterSpacing: 0,
        ),
      );
}

/// The status card of the phone boards. All backed up and backing up glow
/// amber; offline is coral-edged with a dashed home; idle is a plain
/// surface card.
class _BackupStatusCard extends StatelessWidget {
  const _BackupStatusCard({
    required this.tone,
    required this.title,
    this.badge,
    this.subtitle,
    this.progress,
    this.detail,
    this.footer,
  });

  final _StatusTone tone;
  final String title;

  /// A coral chip beside the title (离线).
  final String? badge;
  final Widget? subtitle;

  /// 0..1 for the cyan bar.
  final double? progress;

  /// The mono line under the bar: current file and percentage.
  final Widget? detail;

  /// 「K 项未能备份 · 查看」, when there are such items.
  final Widget? footer;

  @override
  Widget build(BuildContext context) {
    final glow = tone == _StatusTone.ok || tone == _StatusTone.active;
    final Widget icon;
    switch (tone) {
      case _StatusTone.ok:
      case _StatusTone.active:
        icon = Container(
          width: 46,
          height: 46,
          decoration: BoxDecoration(
            // The amber tint over the card, opaque, so the glow around it
            // does not show through.
            color: Color.alphaBlend(
                PbColors.amberTint,
                Color.alphaBlend(
                    PbColors.amber.withValues(alpha: 0.16), PbColors.surface)),
            shape: BoxShape.circle,
            boxShadow: [
              BoxShadow(
                color: PbColors.amber.withValues(alpha: 0.35),
                blurRadius: 24,
              ),
            ],
          ),
          alignment: Alignment.center,
          child: const PbGlyph(PbGlyphShape.home, color: PbColors.amber),
        );
      case _StatusTone.offline:
        icon = const CustomPaint(
          painter: _DashedCirclePainter(),
          child: SizedBox.square(
            dimension: 46,
            child: Center(
              child: PbGlyph(PbGlyphShape.homeHollow, color: PbColors.text3),
            ),
          ),
        );
      case _StatusTone.idle:
        icon = Container(
          width: 46,
          height: 46,
          decoration: const BoxDecoration(
            color: PbColors.surface2,
            shape: BoxShape.circle,
          ),
          alignment: Alignment.center,
          child: const PbGlyph(PbGlyphShape.home, color: PbColors.text2),
        );
    }

    final radius = BorderRadius.circular(PbRadii.card);
    return Container(
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: radius,
        border: Border.all(
          color: switch (tone) {
            _StatusTone.ok || _StatusTone.active => PbColors.amberTintBorder,
            _StatusTone.offline => PbColors.coralBorder,
            _StatusTone.idle => PbColors.hairline,
          },
        ),
      ),
      child: DecoratedBox(
        // The amber glow from the top-left corner, an ellipse as wide as
        // the card (radial-gradient(140% 160% at 0 0) in the design).
        decoration: BoxDecoration(
          borderRadius: radius,
          gradient: glow
              ? RadialGradient(
                  center: Alignment.topLeft,
                  radius: 1.6,
                  colors: [
                    PbColors.amber.withValues(alpha: 0.20),
                    PbColors.amber.withValues(alpha: 0),
                  ],
                  stops: const [0, 0.58],
                  transform: const _WidenGlow(),
                )
              : null,
        ),
        child: Padding(
          padding: const EdgeInsets.all(13),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  icon,
                  const SizedBox(width: 14),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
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
                                  fontSize: 16,
                                  height: 22 / 16,
                                  fontWeight: FontWeight.w700,
                                  letterSpacing: 0,
                                ),
                              ),
                            ),
                            if (badge != null) ...[
                              const SizedBox(width: 8),
                              Container(
                                height: 20,
                                padding:
                                    const EdgeInsets.symmetric(horizontal: 8),
                                alignment: Alignment.center,
                                decoration: BoxDecoration(
                                  color: PbColors.coral.withValues(alpha: 0.14),
                                  borderRadius: BorderRadius.circular(10),
                                ),
                                child: Text(
                                  badge!,
                                  style: const TextStyle(
                                    color: PbColors.coral,
                                    fontSize: 11,
                                    fontWeight: FontWeight.w600,
                                  ),
                                ),
                              ),
                            ],
                          ],
                        ),
                        if (subtitle != null) ...[
                          const SizedBox(height: 3),
                          subtitle!,
                        ],
                      ],
                    ),
                  ),
                ],
              ),
              if (progress != null) ...[
                const SizedBox(height: 12),
                Container(
                  height: 6,
                  decoration: BoxDecoration(
                    color: Colors.white.withValues(alpha: 0.09),
                    borderRadius: BorderRadius.circular(3),
                  ),
                  alignment: Alignment.centerLeft,
                  child: FractionallySizedBox(
                    widthFactor: progress!,
                    child: Container(
                      decoration: BoxDecoration(
                        color: PbColors.cyan,
                        borderRadius: BorderRadius.circular(3),
                        boxShadow: [
                          BoxShadow(
                            color: PbColors.cyan.withValues(alpha: 0.6),
                            blurRadius: 10,
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ],
              if (detail != null) ...[
                const SizedBox(height: 12),
                detail!,
              ],
              if (footer != null) ...[
                const SizedBox(height: 12),
                Align(alignment: Alignment.centerLeft, child: footer!),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Stretches the card's glow sideways: the radial gradient is sized by the
/// card's height, the design's ellipse is 140 % of its width.
class _WidenGlow extends GradientTransform {
  const _WidenGlow();

  @override
  Matrix4? transform(Rect bounds, {textDirection}) {
    if (bounds.height <= 0) return null;
    final sx = (1.4 * bounds.width) / (1.6 * bounds.height);
    return Matrix4.identity()
      ..translateByDouble(bounds.left, bounds.top, 0, 1)
      ..scaleByDouble(sx, 1, 1, 1)
      ..translateByDouble(-bounds.left, -bounds.top, 0, 1);
  }
}

/// The offline home's ring: surface2 inside a dashed edge.
class _DashedCirclePainter extends CustomPainter {
  const _DashedCirclePainter();

  @override
  void paint(Canvas canvas, Size size) {
    final center = size.center(Offset.zero);
    final radius = size.shortestSide / 2;
    canvas.drawCircle(center, radius, Paint()..color = PbColors.surface2);
    final dash = Paint()
      ..color = Colors.white.withValues(alpha: 0.22)
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5;
    const dashes = 18;
    const sweep = 2 * 3.141592653589793 / dashes;
    final rect = Rect.fromCircle(center: center, radius: radius - 0.75);
    for (var i = 0; i < dashes; i++) {
      canvas.drawArc(rect, i * sweep, sweep * 0.55, false, dash);
    }
  }

  @override
  bool shouldRepaint(_DashedCirclePainter old) => false;
}

class LocalCollectionsScreen extends StatefulWidget {
  final List<AssetPathEntity> albums;
  final String? selectedAlbumId;

  /// The backup server, where the 共享相册 are; null before one is picked.
  final ApiService? sharedApi;

  const LocalCollectionsScreen({
    super.key,
    required this.albums,
    required this.selectedAlbumId,
    this.sharedApi,
  });

  @override
  State<LocalCollectionsScreen> createState() => _LocalCollectionsScreenState();
}

class _LocalCollectionsScreenState extends State<LocalCollectionsScreen> {
  late Future<List<_LocalAlbumCardData>> _albumsFuture;

  @override
  void initState() {
    super.initState();
    _albumsFuture = _loadAlbums();
  }

  Future<List<_LocalAlbumCardData>> _loadAlbums() async {
    final cards = <_LocalAlbumCardData>[];
    for (final album in widget.albums) {
      final count = await album.assetCountAsync;
      AssetEntity? cover;
      if (count > 0) {
        final assets = await album.getAssetListRange(start: 0, end: 1);
        if (assets.isNotEmpty) cover = assets.first;
      }
      cards.add(_LocalAlbumCardData(
        album: album,
        title: album.isAll ? '全部图片' : album.name,
        count: count,
        cover: cover,
      ));
    }
    return cards;
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      body: SafeArea(
        bottom: false,
        child: FutureBuilder<List<_LocalAlbumCardData>>(
          future: _albumsFuture,
          builder: (context, snapshot) {
            final albums = snapshot.data ?? const <_LocalAlbumCardData>[];
            return CustomScrollView(
              slivers: [
                SliverToBoxAdapter(
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(20, 22, 20, 14),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const Expanded(
                          child: Align(
                            alignment: Alignment.centerLeft,
                            child: FittedBox(
                              fit: BoxFit.scaleDown,
                              child: Text(
                                'Collections',
                                maxLines: 1,
                                style: TextStyle(
                                  color: PbColors.text,
                                  fontSize: homeCollectionsTitleFontSize,
                                  height: 1,
                                  fontWeight: FontWeight.w700,
                                  letterSpacing: 0,
                                ),
                              ),
                            ),
                          ),
                        ),
                        _CollectionsCircleButton(
                          icon: Icons.more_horiz_rounded,
                          onTap: () {},
                        ),
                        const SizedBox(width: 8),
                        _CollectionsCircleButton(
                          icon: Icons.close_rounded,
                          onTap: () => Navigator.of(context).pop(),
                        ),
                      ],
                    ),
                  ),
                ),
                if (widget.sharedApi != null)
                  SliverToBoxAdapter(
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(20, 0, 20, 18),
                      child: PbSurfaceCard(
                        child: PbSettingRow(
                          key: const ValueKey('collections-shared'),
                          icon: Icons.group_rounded,
                          title: '共享相册',
                          subtitle: '和其他用户一起看、一起添加照片',
                          trailing: const PbChevron(),
                          onTap: () => Navigator.of(context).push(
                            MaterialPageRoute(
                              builder: (_) =>
                                  AlbumsScreen(api: widget.sharedApi!),
                            ),
                          ),
                        ),
                      ),
                    ),
                  ),
                if (snapshot.connectionState != ConnectionState.done)
                  const SliverFillRemaining(
                    child: Center(child: CircularProgressIndicator()),
                  )
                else if (albums.isEmpty)
                  const SliverFillRemaining(
                    child: Center(
                      child: Text('没有可用相册',
                          style: TextStyle(color: PbColors.text2)),
                    ),
                  )
                else
                  SliverList.list(
                    children: [
                      _CollectionsAlbumSection(
                        title: 'Albums',
                        albums: albums,
                        selectedAlbumId: widget.selectedAlbumId,
                      ),
                      const SizedBox(height: 128),
                    ],
                  ),
              ],
            );
          },
        ),
      ),
    );
  }
}

class _LocalAlbumCardData {
  final AssetPathEntity album;
  final String title;
  final int count;
  final AssetEntity? cover;

  const _LocalAlbumCardData({
    required this.album,
    required this.title,
    required this.count,
    this.cover,
  });
}

class _CollectionsAlbumSection extends StatelessWidget {
  final String title;
  final List<_LocalAlbumCardData> albums;
  final String? selectedAlbumId;

  const _CollectionsAlbumSection({
    required this.title,
    required this.albums,
    required this.selectedAlbumId,
  });

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 30),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 10, 20, 12),
            child: Row(
              children: [
                Text(
                  title,
                  style: const TextStyle(
                    color: PbColors.text,
                    fontSize: homeCollectionsSectionFontSize,
                    fontWeight: FontWeight.w700,
                    height: 1,
                    letterSpacing: 0,
                  ),
                ),
                const SizedBox(width: 7),
                const Icon(Icons.chevron_right_rounded,
                    color: PbColors.text3, size: 28),
              ],
            ),
          ),
          SizedBox(
            height: homeCollectionsCardHeight,
            child: ListView.separated(
              padding: const EdgeInsets.symmetric(horizontal: 20),
              scrollDirection: Axis.horizontal,
              itemCount: albums.length,
              separatorBuilder: (_, __) => const SizedBox(width: 12),
              itemBuilder: (context, index) {
                final album = albums[index];
                return _CollectionsAlbumCard(
                  data: album,
                  selected: album.album.id == selectedAlbumId,
                  onTap: () => Navigator.of(context).pop(album.album.id),
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}

class _CollectionsAlbumCard extends StatelessWidget {
  final _LocalAlbumCardData data;
  final bool selected;
  final VoidCallback onTap;

  const _CollectionsAlbumCard({
    required this.data,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return Semantics(
      button: true,
      label: '${data.title} ${data.count} 项',
      child: GestureDetector(
        onTap: onTap,
        child: SizedBox(
          width: homeCollectionsCardWidth,
          child: ClipRRect(
            borderRadius: BorderRadius.circular(PbRadii.row),
            child: Stack(
              fit: StackFit.expand,
              children: [
                _LocalAlbumCover(asset: data.cover),
                DecoratedBox(
                  decoration: BoxDecoration(
                    gradient: LinearGradient(
                      begin: Alignment.topCenter,
                      end: Alignment.bottomCenter,
                      colors: [
                        Colors.transparent,
                        PbColors.bg.withValues(alpha: 0.72),
                      ],
                    ),
                  ),
                ),
                if (selected)
                  const Positioned(
                    top: 8,
                    right: 8,
                    child: Icon(Icons.check_circle_rounded,
                        color: PbColors.amber, size: 24),
                  ),
                Positioned(
                  left: 10,
                  right: 10,
                  bottom: 10,
                  child: Text(
                    data.title,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                      color: PbColors.text,
                      fontSize: 16,
                      fontWeight: FontWeight.w700,
                      height: 1.08,
                      letterSpacing: 0,
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _LocalAlbumCover extends StatelessWidget {
  final AssetEntity? asset;

  const _LocalAlbumCover({this.asset});

  @override
  Widget build(BuildContext context) {
    final localAsset = asset;
    if (localAsset == null) {
      return const ColoredBox(
        color: PbColors.surface2,
        child:
            Icon(Icons.photo_library_rounded, color: PbColors.text3, size: 36),
      );
    }

    return FutureBuilder<Uint8List?>(
      future: localAsset.thumbnailDataWithSize(
        const ThumbnailSize.square(360),
        quality: 82,
      ),
      builder: (context, snapshot) {
        final data = snapshot.data;
        if (data == null) {
          return const ColoredBox(color: PbColors.surface2);
        }
        return Image.memory(data, fit: BoxFit.cover);
      },
    );
  }
}

class _CollectionsCircleButton extends StatelessWidget {
  final IconData icon;
  final VoidCallback onTap;

  const _CollectionsCircleButton({
    required this.icon,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return Material(
      color: PbColors.surface,
      shape: const CircleBorder(side: BorderSide(color: PbColors.hairline)),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: SizedBox(
          width: homeCollectionsCircleButtonSize,
          height: homeCollectionsCircleButtonSize,
          child: Icon(icon, color: PbColors.text, size: 22),
        ),
      ),
    );
  }
}

/// A 44 pt round header button on the surface color; amber while its mode
/// is on (search open, a sort other than newest first).
class _GlassIconButton extends StatelessWidget {
  final IconData icon;
  final String semanticLabel;
  final bool selected;
  final VoidCallback? onTap;

  const _GlassIconButton({
    required this.icon,
    required this.semanticLabel,
    this.selected = false,
    this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return Semantics(
      button: true,
      label: semanticLabel,
      child: Material(
        color: selected ? PbColors.amberTint : PbColors.surface,
        shape: CircleBorder(
          side: BorderSide(
            color: selected ? PbColors.amberTintBorder : PbColors.hairline,
          ),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          child: SizedBox.square(
            dimension: 44,
            child: Icon(icon,
                color: selected ? PbColors.amber : PbColors.text, size: 20),
          ),
        ),
      ),
    );
  }
}

class _LibrarySearchField extends StatefulWidget {
  final String initialValue;
  final ValueChanged<String> onChanged;
  final VoidCallback onClear;

  const _LibrarySearchField({
    required this.initialValue,
    required this.onChanged,
    required this.onClear,
  });

  @override
  State<_LibrarySearchField> createState() => _LibrarySearchFieldState();
}

class _LibrarySearchFieldState extends State<_LibrarySearchField> {
  late final TextEditingController _controller;

  @override
  void initState() {
    super.initState();
    _controller = TextEditingController(text: widget.initialValue);
    _controller.addListener(_refreshClearButton);
  }

  void _refreshClearButton() => setState(() {});

  @override
  void didUpdateWidget(covariant _LibrarySearchField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.initialValue != _controller.text) {
      _controller.text = widget.initialValue;
    }
  }

  @override
  void dispose() {
    _controller.removeListener(_refreshClearButton);
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final pill = OutlineInputBorder(
      borderRadius: BorderRadius.circular(22),
      borderSide: const BorderSide(color: PbColors.hairline),
    );
    return SizedBox(
      height: 44,
      child: TextField(
        controller: _controller,
        onChanged: widget.onChanged,
        textInputAction: TextInputAction.search,
        style: const TextStyle(
            color: PbColors.text, fontSize: 15, fontWeight: FontWeight.w600),
        decoration: InputDecoration(
          isDense: true,
          filled: true,
          fillColor: PbColors.surface,
          contentPadding: const EdgeInsets.symmetric(vertical: 12),
          hintText: '搜索名称',
          hintStyle: const TextStyle(color: PbColors.text3),
          prefixIcon:
              const Icon(Icons.search_rounded, color: PbColors.text2, size: 20),
          suffixIcon: _controller.text.isEmpty
              ? null
              : IconButton(
                  icon: const Icon(Icons.close_rounded, color: PbColors.text2),
                  onPressed: () {
                    _controller.clear();
                    widget.onClear();
                  },
                ),
          border: pill,
          enabledBorder: pill,
          focusedBorder: pill.copyWith(
              borderSide: const BorderSide(color: PbColors.amberTintBorder)),
        ),
      ),
    );
  }
}

// ─── Photo Tile (unified: local + remote) ───
class _PhotoTile extends StatefulWidget {
  final TimelinePhoto photo;
  final String? serverUrl;
  final String? deviceId;
  // Non-null only for the asset uploading right now: its byte progress (0..1,
  // 0 while preparing). Drives the ring drawn over this tile.
  final ValueListenable<double>? uploadProgress;

  /// Handed to the background queue and not yet confirmed: a spinning ring.
  final bool inFlight;

  /// Why a backup run gave up on this item; drawn as a "!" badge.
  final BackupIssue? backupIssue;
  final VoidCallback? onBackupIssueTap;

  /// Members in the burst this tile represents (0 or 1 when it is no burst).
  final int burstCount;
  final VoidCallback? onBurstTap;

  /// Set when the photo is a personal document kept on the phone.
  final DocumentKind? documentKind;

  /// Whether the grid is in multi-select mode, and whether this tile is picked.
  final bool selecting;
  final bool selected;
  const _PhotoTile(
      {super.key,
      required this.photo,
      this.serverUrl,
      this.deviceId,
      this.uploadProgress,
      this.inFlight = false,
      this.backupIssue,
      this.onBackupIssueTap,
      this.burstCount = 0,
      this.onBurstTap,
      this.documentKind,
      this.selecting = false,
      this.selected = false});
  @override
  State<_PhotoTile> createState() => _PhotoTileState();
}

class _PhotoTileState extends State<_PhotoTile> {
  Uint8List? _thumb;

  /// Set once the node has said it has no thumbnail for this photo, so the tile
  /// can stop showing a "loading" grey square forever.
  bool _missing = false;

  @override
  void initState() {
    super.initState();
    _primeFromCache();
    _loadThumb();
  }

  @override
  void didUpdateWidget(covariant _PhotoTile oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (homeTimelinePhotoIdentity(oldWidget.photo) !=
        homeTimelinePhotoIdentity(widget.photo)) {
      _thumb = null;
      _missing = false;
      _primeFromCache();
      _loadThumb();
    }
  }

  /// Paints an already-cached remote thumbnail on the very first frame. Without
  /// this every tile flashes grey on the way back up a scrolled grid.
  void _primeFromCache() {
    final id = widget.photo.serverPhoto?.id;
    if (id == null || widget.photo.localAsset != null) return;
    _thumb = RemoteThumbCache.instance.peek(id);
    _missing = _thumb == null && RemoteThumbCache.instance.knownMissing(id);
  }

  Future<void> _loadThumb() async {
    final tp = widget.photo;
    final identity = homeTimelinePhotoIdentity(tp);

    if (tp.localAsset != null) {
      final d = await tp.localAsset!
          .thumbnailDataWithSize(const ThumbnailSize(256, 256), quality: 85);
      if (mounted &&
          d != null &&
          homeTimelinePhotoIdentity(widget.photo) == identity) {
        setState(() => _thumb = d);
      }
      return;
    }

    // Remote-only: the node has the only copy. Go through the shared cache
    // rather than a per-tile HTTP request — see RemoteThumbCache for why.
    final serverId = tp.serverPhoto?.id;
    final url = widget.serverUrl;
    if (serverId == null || url == null || _thumb != null) return;
    // The node already told us it has no poster for this one; asking would
    // spend a slot in the batch to be told so again.
    if (tp.serverPhoto?.hasThumb != true) return;

    final d = await RemoteThumbCache.instance.get(
      serverId,
      baseUrl: url,
      headers: _photoRequestHeaders(widget.deviceId),
    );
    if (!mounted || homeTimelinePhotoIdentity(widget.photo) != identity) return;
    setState(() {
      _thumb = d;
      _missing = d == null && RemoteThumbCache.instance.knownMissing(serverId);
    });
  }

  @override
  Widget build(BuildContext context) {
    final tp = widget.photo;
    final isRemote = tp.source == PhotoSource.remoteOnly;
    final duration = tp.localAsset?.duration;

    return Stack(fit: StackFit.expand, children: [
      if (_thumb != null)
        Image.memory(_thumb!, fit: BoxFit.cover, gaplessPlayback: true)
      // A remote video with no poster gets a film-strip stand-in rather than a
      // blank square; a still just stays grey until its thumbnail arrives.
      else if (isRemote &&
          tp.isVideo &&
          (_missing || tp.serverPhoto?.hasThumb != true))
        _RemoteVideoPlaceholder(photo: tp)
      else
        const ColoredBox(color: PbColors.surface2),
      // Video: a play mark, and its length when the phone knows it.
      if (tp.isVideo)
        Positioned(
          left: 5,
          bottom: 5,
          child: _TilePill(
            padding: const EdgeInsets.fromLTRB(5, 0, 6, 0),
            children: [
              const PbGlyph(PbGlyphShape.play, size: 8, color: PbColors.text),
              if (duration != null) Text(_fd(duration), style: _pillText),
            ],
          ),
        ),
      // Bottom-right badge, marking what is not simply backed up: still
      // only on the phone (an arrow: waiting for backup), or only on the
      // node (a monitor: from another device). A synced photo, the usual
      // case, is left clean.
      if (tp.source == PhotoSource.localOnly &&
          widget.backupIssue == null &&
          widget.uploadProgress == null &&
          !widget.inFlight)
        const Positioned(
          bottom: 5,
          right: 5,
          child: _TileDot(
            child: PbGlyph(PbGlyphShape.upload,
                size: 12, color: PbColors.text2, strokeWidth: 2.4),
          ),
        ),
      if (tp.serverPhoto?.isOthers ?? false)
        Positioned(
            bottom: 5,
            right: 5,
            child: PhotoOwnerTag(tp.serverPhoto!.ownerName))
      else if (tp.source == PhotoSource.remoteOnly)
        const Positioned(
          bottom: 5,
          right: 5,
          child: _TileDot(
            child: Icon(Icons.desktop_windows_rounded,
                color: PbColors.cyan, size: 11),
          ),
        ),
      // Burst: one tile stands for several near-identical shots. The chip
      // opens the group so any of them can be kept on its own.
      if (widget.burstCount > 1)
        Positioned(
          top: 5,
          right: 5,
          child: GestureDetector(
            onTap: widget.onBurstTap,
            child: _TilePill(
              children: [
                const PbGlyph(PbGlyphShape.burst,
                    size: 10, color: PbColors.text, strokeWidth: 2.4),
                Text('${widget.burstCount}', style: _pillText),
              ],
            ),
          ),
        ),
      // Not backed up, and a run said why: tap for the reason and 重试.
      // Such a tile is neither synced nor the node's, so the corner is free.
      if (widget.backupIssue != null && !widget.selecting)
        Positioned(
          bottom: 1,
          right: 1,
          child: BackupIssueBadge(onTap: widget.onBackupIssueTap),
        ),
      // Personal document: stays on the phone whatever else is freed.
      if (widget.documentKind != null)
        Positioned(
          top: 5,
          left: 5,
          child: _TilePill(
            children: [
              const Icon(Icons.shield_rounded, color: PbColors.amber, size: 11),
              Text(widget.documentKind!.label,
                  style: _pillText.copyWith(
                      fontFamily: PbFonts.phoneText,
                      fontWeight: FontWeight.w600)),
            ],
          ),
        ),
      if (widget.selecting)
        Positioned.fill(
          child: IgnorePointer(
            child: Container(
              color: widget.selected
                  ? PbColors.bg.withValues(alpha: 0.35)
                  : Colors.transparent,
              alignment: Alignment.bottomRight,
              padding: const EdgeInsets.all(5),
              child: Icon(
                widget.selected
                    ? Icons.check_circle_rounded
                    : Icons.circle_outlined,
                size: 20,
                color: widget.selected
                    ? PbColors.amber
                    : Colors.white.withValues(alpha: 0.85),
              ),
            ),
          ),
        ),
      // Upload ring: shown over the asset currently being backed up.
      if (widget.uploadProgress != null || widget.inFlight)
        Positioned.fill(
          child: Container(
            decoration: BoxDecoration(
              color: PbColors.bg.withValues(alpha: 0.5),
              borderRadius: BorderRadius.circular(8),
              border: Border.all(color: PbColors.cyan, width: 1.5),
            ),
            alignment: Alignment.center,
            child: SizedBox.square(
              dimension: 30,
              child: widget.uploadProgress == null
                  ? _ring(null)
                  : ValueListenableBuilder<double>(
                      valueListenable: widget.uploadProgress!,
                      builder: (_, value, __) =>
                          _ring(value <= 0 ? null : value),
                    ),
            ),
          ),
        ),
    ]);
  }

  Widget _ring(double? value) => CircularProgressIndicator(
        value: value,
        strokeWidth: 3,
        strokeCap: StrokeCap.round,
        backgroundColor: Colors.white.withValues(alpha: 0.22),
        valueColor: const AlwaysStoppedAnimation(PbColors.cyan),
      );

  String _fd(int s) => '${s ~/ 60}:${(s % 60).toString().padLeft(2, '0')}';
}

/// The numbers on a tile's pills, in mono.
const TextStyle _pillText = TextStyle(
  fontFamily: PbFonts.mono,
  fontFamilyFallback: PbFonts.phoneMonoFallback,
  color: PbColors.text,
  fontSize: 10,
  height: 1.2,
  fontWeight: FontWeight.w500,
  letterSpacing: 0,
);

/// A dark translucent pill over a photo: an icon and a number.
class _TilePill extends StatelessWidget {
  const _TilePill({
    required this.children,
    this.padding = const EdgeInsets.symmetric(horizontal: 6),
  });

  final List<Widget> children;
  final EdgeInsets padding;

  @override
  Widget build(BuildContext context) {
    return Container(
      height: 18,
      padding: padding,
      decoration: BoxDecoration(
        color: PbColors.overlay,
        borderRadius: BorderRadius.circular(9),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          for (var i = 0; i < children.length; i++) ...[
            if (i > 0) const SizedBox(width: 3),
            children[i],
          ],
        ],
      ),
    );
  }
}

/// A 20 pt dark round badge in a tile's corner.
class _TileDot extends StatelessWidget {
  const _TileDot({required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) => Container(
        width: 20,
        height: 20,
        alignment: Alignment.center,
        decoration: BoxDecoration(
          color: PbColors.bg.withValues(alpha: 0.78),
          shape: BoxShape.circle,
        ),
        child: child,
      );
}

class _RemoteVideoPlaceholder extends StatelessWidget {
  final TimelinePhoto photo;

  const _RemoteVideoPlaceholder({required this.photo});

  @override
  Widget build(BuildContext context) {
    return const ColoredBox(
      color: PbColors.surface,
      child: Center(
        child: Icon(
          Icons.play_circle_fill_rounded,
          color: PbColors.text2,
          size: 30,
        ),
      ),
    );
  }
}

// ─── Full Screen Viewer (progressive zoom like iPhone Photos) ───
class _FullScreenViewer extends StatefulWidget {
  final List<TimelinePhoto> timeline;
  final int initialIndex;
  final String? serverUrl;
  final String? deviceId;
  const _FullScreenViewer(
      {required this.timeline,
      required this.initialIndex,
      this.serverUrl,
      this.deviceId});
  @override
  State<_FullScreenViewer> createState() => _FullScreenViewerState();
}

class _FullScreenViewerState extends State<_FullScreenViewer> {
  late final PageController _pc;
  late int _idx;
  bool _info = false;

  @override
  void initState() {
    super.initState();
    _idx = widget.initialIndex;
    _pc = PageController(initialPage: _idx);
  }

  @override
  void dispose() {
    _pc.dispose();
    super.dispose();
  }

  TimelinePhoto get _cur => widget.timeline[_idx];

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: Colors.black,
      body: Stack(children: [
        PageView.builder(
          controller: _pc,
          itemCount: widget.timeline.length,
          onPageChanged: (i) => setState(() => _idx = i),
          itemBuilder: (_, i) {
            final photo = widget.timeline[i];
            final key = ValueKey(homeTimelinePhotoIdentity(photo));
            if (photo.isVideo) {
              return _TimelineVideoPlayer(
                key: key,
                photo: photo,
                serverUrl: widget.serverUrl,
                deviceId: widget.deviceId,
                onTap: () => setState(() => _info = !_info),
              );
            }
            // A Live Photo animates on long press. Both branches below are
            // stills, so the wrapper goes around whichever one renders.
            Widget wrapLive(Widget still) {
              final sp = photo.serverPhoto;
              if (sp == null || !sp.isLivePhoto || widget.serverUrl == null) {
                return still;
              }
              return LivePhotoView(
                photo: sp,
                api: ApiService(widget.serverUrl!, deviceId: widget.deviceId),
                stillBuilder: (_) => still,
              );
            }

            if (photo.localAsset == null &&
                photo.serverPhoto != null &&
                widget.serverUrl != null) {
              return wrapLive(_RemoteProgressiveZoomImage(
                key: key,
                photo: photo,
                serverUrl: widget.serverUrl!,
                deviceId: widget.deviceId,
                onTap: () => setState(() => _info = !_info),
              ));
            }
            return wrapLive(_ProgressiveZoomImage(
              key: key,
              photo: photo,
              serverUrl: widget.serverUrl,
              deviceId: widget.deviceId,
              onTap: () => setState(() => _info = !_info),
            ));
          },
        ),
        Positioned(
          top: 0,
          left: 0,
          right: 0,
          child: AnimatedOpacity(
            opacity: _info ? 0.0 : 1.0,
            duration: const Duration(milliseconds: 200),
            child: Container(
              decoration: const BoxDecoration(
                  gradient: LinearGradient(
                      begin: Alignment.topCenter,
                      end: Alignment.bottomCenter,
                      colors: [Color(0x8A0A101C), Color(0x000A101C)])),
              child: SafeArea(
                  bottom: false,
                  child: Row(children: [
                    IconButton(
                        icon: const Icon(Icons.arrow_back_ios_new_rounded,
                            color: Colors.white),
                        onPressed: () => Navigator.pop(context)),
                    const Spacer(),
                    if (widget.serverUrl != null &&
                        shareablePhotoIds([_cur]).isNotEmpty)
                      IconButton(
                          tooltip: '加到相册',
                          icon: const Icon(Icons.add_photo_alternate_outlined,
                              color: Colors.white),
                          onPressed: () => showAddToAlbum(context,
                              api: ApiService(widget.serverUrl!,
                                  deviceId: widget.deviceId),
                              photoIds: shareablePhotoIds([_cur]))),
                  ])),
            ),
          ),
        ),
        if (_info)
          Positioned(
            bottom: 0,
            left: 0,
            right: 0,
            child: Container(
              decoration: const BoxDecoration(
                  gradient: LinearGradient(
                      begin: Alignment.bottomCenter,
                      end: Alignment.topCenter,
                      colors: [Color(0xE60A101C), Color(0x000A101C)])),
              padding: EdgeInsets.fromLTRB(
                  20, 40, 20, MediaQuery.of(context).padding.bottom + 16),
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(_cur.title ?? '',
                        style: const TextStyle(
                            color: Colors.white,
                            fontSize: 16,
                            fontWeight: FontWeight.w600)),
                    const SizedBox(height: 8),
                    Text(DateFormat('yyyy年M月d日 HH:mm').format(_cur.displayDate),
                        style: const TextStyle(
                            color: PbColors.text2, fontSize: 14)),
                    const SizedBox(height: 4),
                    Text('${_cur.width}x${_cur.height}',
                        style: _statusMono(PbColors.text3, size: 12)),
                    if (_cur.source == PhotoSource.remoteOnly)
                      Padding(
                        padding: const EdgeInsets.only(top: 4),
                        child: Text(
                            (_cur.serverPhoto?.isOthers ?? false)
                                ? '来自 ${_cur.serverPhoto!.ownerName}'
                                : '来自其他设备',
                            style:
                                TextStyle(color: PbColors.text3, fontSize: 12)),
                      ),
                  ]),
            ),
          ),
      ]),
    );
  }
}

/// Credentials for image requests, which are made by widgets and by the
/// thumbnail batcher rather than through Dio's interceptor.
///
/// This used to send only the device id, so every thumbnail on the grid arrived
/// unauthenticated — thousands of requests that enforcement would have refused
/// while the rest of the app carried on working.
Map<String, String> _photoRequestHeaders(String? deviceId) =>
    mediaRequestHeaders(
      deviceId: deviceId,
      accessToken: NodeCredentials.cachedToken,
      deviceToken: NodeCredentials.deviceToken,
    );

class _TimelineVideoPlayer extends StatefulWidget {
  final TimelinePhoto photo;
  final String? serverUrl;
  final String? deviceId;
  final VoidCallback onTap;

  const _TimelineVideoPlayer({
    super.key,
    required this.photo,
    this.serverUrl,
    this.deviceId,
    required this.onTap,
  });

  @override
  State<_TimelineVideoPlayer> createState() => _TimelineVideoPlayerState();
}

class _TimelineVideoPlayerState extends State<_TimelineVideoPlayer> {
  VideoPlayerController? _controller;
  Future<void>? _initializeFuture;
  Object? _error;

  @override
  void initState() {
    super.initState();
    _initialize();
  }

  @override
  void didUpdateWidget(covariant _TimelineVideoPlayer oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (homeTimelinePhotoIdentity(oldWidget.photo) !=
            homeTimelinePhotoIdentity(widget.photo) ||
        oldWidget.serverUrl != widget.serverUrl ||
        oldWidget.deviceId != widget.deviceId) {
      _disposeController();
      _initialize();
    }
  }

  @override
  void dispose() {
    _disposeController();
    super.dispose();
  }

  void _disposeController() {
    final controller = _controller;
    _controller = null;
    _initializeFuture = null;
    if (controller != null) {
      unawaited(controller.pause());
      unawaited(controller.dispose());
    }
  }

  void _initialize() {
    _error = null;
    _initializeFuture = _createController().then((controller) async {
      if (!mounted) {
        await controller.dispose();
        return;
      }
      _controller = controller;
      await controller.initialize();
      await controller.setLooping(false);
      if (mounted) setState(() {});
    }).catchError((Object error, StackTrace stackTrace) {
      debugPrint('Failed to initialize video player: $error');
      if (mounted) setState(() => _error = error);
    });
  }

  Future<VideoPlayerController> _createController() async {
    final photo = widget.photo;
    if (photo.localAsset != null) {
      // originFile copies the original bytes; asset.file would re-encode the
      // video through AVAssetExportSession — a CPU/disk spike that can get
      // the app killed on large clips. Copying is slower to start but safe.
      final file = await photo.localAsset!.originFile;
      if (file == null) {
        throw StateError('本机视频文件不可用');
      }
      return VideoPlayerController.file(file);
    }

    final serverPhoto = photo.serverPhoto;
    if (serverPhoto != null && widget.serverUrl != null) {
      // Stream from the node instead of staging the whole file locally: the
      // original endpoint supports HTTP Range, so playback may buffer on a
      // slow link but never needs the full video on disk or in memory.
      final api = ApiService(widget.serverUrl!, deviceId: widget.deviceId);
      return VideoPlayerController.networkUrl(
        Uri.parse(api.playUrl(serverPhoto.id)),
        httpHeaders: _photoRequestHeaders(widget.deviceId),
      );
    }

    throw StateError('视频地址不可用');
  }

  void _toggleMute() {
    final c = _controller;
    if (c == null) return;
    setState(() => c.setVolume(c.value.volume > 0 ? 0 : 1));
  }

  void _togglePlayback() {
    final controller = _controller;
    if (controller == null || !controller.value.isInitialized) return;
    if (controller.value.isPlaying) {
      controller.pause();
    } else {
      controller.play();
    }
    setState(() {});
  }

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: widget.onTap,
      child: Stack(
        fit: StackFit.expand,
        children: [
          Center(
            child: FutureBuilder<void>(
              future: _initializeFuture,
              builder: (context, snapshot) {
                final controller = _controller;
                if (_error != null) {
                  return Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Icon(Icons.error_outline_rounded,
                          color: Colors.white70, size: 36),
                      const SizedBox(height: 12),
                      Text(
                        '视频加载失败',
                        style: const TextStyle(
                            color: PbColors.text2, fontSize: 15),
                      ),
                    ],
                  );
                }
                if (controller == null || !controller.value.isInitialized) {
                  return const CircularProgressIndicator(color: Colors.white);
                }
                final aspectRatio = controller.value.aspectRatio <= 0
                    ? 16 / 9
                    : controller.value.aspectRatio;
                return AspectRatio(
                  aspectRatio: aspectRatio,
                  child: VideoPlayer(controller),
                );
              },
            ),
          ),
          // Controls sit in one bar along the bottom rather than a button over
          // the middle of the picture, which covered the subject.
          if (_controller != null && _controller!.value.isInitialized)
            Positioned(
              left: 16,
              right: 16,
              bottom: 28,
              child: _VideoControlBar(
                controller: _controller!,
                onTogglePlay: _togglePlayback,
                onToggleMute: _toggleMute,
              ),
            ),
        ],
      ),
    );
  }
}

class _RemoteProgressiveZoomImage extends StatefulWidget {
  final TimelinePhoto photo;
  final String serverUrl;
  final String? deviceId;
  final VoidCallback onTap;

  const _RemoteProgressiveZoomImage({
    super.key,
    required this.photo,
    required this.serverUrl,
    this.deviceId,
    required this.onTap,
  });

  @override
  State<_RemoteProgressiveZoomImage> createState() =>
      _RemoteProgressiveZoomImageState();
}

class _RemoteProgressiveZoomImageState
    extends State<_RemoteProgressiveZoomImage>
    with SingleTickerProviderStateMixin {
  final TransformationController _transformCtrl = TransformationController();
  late AnimationController _animCtrl;
  Animation<Matrix4>? _anim;
  bool _useMedium = false;
  bool _useOriginal = false;
  Timer? _mediumTimer;

  @override
  void initState() {
    super.initState();
    _animCtrl = AnimationController(
        vsync: this, duration: const Duration(milliseconds: 250));
    _transformCtrl.addListener(_onZoomChanged);
    _scheduleMedium();
  }

  @override
  void didUpdateWidget(covariant _RemoteProgressiveZoomImage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (homeTimelinePhotoIdentity(oldWidget.photo) !=
            homeTimelinePhotoIdentity(widget.photo) ||
        oldWidget.serverUrl != widget.serverUrl ||
        oldWidget.deviceId != widget.deviceId) {
      _mediumTimer?.cancel();
      _useMedium = false;
      _useOriginal = false;
      _transformCtrl.value = Matrix4.identity();
      _scheduleMedium();
    }
  }

  @override
  void dispose() {
    _mediumTimer?.cancel();
    _transformCtrl.removeListener(_onZoomChanged);
    _transformCtrl.dispose();
    _animCtrl.dispose();
    super.dispose();
  }

  double get _currentScale => _transformCtrl.value.getMaxScaleOnAxis();

  void _scheduleMedium() {
    _mediumTimer = Timer(const Duration(milliseconds: 350), () {
      if (mounted) setState(() => _useMedium = true);
    });
  }

  void _onZoomChanged() {
    if (_currentScale > 2.0 && !_useOriginal) {
      setState(() => _useOriginal = true);
    }
  }

  void _onDoubleTap() {
    final end = _currentScale > 1.5 ? Matrix4.identity() : Matrix4.identity()
      ..scaleByDouble(3.0, 3.0, 3.0, 1.0);

    _anim = Matrix4Tween(begin: _transformCtrl.value, end: end)
        .animate(CurvedAnimation(parent: _animCtrl, curve: Curves.easeInOut));
    _anim!.addListener(() => _transformCtrl.value = _anim!.value);
    _animCtrl.forward(from: 0);
  }

  String get _imageUrl {
    final api = ApiService(widget.serverUrl, deviceId: widget.deviceId);
    final id = widget.photo.serverPhoto!.id;
    if (_useOriginal) return api.originalUrl(id);
    if (_useMedium) return api.thumbUrl(id, 'medium');
    return api.thumbUrl(id, 'small');
  }

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: widget.onTap,
      onDoubleTap: _onDoubleTap,
      child: Stack(
        fit: StackFit.expand,
        children: [
          InteractiveViewer(
            transformationController: _transformCtrl,
            minScale: 1.0,
            maxScale: 10.0,
            child: Center(
              child: Image(
                image: CachedNetworkImageProvider(
                  _imageUrl,
                  headers: _photoRequestHeaders(widget.deviceId),
                ),
                fit: BoxFit.contain,
                gaplessPlayback: true,
                filterQuality: FilterQuality.medium,
                errorBuilder: (_, __, ___) => const Icon(
                  Icons.broken_image_outlined,
                  color: Colors.white70,
                  size: 40,
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Progressive zoom image widget — mimics iPhone Photos behavior:
/// - Scale 1x: show thumb (256px) immediately, then preview (1080px)
/// - Zoom in past 2x: load original full-res on demand
/// - Supports pinch-to-zoom and double-tap to toggle 1x/3x
class _ProgressiveZoomImage extends StatefulWidget {
  final TimelinePhoto photo;
  final String? serverUrl;
  final String? deviceId;
  final VoidCallback onTap;
  const _ProgressiveZoomImage(
      {super.key,
      required this.photo,
      this.serverUrl,
      this.deviceId,
      required this.onTap});
  @override
  State<_ProgressiveZoomImage> createState() => _ProgressiveZoomImageState();
}

class _ProgressiveZoomImageState extends State<_ProgressiveZoomImage>
    with SingleTickerProviderStateMixin {
  // 3 resolution tiers: thumb → preview → original
  Uint8List? _tier0; // thumb 256px (or local 256 thumbnail)
  Uint8List? _tier1; // preview 1080px (or local 512 thumbnail)
  Uint8List? _tier2; // original full-res

  bool _loadingPreview = false;
  bool _loadingOriginal = false;
  bool _originalRequested = false;

  final TransformationController _transformCtrl = TransformationController();
  late AnimationController _animCtrl;
  Animation<Matrix4>? _anim;

  @override
  void initState() {
    super.initState();
    _animCtrl = AnimationController(
        vsync: this, duration: const Duration(milliseconds: 250));
    _transformCtrl.addListener(_onZoomChanged);
    _loadInitial();
  }

  @override
  void didUpdateWidget(covariant _ProgressiveZoomImage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (homeTimelinePhotoIdentity(oldWidget.photo) !=
        homeTimelinePhotoIdentity(widget.photo)) {
      _tier0 = null;
      _tier1 = null;
      _tier2 = null;
      _loadingPreview = false;
      _loadingOriginal = false;
      _originalRequested = false;
      _transformCtrl.value = Matrix4.identity();
      _loadInitial();
    }
  }

  @override
  void dispose() {
    _transformCtrl.removeListener(_onZoomChanged);
    _transformCtrl.dispose();
    _animCtrl.dispose();
    super.dispose();
  }

  double get _currentScale {
    final m = _transformCtrl.value;
    return m.getMaxScaleOnAxis();
  }

  void _onZoomChanged() {
    // When user zooms past 2x and we haven't loaded original yet, trigger load
    if (_currentScale > 2.0 && !_originalRequested && _tier2 == null) {
      _originalRequested = true;
      _loadOriginal();
    }
  }

  Future<void> _loadInitial() async {
    final tp = widget.photo;
    final identity = homeTimelinePhotoIdentity(tp);

    if (tp.localAsset != null) {
      // Local photo: load 256px thumb immediately
      final t0 = await tp.localAsset!
          .thumbnailDataWithSize(const ThumbnailSize(256, 256), quality: 80);
      if (mounted &&
          t0 != null &&
          homeTimelinePhotoIdentity(widget.photo) == identity) {
        setState(() => _tier0 = t0);
      }

      // Let the route transition paint first; large iCloud/local thumbnails can
      // otherwise make opening a photo feel stuck on real iPhones.
      await Future<void>.delayed(const Duration(milliseconds: 120));
      if (!mounted || homeTimelinePhotoIdentity(widget.photo) != identity) {
        return;
      }

      // Then load a screen-sized preview. Original is still on-demand on zoom.
      final t1 = await tp.localAsset!
          .thumbnailDataWithSize(const ThumbnailSize(720, 720), quality: 88);
      if (mounted &&
          t1 != null &&
          homeTimelinePhotoIdentity(widget.photo) == identity) {
        setState(() => _tier1 = t1);
      }

      // Original loaded on demand when zoomed
    } else if (tp.serverPhoto != null && widget.serverUrl != null) {
      // Remote photo: load tiny → preview → original on demand
      final api = ApiService(widget.serverUrl!, deviceId: widget.deviceId);
      final dio = Dio(BaseOptions(responseType: ResponseType.bytes));

      // Tier 0: thumb (256px) — fast
      try {
        final r0 =
            await dio.get<List<int>>(api.thumbUrl(tp.serverPhoto!.id, 'small'));
        if (mounted &&
            r0.data != null &&
            homeTimelinePhotoIdentity(widget.photo) == identity) {
          setState(() => _tier0 = Uint8List.fromList(r0.data!));
        }
      } catch (_) {}

      // Tier 1: preview (1080px)
      if (mounted && homeTimelinePhotoIdentity(widget.photo) == identity) {
        setState(() => _loadingPreview = true);
      }
      try {
        final r1 = await dio
            .get<List<int>>(api.thumbUrl(tp.serverPhoto!.id, 'medium'));
        if (mounted &&
            r1.data != null &&
            homeTimelinePhotoIdentity(widget.photo) == identity) {
          setState(() => _tier1 = Uint8List.fromList(r1.data!));
        }
      } catch (_) {}
      if (mounted && homeTimelinePhotoIdentity(widget.photo) == identity) {
        setState(() => _loadingPreview = false);
      }
    }
  }

  Future<void> _loadOriginal() async {
    if (_loadingOriginal) return;
    // Defense in depth: never pull a whole video into memory here. Videos are
    // rendered by the player, but a record with a broken mime type would land
    // in this image path and readAsBytes() on a multi-GB file kills the app.
    if (widget.photo.isVideo) return;
    final identity = homeTimelinePhotoIdentity(widget.photo);
    setState(() => _loadingOriginal = true);

    final tp = widget.photo;

    if (tp.localAsset != null) {
      // Local: read full-res file
      final f = await tp.localAsset!.file;
      if (f != null &&
          mounted &&
          homeTimelinePhotoIdentity(widget.photo) == identity) {
        final b = await f.readAsBytes();
        if (mounted && homeTimelinePhotoIdentity(widget.photo) == identity) {
          setState(() => _tier2 = b);
        }
      }
    } else if (tp.serverPhoto != null && widget.serverUrl != null) {
      // Remote: fetch original
      try {
        final api = ApiService(widget.serverUrl!, deviceId: widget.deviceId);
        final dio = Dio(BaseOptions(responseType: ResponseType.bytes));
        final r = await dio.get<List<int>>(api.originalUrl(tp.serverPhoto!.id));
        if (mounted &&
            r.data != null &&
            homeTimelinePhotoIdentity(widget.photo) == identity) {
          setState(() => _tier2 = Uint8List.fromList(r.data!));
        }
      } catch (e) {
        debugPrint('Failed to load original: $e');
      }
    }

    if (mounted && homeTimelinePhotoIdentity(widget.photo) == identity) {
      setState(() => _loadingOriginal = false);
    }
  }

  void _onDoubleTap() {
    final end = _currentScale > 1.5 ? Matrix4.identity() : Matrix4.identity()
      ..scaleByDouble(3.0, 3.0, 3.0, 1.0);

    _anim = Matrix4Tween(begin: _transformCtrl.value, end: end)
        .animate(CurvedAnimation(parent: _animCtrl, curve: Curves.easeInOut));
    _anim!.addListener(() => _transformCtrl.value = _anim!.value);
    _animCtrl.forward(from: 0);
  }

  /// Pick the best available image data for current zoom level.
  Uint8List? get _bestImage {
    if (_currentScale > 2.0 && _tier2 != null) return _tier2;
    if (_tier1 != null) return _tier1;
    return _tier0;
  }

  @override
  Widget build(BuildContext context) {
    final img = _bestImage;

    return GestureDetector(
      onTap: widget.onTap,
      onDoubleTap: _onDoubleTap,
      child: Stack(
        fit: StackFit.expand,
        children: [
          InteractiveViewer(
            transformationController: _transformCtrl,
            minScale: 1.0,
            maxScale: 10.0,
            child: Center(
              child: img != null
                  ? Image.memory(
                      img,
                      fit: BoxFit.contain,
                      gaplessPlayback: true,
                      filterQuality: FilterQuality.medium,
                    )
                  : const CircularProgressIndicator(color: Colors.white),
            ),
          ),
          // Loading indicator for higher-res
          if (_loadingPreview || _loadingOriginal)
            Positioned(
              bottom: 20,
              left: 0,
              right: 0,
              child: Center(
                child: Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
                  decoration: BoxDecoration(
                    color: PbColors.overlay,
                    borderRadius: BorderRadius.circular(16),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(
                              strokeWidth: 2, color: Colors.white)),
                      const SizedBox(width: 8),
                      Text(
                        _loadingOriginal ? '加载原图...' : '加载中...',
                        style: const TextStyle(
                            color: Colors.white70, fontSize: 12),
                      ),
                    ],
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

/// Bottom playback bar: play/pause, scrubber and mute, in the style of the iOS
/// Photos player. Deliberately not a button in the centre of the frame — that
/// sits right on top of whatever the video is of.
class _VideoControlBar extends StatelessWidget {
  final VideoPlayerController controller;
  final VoidCallback onTogglePlay;
  final VoidCallback onToggleMute;

  const _VideoControlBar({
    required this.controller,
    required this.onTogglePlay,
    required this.onToggleMute,
  });

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<VideoPlayerValue>(
      valueListenable: controller,
      builder: (context, value, _) {
        return Container(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
          decoration: BoxDecoration(
            color: PbColors.overlay,
            borderRadius: BorderRadius.circular(999),
            border: Border.all(color: PbColors.hairline),
          ),
          child: Row(
            children: [
              _BarButton(
                icon: value.isPlaying
                    ? Icons.pause_rounded
                    : Icons.play_arrow_rounded,
                onTap: onTogglePlay,
              ),
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 10),
                  child: VideoProgressIndicator(
                    controller,
                    allowScrubbing: true,
                    padding: const EdgeInsets.symmetric(vertical: 10),
                    colors: VideoProgressColors(
                      playedColor: PbColors.amber,
                      bufferedColor: Colors.white.withValues(alpha: 0.30),
                      backgroundColor: Colors.white.withValues(alpha: 0.14),
                    ),
                  ),
                ),
              ),
              _BarButton(
                icon: value.volume > 0
                    ? Icons.volume_up_rounded
                    : Icons.volume_off_rounded,
                onTap: onToggleMute,
              ),
            ],
          ),
        );
      },
    );
  }
}

class _BarButton extends StatelessWidget {
  final IconData icon;
  final VoidCallback onTap;
  const _BarButton({required this.icon, required this.onTap});

  @override
  Widget build(BuildContext context) => GestureDetector(
        onTap: onTap,
        behavior: HitTestBehavior.opaque,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          child: Icon(icon, color: Colors.white, size: 22),
        ),
      );
}

/// The members of one burst, so the user can see what was collapsed and keep
/// any of them in their own right.
class _BurstGroupSheet extends StatefulWidget {
  final List<AssetEntity> members;
  final String representativeId;
  final BurstIndex index;
  final bool Function(String id) isBackedUp;
  final Future<void> Function(String id) onForce;

  const _BurstGroupSheet({
    required this.members,
    required this.representativeId,
    required this.index,
    required this.isBackedUp,
    required this.onForce,
  });

  @override
  State<_BurstGroupSheet> createState() => _BurstGroupSheetState();
}

class _BurstGroupSheetState extends State<_BurstGroupSheet> {
  String _label(String id) {
    if (id == widget.representativeId) {
      return widget.isBackedUp(id) ? '保留 · 已备份' : '保留 · 待备份';
    }
    if (widget.index.isForced(id)) {
      return widget.isBackedUp(id) ? '已单独备份' : '将单独备份';
    }
    return '由保留的那张代表';
  }

  @override
  Widget build(BuildContext context) {
    final members = widget.members;
    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('连拍 ${members.length} 张',
                style:
                    const TextStyle(fontSize: 18, fontWeight: FontWeight.w700)),
            const SizedBox(height: 4),
            const Text(
              '几秒内拍下的几乎相同的照片。只备份最清晰的一张,其余在释放空间时一起删除;'
              '想单独留下哪张,点「也备份这张」。',
              style: TextStyle(color: PbColors.text2, fontSize: 13),
            ),
            const SizedBox(height: 12),
            Flexible(
              child: GridView.builder(
                shrinkWrap: true,
                gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                  crossAxisCount: 3,
                  mainAxisSpacing: 8,
                  crossAxisSpacing: 8,
                  childAspectRatio: 0.72,
                ),
                itemCount: members.length,
                itemBuilder: (_, i) {
                  final a = members[i];
                  final isRep = a.id == widget.representativeId;
                  final canForce = !isRep && !widget.index.isForced(a.id);
                  return Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      Expanded(
                        child: ClipRRect(
                          borderRadius: BorderRadius.circular(8),
                          child: Stack(fit: StackFit.expand, children: [
                            FutureBuilder<Uint8List?>(
                              future: a.thumbnailDataWithSize(
                                  const ThumbnailSize(300, 300)),
                              builder: (_, snap) => snap.data == null
                                  ? const ColoredBox(color: PbColors.surface2)
                                  : Image.memory(snap.data!, fit: BoxFit.cover),
                            ),
                            if (isRep)
                              Positioned(
                                top: 4,
                                left: 4,
                                child: Container(
                                  padding: const EdgeInsets.symmetric(
                                      horizontal: 6, vertical: 2),
                                  decoration: BoxDecoration(
                                    color: PbColors.green,
                                    borderRadius: BorderRadius.circular(6),
                                  ),
                                  child: const Text('保留',
                                      style: TextStyle(
                                          color: Color(0xFF07241A),
                                          fontSize: 11,
                                          fontWeight: FontWeight.w700)),
                                ),
                              ),
                          ]),
                        ),
                      ),
                      const SizedBox(height: 4),
                      Text(_label(a.id),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                              fontSize: 11, color: PbColors.text2)),
                      if (canForce)
                        SizedBox(
                          height: 28,
                          child: TextButton(
                            style: TextButton.styleFrom(
                                padding: EdgeInsets.zero,
                                visualDensity: VisualDensity.compact),
                            onPressed: () async {
                              await widget.onForce(a.id);
                              if (mounted) setState(() {});
                            },
                            child: const Text('也备份这张',
                                style: TextStyle(fontSize: 12)),
                          ),
                        )
                      else
                        const SizedBox(height: 28),
                    ],
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// A burst that already sits on the node in full — stored before the phone
/// learned to keep one shot per burst. Nothing here is deleted; the grid just
/// shows the run as one tile.
class _RemoteBurstSheet extends StatelessWidget {
  final List<Photo> members;
  final String representativeId;
  final String serverUrl;
  final Map<String, String> headers;

  const _RemoteBurstSheet({
    required this.members,
    required this.representativeId,
    required this.serverUrl,
    required this.headers,
  });

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('连拍 ${members.length} 张 · 已全部备份',
                style:
                    const TextStyle(fontSize: 18, fontWeight: FontWeight.w700)),
            const SizedBox(height: 4),
            const Text(
              '这组连拍在存储节点上每张都有,图库里只显示最清晰的一张。节点上的照片不会被删除。',
              style: TextStyle(color: PbColors.text2, fontSize: 13),
            ),
            const SizedBox(height: 12),
            Flexible(
              child: GridView.builder(
                shrinkWrap: true,
                gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                  crossAxisCount: 3,
                  mainAxisSpacing: 8,
                  crossAxisSpacing: 8,
                ),
                itemCount: members.length,
                itemBuilder: (_, i) {
                  final p = members[i];
                  final isRep = p.id == representativeId;
                  return ClipRRect(
                    borderRadius: BorderRadius.circular(8),
                    child: Stack(fit: StackFit.expand, children: [
                      FutureBuilder<Uint8List?>(
                        future: RemoteThumbCache.instance
                            .get(p.id, baseUrl: serverUrl, headers: headers),
                        builder: (_, snap) => snap.data == null
                            ? const ColoredBox(color: PbColors.surface2)
                            : Image.memory(snap.data!, fit: BoxFit.cover),
                      ),
                      if (isRep)
                        Positioned(
                          top: 4,
                          left: 4,
                          child: Container(
                            padding: const EdgeInsets.symmetric(
                                horizontal: 6, vertical: 2),
                            decoration: BoxDecoration(
                              color: PbColors.green,
                              borderRadius: BorderRadius.circular(6),
                            ),
                            child: const Text('显示',
                                style: TextStyle(
                                    color: Color(0xFF07241A),
                                    fontSize: 11,
                                    fontWeight: FontWeight.w700)),
                          ),
                        ),
                    ]),
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}
