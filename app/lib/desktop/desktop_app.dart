import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math' as math;
import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart' show DragStartBehavior;
import 'package:flutter/material.dart';
import 'package:shared_preferences/shared_preferences.dart';
import '../services/app_logger.dart';
import 'login_launcher.dart';
import 'package:path/path.dart' as p;
import '../services/api_service.dart';
import '../services/auth_service.dart';
import '../services/relay_cert_status.dart';
import '../services/storage_health_status.dart';
import 'relay_cert_watch.dart';
import 'server_manager.dart';
import 'storage_health_watch.dart';
import 'wechat_keys.dart';
import '../theme/pb_theme.dart';
import 'widgets/sidebar.dart';
import 'pages/map_page.dart';
import 'pages/materials_page.dart';
import 'pages/recordings_page.dart';
import 'pages/documents_page.dart';
import 'pages/photos_page.dart';
import 'pages/albums_page.dart';
import 'pages/people_page.dart';
import 'pages/settings_page.dart';
import 'pages/projects_page.dart';
import 'pages/hosts_page.dart';
import '../projects/projects_client.dart';
import '../screens/login_screen.dart';
import '../mesh/mesh_client.dart';
import '../mesh/mesh_first_run.dart';

/// The desktop tree's theme, built once.
final ThemeData _desktopTheme = pbDesktopTheme();

String? _readHostName() {
  try {
    return Platform.localHostname;
  } catch (_) {
    return null;
  }
}

/// The desktop window: the dark theme, the sidebar on the left and the page
/// beside it. As in Claude's desktop app, the sidebar's right edge drags to
/// make it narrower or wider, down to icons only; a double click on the edge
/// puts it back. The width
/// is kept for the next launch.
class DesktopShell extends StatefulWidget {
  /// The sidebar, icons only ([compact]) when folded or on a narrow window,
  /// otherwise [width] wide.
  final Widget Function(bool compact, double width) sidebar;
  final Widget content;

  const DesktopShell({super.key, required this.sidebar, required this.content});

  @override
  State<DesktopShell> createState() => _DesktopShellState();
}

class _DesktopShellState extends State<DesktopShell> {
  static const _widthKey = 'desktop.sidebar_width';
  static const _foldedKey = 'desktop.sidebar_folded';

  /// The page keeps at least this much room beside the sidebar; with less,
  /// the sidebar shows icons only.
  static const _pageRoom = kSidebarCompactBelow - kSidebarWidth;

  double _width = kSidebarWidth;

  /// Dragged down to icons only.
  bool _folded = false;

  /// Where the pointer has dragged the edge to, while it drags.
  double? _dragTo;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final width = prefs.getDouble(_widthKey);
      final folded = prefs.getBool(_foldedKey);
      if (!mounted || _dragTo != null) return;
      setState(() {
        if (width != null) {
          _width = width.clamp(kSidebarMinWidth, kSidebarMaxWidth);
        }
        _folded = folded ?? false;
      });
    } catch (_) {
      // No saved width: the default.
    }
  }

  Future<void> _save() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setDouble(_widthKey, _width);
      await prefs.setBool(_foldedKey, _folded);
    } catch (_) {
      // Not kept for the next launch; this window still has it.
    }
  }

  void _dragStart(double shown) => _dragTo = shown;

  void _dragUpdate(double dx, double windowWidth) {
    final to = (_dragTo ?? _width) + dx;
    _dragTo = to;
    setState(() {
      if (to < kSidebarFoldBelow) {
        _folded = true;
      } else {
        _folded = false;
        final widest = math.min(kSidebarMaxWidth, windowWidth - _pageRoom);
        _width = to.clamp(kSidebarMinWidth, math.max(kSidebarMinWidth, widest));
      }
    });
  }

  void _dragEnd() {
    _dragTo = null;
    _save();
  }

  void _reset() {
    setState(() {
      _width = kSidebarWidth;
      _folded = false;
    });
    _save();
  }

  @override
  Widget build(BuildContext context) {
    return Theme(
      data: _desktopTheme,
      child: Scaffold(
        backgroundColor: PbColors.bg,
        body: LayoutBuilder(builder: (context, c) {
          // Too narrow a window for the words and the page both.
          final squeezed = c.maxWidth - _width < _pageRoom;
          final compact = _folded || squeezed;
          final shown = compact ? kSidebarCompactWidth : _width;
          return Stack(
            children: [
              Positioned.fill(left: shown, child: widget.content),
              Positioned.fill(
                  right: null, child: widget.sidebar(compact, _width)),
              // Folded by the window, not by hand: nothing to drag.
              if (!squeezed)
                Positioned(
                  left: shown - 4,
                  top: 0,
                  bottom: 0,
                  width: 8,
                  child: _SidebarEdge(
                    onDragStart: () => _dragStart(shown),
                    onDragUpdate: (dx) => _dragUpdate(dx, c.maxWidth),
                    onDragEnd: _dragEnd,
                    onDoubleTap: _reset,
                  ),
                ),
            ],
          );
        }),
      ),
    );
  }
}

/// The sidebar's right edge, as in Claude's desktop app: a resize cursor,
/// a faint line on hover and while dragging.
class _SidebarEdge extends StatefulWidget {
  final VoidCallback onDragStart;
  final ValueChanged<double> onDragUpdate;
  final VoidCallback onDragEnd;
  final VoidCallback onDoubleTap;

  const _SidebarEdge({
    required this.onDragStart,
    required this.onDragUpdate,
    required this.onDragEnd,
    required this.onDoubleTap,
  });

  @override
  State<_SidebarEdge> createState() => _SidebarEdgeState();
}

class _SidebarEdgeState extends State<_SidebarEdge> {
  bool _hover = false;
  bool _dragging = false;

  @override
  Widget build(BuildContext context) {
    final lit = _hover || _dragging;
    return MouseRegion(
      cursor: SystemMouseCursors.resizeColumn,
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        key: const ValueKey('sidebar-edge'),
        behavior: HitTestBehavior.opaque,
        // From where the button went down, so the edge keeps under the
        // pointer.
        dragStartBehavior: DragStartBehavior.down,
        onHorizontalDragStart: (_) {
          setState(() => _dragging = true);
          widget.onDragStart();
        },
        onHorizontalDragUpdate: (d) => widget.onDragUpdate(d.delta.dx),
        onHorizontalDragEnd: (_) {
          setState(() => _dragging = false);
          widget.onDragEnd();
        },
        onHorizontalDragCancel: () {
          setState(() => _dragging = false);
          widget.onDragEnd();
        },
        onDoubleTap: widget.onDoubleTap,
        child: Center(
          child: AnimatedContainer(
            duration: const Duration(milliseconds: 120),
            width: 2,
            color:
                lit ? Colors.white.withValues(alpha: 0.18) : Colors.transparent,
          ),
        ),
      ),
    );
  }
}

class DesktopApp extends StatefulWidget {
  const DesktopApp({super.key});

  @override
  State<DesktopApp> createState() => _DesktopAppState();
}

class _DesktopAppState extends State<DesktopApp> {
  final ServerManager _server = ServerManager();
  late ApiService _api;
  SidebarPage _page = SidebarPage.photos;
  bool _ready = false;
  String? _userEmail;
  bool _showingLogin = false;
  bool _restarting = false;

  /// This computer's name, under 任我存 in the sidebar.
  final String? _hostName = _readHostName();

  /// The node's check of the relay certificate, for the sidebar's warning.
  late final RelayCertWatch _relayCert = RelayCertWatch(() => _api.getStatus());

  /// The node's check of its data drive, and the data folder that names it,
  /// for the sidebar's warning (移动硬盘状态提醒).
  late final StorageHealthWatch _storage = StorageHealthWatch(
    () => _api.getStatus(),
    fetchDataDir: () async => (await _api.getConfig())['data_dir'] as String?,
  );

  /// The node's WeChat key state, for the sidebar's 微信需要重新获取密钥.
  late final WechatKeysWatch _wechatKeys =
      WechatKeysWatch(() => _api.wechatStatus());

  @override
  void initState() {
    super.initState();
    _api = ApiService(_server.serverUrl, localToken: _server.localToken);
    _server.addListener(_onServerChanged);
    _server.stopWhenAppExits();
    _startServer();
    _syncLaunchAtLogin();
  }

  /// Keeps the node starting at login. Release builds only: a debug run would
  /// otherwise point the login item at a throwaway build.
  void _syncLaunchAtLogin() {
    if (!LoginLauncher.supported || !kReleaseMode) return;
    unawaited(() async {
      try {
        await LoginLauncher.forCurrentApp()
            .syncOnStartup(await SharedPreferences.getInstance());
      } catch (e) {
        AppLogger.instance.log('node', 'Launch at login setup failed: $e');
      }
    }());
  }

  Future<void> _startServer() async {
    await _syncTokensToConfig();
    await _loadUserInfo();
    await _server.start();
    _api = ApiService(_server.serverUrl, localToken: _server.localToken);
    if (!mounted) return;
    setState(() => _ready = _server.isRunning);
    _relayCert.start();
    _storage.start();
    _wechatKeys.start();
    // 主机互联: once this computer has joined, ask once about SSH and once
    // about 远程桌面 (as ToDesk does on install), so nobody has to find the
    // switches in settings.
    MeshNodeClient node() =>
        MeshNodeClient(_server.serverUrl, localToken: _server.localToken);
    unawaited(() async {
      await offerMeshSSH(context, node);
      if (mounted) await offerMeshDesktop(context, node);
    }());
  }

  Future<void> _loadUserInfo() async {
    final authService = AuthService();
    final info = await authService.getUserInfo();
    final email = info['email'];
    final nickname = info['nickname'];
    final phone = info['phone'];
    if (mounted) {
      setState(() {
        _userEmail = (email != null && email.isNotEmpty)
            ? email
            : (nickname != null && nickname.isNotEmpty)
                ? nickname
                : (phone != null && phone.isNotEmpty ? phone : null);
      });
    }
  }

  /// Path to the server's config file in the per-user state dir.
  /// Mirrors the Go server's stateBaseDir(): os.UserConfigDir()/RWC/,
  /// with the same RWC_STATE_DIR override.
  String _stateConfigPath() {
    final env = Platform.environment;
    String base;
    final override = env['RWC_STATE_DIR'];
    if (override != null && override.isNotEmpty) {
      base = override;
    } else if (Platform.isMacOS) {
      base = p.join(env['HOME'] ?? '', 'Library', 'Application Support', 'RWC');
    } else if (Platform.isWindows) {
      base = p.join(env['AppData'] ?? env['APPDATA'] ?? '', 'RWC');
    } else {
      final xdg = env['XDG_CONFIG_HOME'];
      base = (xdg != null && xdg.isNotEmpty)
          ? p.join(xdg, 'RWC')
          : p.join(env['HOME'] ?? '', '.config', 'RWC');
    }
    return p.join(base, 'rwc-config.json');
  }

  Future<void> _syncTokensToConfig() async {
    try {
      final authService = AuthService();
      final accessToken = await authService.getAccessToken();
      final refreshToken = await authService.getRefreshToken();
      final userId = await authService.getUserId();

      // Write to the per-user state dir the Go server reads from
      // (os.UserConfigDir()/RWC/), NOT inside the signed .app bundle.
      final configFile = File(_stateConfigPath());
      await configFile.parent.create(recursive: true);

      Map<String, dynamic> config = {};
      if (await configFile.exists()) {
        final content = await configFile.readAsString();
        config = jsonDecode(content) as Map<String, dynamic>;
      }

      if (accessToken != null && accessToken.isNotEmpty) {
        config['access_token'] = accessToken;
        config['refresh_token'] = refreshToken ?? '';
        config['user_id'] = userId ?? '';
      } else {
        config.remove('access_token');
        config.remove('refresh_token');
        config.remove('user_id');
      }

      await configFile.writeAsString(
        const JsonEncoder.withIndent('  ').convert(config),
      );
    } catch (e) {
      debugPrint('[DesktopApp] Failed to sync tokens to config: $e');
    }
  }

  void _onServerChanged() {
    if (mounted) setState(() {});
  }

  void _openLoginPage() {
    if (_showingLogin || _restarting) return;
    setState(() => _showingLogin = true);
    Navigator.of(context)
        .push(MaterialPageRoute(
      builder: (_) => LoginScreen(
        onLoginSuccess: () async {
          if (_restarting) return;
          setState(() => _restarting = true);
          await _syncTokensToConfig();
          await _loadUserInfo();
          await _server.stop();
          await _server.start();
          if (mounted) {
            setState(() {
              _showingLogin = false;
              _restarting = false;
            });
            Navigator.of(context).pop();
          }
        },
      ),
    ))
        .then((_) {
      if (mounted) setState(() => _showingLogin = false);
    });
  }

  Future<void> _restartServer() async {
    if (_restarting) return;
    setState(() => _restarting = true);
    await _server.stop();
    await _server.start();
    if (mounted) setState(() => _restarting = false);
  }

  Future<void> _logout() async {
    if (_restarting) return;
    setState(() => _restarting = true);
    final authService = AuthService();
    await authService.logout();
    await _syncTokensToConfig();
    await _server.stop();
    await _server.start();
    if (mounted) {
      setState(() {
        _userEmail = null;
        _restarting = false;
      });
    }
  }

  @override
  void dispose() {
    _server.removeListener(_onServerChanged);
    _server.dispose();
    _relayCert.dispose();
    _storage.dispose();
    _wechatKeys.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return DesktopShell(
      content: _ready ? _buildPage() : _buildLoading(),
      sidebar: (compact, width) => ListenableBuilder(
        listenable: Listenable.merge([_relayCert, _storage, _wechatKeys]),
        builder: (_, __) {
          final storage = _storage.value;
          final os = currentDesktopOs();
          return Sidebar(
            compact: compact,
            width: width,
            selected: _page,
            onSelect: (p) => setState(() => _page = p),
            serverRunning: _server.isRunning,
            userEmail: _userEmail,
            onLoginTap: _openLoginPage,
            hostName: _hostName,
            relayCertWarning: relayCertWarning(_relayCert.value),
            wechatKeysWarning: _wechatKeys.value?.needsRefresh ?? false,
            storageWarning: desktopStorageWarning(storage,
                dataDir: _storage.dataDir, os: os),
            storageLabel: storage == null
                ? null
                : desktopStorageShortLabel(storage.state,
                    dataDir: _storage.dataDir, os: os),
          );
        },
      ),
    );
  }

  Widget _buildLoading() {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          const SizedBox(
            width: 40,
            height: 40,
            child: CircularProgressIndicator(strokeWidth: 3),
          ),
          const SizedBox(height: 16),
          const Text(
            '正在启动服务...',
            style: TextStyle(color: PbColors.text2, fontSize: 15),
          ),
          const SizedBox(height: 24),
          Container(
            constraints: const BoxConstraints(maxWidth: 500, maxHeight: 200),
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: PbColors.surface,
              borderRadius: BorderRadius.circular(PbRadii.row),
              border: Border.all(color: PbColors.hairline),
            ),
            child: ListView.builder(
              itemCount: _server.logs.length,
              reverse: true,
              itemBuilder: (_, i) {
                final logIdx = _server.logs.length - 1 - i;
                return Text(
                  _server.logs[logIdx],
                  style: const TextStyle(
                    fontFamily: PbFonts.mono,
                    fontFamilyFallback: PbFonts.monoFallback,
                    fontSize: 11,
                    color: PbColors.text2,
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildPage() {
    switch (_page) {
      case SidebarPage.photos:
        return PhotosPage(api: _api);
      case SidebarPage.albums:
        return AlbumsDesktopPage(api: _api);
      case SidebarPage.materials:
        return MaterialsDesktopPage(api: _api);
      case SidebarPage.people:
        return PeoplePage(api: _api);
      case SidebarPage.map:
        return MapPage(api: _api);
      case SidebarPage.recordings:
        return RecordingsDesktopPage(api: _api);
      case SidebarPage.documents:
        return DocumentsDesktopPage(api: _api);
      case SidebarPage.projects:
        return ProjectsPage(
            api: ProjectsClient(_server.serverUrl,
                localToken: _server.localToken),
            docs: _api);
      case SidebarPage.devices:
        return HostsPage(
            projects: ProjectsClient(_server.serverUrl,
                localToken: _server.localToken),
            mesh: MeshNodeClient(_server.serverUrl,
                localToken: _server.localToken),
            baseUrl: _server.serverUrl,
            localToken: _server.localToken);
      case SidebarPage.settings:
        return SettingsPage(
            api: _api,
            projects: ProjectsClient(_server.serverUrl,
                localToken: _server.localToken),
            onLogout: _logout,
            onNeedsServerRestart: _restartServer,
            onWechatKeysChanged: _wechatKeys.refresh);
    }
  }
}
