import 'dart:async';

import 'package:dio/dio.dart';
import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:window_manager/window_manager.dart';
import '../../agents/agent_desktop_switch.dart';
import '../../projects/projects_client.dart';
import '../../mesh/mesh_client.dart';
import '../../mesh/mesh_desktop_card.dart';
import '../../dispatch/dispatch_client.dart';
import '../../dispatch/dispatch_settings_card.dart';
import '../../services/api_service.dart';
import '../../services/auth_service.dart';
import '../../services/connection_service.dart';
import '../../services/members_service.dart';
import '../../services/shared_photos_pref.dart';
import '../../widgets/members_panel.dart';
import '../../services/relay_cert_status.dart';
import '../../services/storage_health_status.dart';
import '../../widgets/relay_cert_banner.dart';
import '../login_launcher.dart';
import '../storage_health_watch.dart';
import '../wechat_key_refresh.dart';
import '../wechat_keys.dart';
import '../wechat_plugin.dart';
import '../widgets/wechat_key_dialog.dart';
import '../../theme/pb_theme.dart';
import '../../plugins/plugins_card.dart';
import '../../plugins/plugins_client.dart';

/// The page's side padding and the gap between its cards; on a window wide
/// enough for two cards of [_kColumnMin] side by side, they pair up.
const double _kSidePadding = 36;
const double _kCardGap = 16;
const double _kColumnMin = 400;

/// An error snack bar: the theme's error container, so the light text stays
/// readable.
const _errorSnackBg = Color(0xFF45231E);

const _label = TextStyle(
  color: PbColors.text,
  fontSize: 14,
  height: 20 / 14,
  fontWeight: FontWeight.w600,
);
const _hint = TextStyle(color: PbColors.text2, fontSize: 12, height: 17 / 12);
const _mono = TextStyle(
  color: PbColors.text2,
  fontFamily: PbFonts.mono,
  fontFamilyFallback: PbFonts.monoFallback,
  fontSize: 12,
  height: 17 / 12,
);

/// Home zones offered in settings, with their names here. The node accepts
/// any IANA zone; one set some other way is shown by its name.
const _homeZones = [
  ('Asia/Shanghai', '北京时间'),
  ('Asia/Hong_Kong', '香港'),
  ('Asia/Tokyo', '东京'),
  ('Asia/Singapore', '新加坡'),
  ('Europe/London', '伦敦'),
  ('Europe/Paris', '巴黎'),
  ('America/New_York', '纽约'),
  ('America/Los_Angeles', '洛杉矶'),
  ('UTC', '协调世界时'),
];

String _homeZoneLabel(String zone) {
  for (final (id, label) in _homeZones) {
    if (id == zone) return '$label（$id）';
  }
  return zone;
}

class SettingsPage extends StatefulWidget {
  final ApiService api;
  final VoidCallback? onLogout;

  /// Reaches the hosts (the AI 节点 card moved to the sidebar's 设备).
  final ProjectsApi? projects;
  final VoidCallback? onNeedsServerRestart;

  /// Controls starting at login. Defaults to the running app on macOS; tests
  /// pass one pointed at a temporary home.
  final LoginLauncher? loginLauncher;

  /// Finds the 微信 plugin; [WechatPlugin.detect] by default. Tests pass a
  /// fake.
  final Future<WechatPlugin?> Function()? detectWechatPlugin;

  /// Builds the runner of the plugin's key helper; tests pass one with a
  /// fake process.
  final WechatKeyRefresher Function(WechatPlugin plugin)? keyRefresher;

  /// Called after 重新获取密钥, so the sidebar's reminder reads again.
  final VoidCallback? onWechatKeysChanged;

  const SettingsPage({
    super.key,
    required this.api,
    this.onLogout,
    this.projects,
    this.onNeedsServerRestart,
    this.loginLauncher,
    this.detectWechatPlugin,
    this.keyRefresher,
    this.onWechatKeysChanged,
  });

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  Map<String, dynamic>? _config;
  Map<String, dynamic>? _status;
  List<Map<String, dynamic>> _devices = [];
  bool _loading = true;
  bool _saving = false;
  bool _savingMobileBackup = false;
  bool _savingSecondary = false;
  bool _savingWechat = false;
  bool _savingFaces = false;
  bool _savingZone = false;
  bool _syncingWechat = false;
  Map<String, dynamic>? _wechatStatus;
  WechatPlugin? _wechatPlugin;
  bool _refreshingKeys = false;
  Map<String, dynamic>? _libraryStatus;
  String _accountDisplay = '';
  bool _isLoggedIn = false;

  Map<String, dynamic>? _importStatus;
  Timer? _importTimer;

  Timer? _statsTimer;

  LoginLauncher? _launcher;
  bool? _launchAtLogin;

  /// The registry's 用户管理 routes, once its address is read.
  MembersService? _members;

  /// 「在时间线显示共享给我的照片」, on unless turned off.
  bool _includeShared = true;

  @override
  void initState() {
    super.initState();
    _launcher = widget.loginLauncher ??
        (LoginLauncher.supported ? LoginLauncher.forCurrentApp() : null);
    _launcher?.isEnabled().then((on) {
      if (mounted) setState(() => _launchAtLogin = on);
    });
    _load();
    _loadAccountInfo();
    SharedPhotosPref.load().then((on) {
      if (mounted) setState(() => _includeShared = on);
    });
    ConnectionService().getRegistryUrl().then((url) {
      if (mounted) setState(() => _members = MembersService(registryUrl: url));
    }).catchError((_) {});
    // Resume the progress display if an import is already running.
    _pollImport().then((_) {
      if (mounted && _importStatus?['running'] == true) _startImportPolling();
    });
    // Backups land continuously; keep the stats and device list live.
    _statsTimer = Timer.periodic(
      const Duration(seconds: 10),
      (_) => _refreshQuietly(),
    );
  }

  @override
  void dispose() {
    _statsTimer?.cancel();
    _importTimer?.cancel();
    super.dispose();
  }

  Future<void> _pickAndImport() async {
    final dir = await FilePicker.platform.getDirectoryPath(
      dialogTitle: '选择要导入的照片文件夹',
    );
    if (dir == null) return;
    try {
      await widget.api.startImport(dir);
      _startImportPolling();
    } catch (e) {
      if (!mounted) return;
      // The node refuses an import while its data drive cannot take it.
      final refused = storageStateOfError(e);
      final text = refused == null
          ? '导入启动失败: $e'
          : desktopStorageWarning(StorageHealthInfo(state: refused),
                  dataDir: _config?['data_dir'] as String?,
                  os: currentDesktopOs()) ??
              '导入启动失败: $e';
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(text), backgroundColor: _errorSnackBg),
      );
    }
  }

  void _startImportPolling() {
    _importTimer?.cancel();
    _pollImport();
    _importTimer = Timer.periodic(
      const Duration(seconds: 2),
      (_) => _pollImport(),
    );
  }

  Future<void> _pollImport() async {
    try {
      final s = await widget.api.importStatus();
      if (!mounted) return;
      setState(() => _importStatus = s);
      if (s['running'] != true) {
        _importTimer?.cancel();
      }
    } catch (_) {}
  }

  /// Refresh status/devices without flipping the page into a loading state.
  Future<void> _refreshQuietly() async {
    try {
      final results = await Future.wait([
        widget.api.getStatus(),
        widget.api.getDevices(),
      ]);
      if (!mounted) return;
      setState(() {
        _status = results[0] as Map<String, dynamic>;
        _devices = results[1] as List<Map<String, dynamic>>;
      });
    } catch (_) {
      // Transient failures keep showing the last known values.
    }
    _refreshWechatStatus();
    _refreshLibraryStatus();
  }

  Future<void> _loadAccountInfo() async {
    final info = await AuthService().getUserInfo();
    if (!mounted) return;
    final email = info['email'] ?? '';
    final nickname = info['nickname'] ?? '';
    final phone = info['phone'] ?? '';
    setState(() {
      _accountDisplay = email.isNotEmpty
          ? email
          : (nickname.isNotEmpty
              ? nickname
              : (phone.isNotEmpty ? phone : '未登录'));
      _isLoggedIn = email.isNotEmpty || nickname.isNotEmpty || phone.isNotEmpty;
    });
  }

  Future<void> _load() async {
    setState(() => _loading = true);
    try {
      final results = await Future.wait([
        widget.api.getConfig(),
        widget.api.getStatus(),
        widget.api.getDevices(),
      ]);
      if (!mounted) return;
      setState(() {
        _config = results[0] as Map<String, dynamic>;
        _status = results[1] as Map<String, dynamic>;
        _devices = (results[2] as List<Map<String, dynamic>>);
        _loading = false;
      });
    } catch (_) {
      if (mounted) setState(() => _loading = false);
    }
    _refreshWechatStatus();
    _refreshLibraryStatus();
  }

  Future<void> _showNetworkLogs(BuildContext ctx) async {
    List<Map<String, dynamic>> logs = [];
    try {
      logs = await widget.api.getNetworkLogs();
    } catch (e) {
      logs = [
        {'time': '', 'msg': '日志获取失败: $e'}
      ];
    }

    if (!ctx.mounted) return;
    showDialog(
      context: ctx,
      builder: (dialogCtx) => AlertDialog(
        title: Row(
          children: [
            const Icon(Icons.bug_report_outlined,
                color: PbColors.text2, size: 20),
            const SizedBox(width: 10),
            const Text('网络连接日志', style: TextStyle(fontSize: 16)),
            const Spacer(),
            IconButton(
              icon: const Icon(Icons.copy_rounded,
                  size: 18, color: PbColors.text2),
              tooltip: '复制全部',
              onPressed: () {
                final text =
                    logs.map((l) => '${l['time']} ${l['msg']}').join('\n');
                Clipboard.setData(ClipboardData(text: text));
                ScaffoldMessenger.of(ctx).showSnackBar(
                  const SnackBar(content: Text('日志已复制')),
                );
              },
            ),
          ],
        ),
        content: SizedBox(
          width: 640,
          height: 420,
          child: logs.isEmpty
              ? const Center(
                  child: Text('暂无日志', style: TextStyle(color: PbColors.text2)),
                )
              : ListView.builder(
                  itemCount: logs.length,
                  itemBuilder: (_, i) {
                    final log = logs[i];
                    final time = log['time'] as String? ?? '';
                    final msg = log['msg'] as String? ?? '';
                    final isError = msg.toLowerCase().contains('fail') ||
                        msg.toLowerCase().contains('error');
                    return Padding(
                      padding: const EdgeInsets.symmetric(vertical: 3),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: 132,
                            child: Text(
                              time,
                              style: const TextStyle(
                                color: PbColors.text2,
                                fontSize: 11,
                                fontFamily: PbFonts.mono,
                                fontFamilyFallback: PbFonts.monoFallback,
                              ),
                            ),
                          ),
                          Expanded(
                            child: Text(
                              msg,
                              style: TextStyle(
                                color: isError ? PbColors.coral : PbColors.text,
                                fontSize: 12,
                                fontFamily: PbFonts.mono,
                                fontFamilyFallback: PbFonts.monoFallback,
                              ),
                            ),
                          ),
                        ],
                      ),
                    );
                  },
                ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogCtx).pop(),
            child: const Text('关闭'),
          ),
        ],
      ),
    );
  }

  Future<void> _setSecondaryMode(String mode) async {
    setState(() => _savingSecondary = true);
    try {
      final updated =
          await widget.api.updateConfig({'secondary_backup_mode': mode});
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingSecondary = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(mode == 'idle' ? '已设为:空闲时再备份' : '已设为:与上传同时备份')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingSecondary = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  /// What the secondary backup keeps (secondary_backup_trees), by tree name.
  static const _secondaryTreeLabels = {
    'originals': '照片视频原件',
    '录音': '录音',
    'wechat-media': '微信图片视频',
    'ai-index': 'AI 索引',
    'databases': '数据库',
    'documents': '文档',
    'document-versions': '文档历史版本',
    'materials': '素材',
    'projects': '项目文件夹',
  };

  Future<void> _setSecondaryTrees(List<String> trees) async {
    setState(() => _savingSecondary = true);
    try {
      final updated =
          await widget.api.updateConfig({'secondary_backup_trees': trees});
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingSecondary = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingSecondary = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Widget _secondaryTreesPicker(List<String> choices, List<String> chosen) {
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (final tree in choices)
          FilterChip(
            label: Text(_secondaryTreeLabels[tree] ?? tree),
            selected: chosen.contains(tree),
            onSelected: _savingSecondary
                ? null
                : (on) {
                    final next = [
                      for (final t in choices)
                        if (t == tree ? on : chosen.contains(t)) t,
                    ];
                    if (next.isEmpty) {
                      ScaffoldMessenger.of(context).showSnackBar(
                        const SnackBar(content: Text('至少要选一项')),
                      );
                      return;
                    }
                    _setSecondaryTrees(next);
                  },
          ),
      ],
    );
  }

  Future<void> _toggleSecondaryBackup(bool enabled) async {
    setState(() => _savingSecondary = true);
    try {
      final updated = await widget.api.updateConfig({
        'secondary_backup_enabled': enabled,
      });
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingSecondary = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(enabled ? '二级备份已开启，正在同步…' : '二级备份已关闭')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingSecondary = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<void> _setHomeZone(String zone) async {
    if (zone == _config?['home_time_zone']) return;
    setState(() => _savingZone = true);
    try {
      final updated = await widget.api.updateConfig({'home_time_zone': zone});
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingZone = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('常用时区已设为${_homeZoneLabel(zone)}')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingZone = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Widget _homeZoneRow() {
    final current = _config?['home_time_zone'] as String? ?? 'Asia/Shanghai';
    final zones = [
      for (final (id, _) in _homeZones) id,
      if (!_homeZones.any((z) => z.$1 == current)) current,
    ];
    // The zone names are long, so the menu sits under the hint, not
    // beside it.
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const _SettingTile(
          label: '常用时区',
          hint: '照片没有记录时区时，按这里理解拍摄时间；电脑上也按它显示照片时间',
        ),
        const SizedBox(height: 12),
        if (_savingZone)
          const SizedBox(
              height: 40, child: Align(widthFactor: 1, child: _Spinner()))
        else
          Container(
            height: 40,
            padding: const EdgeInsets.only(left: 16, right: 10),
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(20),
              border: Border.all(color: PbColors.border),
            ),
            child: Center(
              widthFactor: 1,
              child: DropdownButton<String>(
                key: const ValueKey('home-time-zone'),
                value: current,
                underline: const SizedBox.shrink(),
                isDense: true,
                dropdownColor: PbColors.surface2,
                borderRadius: BorderRadius.circular(PbRadii.navPill),
                iconEnabledColor: PbColors.text2,
                style: const TextStyle(
                    fontFamily: PbFonts.text,
                    fontFamilyFallback: PbFonts.fallback,
                    color: PbColors.text,
                    fontSize: 13),
                items: [
                  for (final zone in zones)
                    DropdownMenuItem(
                      value: zone,
                      child: Text(_homeZoneLabel(zone),
                          style: const TextStyle(fontSize: 13)),
                    ),
                ],
                onChanged: (zone) {
                  if (zone != null) _setHomeZone(zone);
                },
              ),
            ),
          ),
      ],
    );
  }

  Future<void> _pickWechatDataDir() async {
    final result = await FilePicker.platform.getDirectoryPath(
      dialogTitle: '选择微信数据所在的文件夹',
    );
    if (result == null) return;
    await _saveWechatDataDir(result);
  }

  /// Saves where WeChat's files are; empty goes back to WeChat's default
  /// location. The node looks for them only at start, hence the restart.
  Future<void> _saveWechatDataDir(String dir) async {
    setState(() => _savingWechat = true);
    try {
      final updated = await widget.api.updateConfig({'wechat_data_dir': dir});
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingWechat = false;
      });
      widget.onNeedsServerRestart?.call();
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
            content:
                Text(dir.isEmpty ? '已改回微信默认位置，正在重启服务…' : '微信数据位置已更新，正在重启服务…')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingWechat = false);
      final notFound = e is DioException && e.response?.statusCode == 400;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
            content: Text(notFound
                ? '这个文件夹里没有找到微信数据，请选 xwechat_files 或它所在的文件夹'
                : '操作失败: $e'),
            backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<void> _toggleWechatSync(bool enabled) async {
    setState(() => _savingWechat = true);
    try {
      final updated = await widget.api.updateConfig({
        'wechat_sync_enabled': enabled,
      });
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingWechat = false;
      });
      // The sync loop and loopback server start at server launch, so applying
      // the change needs a restart.
      widget.onNeedsServerRestart?.call();
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
            content: Text(enabled ? '微信同步已开启，正在重启服务…' : '微信同步已关闭，正在重启服务…')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingWechat = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  /// Turns 人物识别 on or off. The node reads the switch only when it
  /// starts, so either way it restarts. Turning it off asks first, and can
  /// also delete the face index; names, 称呼 and other marks are kept.
  Future<void> _toggleFaceRecognition(bool enabled) async {
    var deleteIndex = false;
    if (!enabled) {
      final answer = await _confirmFaceRecognitionOff();
      if (answer == null || !mounted) return;
      deleteIndex = answer;
    }
    setState(() => _savingFaces = true);
    try {
      final updated = await widget.api.updateConfig({
        'face_recognition_enabled': enabled,
      });
      if (!mounted) return;
      setState(() => _config = updated);
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingFaces = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
      return;
    }
    var message = enabled ? '人物识别已开启，正在重启服务…' : '人物识别已关闭，正在重启服务…';
    Object? deleteError;
    if (deleteIndex) {
      try {
        final removed = await widget.api.deleteFaceIndex();
        message = '人脸索引已删除，人物识别已关闭，正在重启服务…'
            '${removed ? '' : '（移动硬盘未连接，硬盘上的副本会在接上后被清空）'}';
      } catch (e) {
        deleteError = e;
      }
    }
    if (!mounted) return;
    setState(() => _savingFaces = false);
    ScaffoldMessenger.of(context).showSnackBar(deleteError == null
        ? SnackBar(content: Text(message))
        : SnackBar(
            content: Text('操作失败: $deleteError'),
            backgroundColor: _errorSnackBg));
    // The switch is saved either way; the restart applies it.
    widget.onNeedsServerRestart?.call();
  }

  /// Asks before turning 人物识别 off: null when cancelled, else whether to
  /// delete the face index too.
  Future<bool?> _confirmFaceRecognitionOff() {
    var deleteIndex = false;
    return showDialog<bool>(
      context: context,
      builder: (dialogContext) => StatefulBuilder(
        builder: (context, setDialogState) => AlertDialog(
          title: const Text('关闭人物识别'),
          content: SizedBox(
            width: 420,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const Text('关闭后不再识别新照片里的人。已起的名字、称呼等信息会保留，重新打开后自动对回。'),
                const SizedBox(height: 8),
                CheckboxListTile(
                  value: deleteIndex,
                  onChanged: (v) =>
                      setDialogState(() => deleteIndex = v ?? false),
                  title: const Text('同时删除人脸索引'),
                  controlAffinity: ListTileControlAffinity.leading,
                  contentPadding: EdgeInsets.zero,
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(dialogContext).pop(),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: () => Navigator.of(dialogContext).pop(deleteIndex),
              child: const Text('关闭'),
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _refreshWechatStatus() async {
    if (_config?['wechat_sync_enabled'] != true) return;
    try {
      final s = await widget.api.wechatStatus();
      if (mounted) setState(() => _wechatStatus = s);
    } catch (_) {
      // Loopback server may not be up yet (just enabled, awaiting restart).
    }
    if (WechatKeysInfo.fromStatus(_wechatStatus)?.needsRefresh ?? false) {
      await _detectWechatPlugin();
    }
  }

  /// Looks for the 微信 plugin while the keys need fetching, so a plugin
  /// installed meanwhile brings its button within one refresh.
  Future<void> _detectWechatPlugin() async {
    final detect = widget.detectWechatPlugin ?? WechatPlugin.detect;
    WechatPlugin? plugin;
    try {
      plugin = await detect();
    } catch (_) {
      plugin = null;
    }
    if (!mounted) return;
    if (plugin?.keysHelper != _wechatPlugin?.keysHelper) {
      setState(() => _wechatPlugin = plugin);
    }
  }

  /// 重新获取密钥: runs the plugin's key helper in a progress dialog, then
  /// re-syncs WeChat.
  Future<void> _refreshWechatKeys() async {
    final plugin = _wechatPlugin;
    if (plugin == null || _refreshingKeys) return;
    final refresher = widget.keyRefresher?.call(plugin) ??
        WechatKeyRefresher(helper: plugin.keysHelper);
    final flow = WechatKeyRefreshFlow(
      refresher: refresher,
      syncNow: widget.api.wechatSyncNow,
      status: widget.api.wechatStatus,
    );
    setState(() => _refreshingKeys = true);
    final running = flow.run();
    await showWechatKeyDialog(context, flow);
    // Closing while the node syncs leaves the sync to finish on its own.
    unawaited(running.whenComplete(() async {
      flow.dispose();
      if (!mounted) return;
      setState(() => _refreshingKeys = false);
      await _refreshWechatStatus();
      widget.onWechatKeysChanged?.call();
    }));
  }

  Future<void> _refreshLibraryStatus() async {
    try {
      final s = await widget.api.libraryStatus();
      if (mounted) setState(() => _libraryStatus = s);
    } catch (_) {
      // The node's loopback server may still be starting.
    }
  }

  Future<void> _syncWechatNow() async {
    setState(() => _syncingWechat = true);
    try {
      final s = await widget.api.wechatSyncNow();
      if (!mounted) return;
      setState(() {
        _wechatStatus = s;
        _syncingWechat = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('同步完成，新增 ${s['new_messages'] ?? 0} 条消息')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _syncingWechat = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('同步失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<void> _copyMcpConfig() async {
    try {
      final cfg = await widget.api.mcpConfig();
      await Clipboard.setData(ClipboardData(text: cfg));
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
            content: Text('MCP 配置已复制（含微信和照片库），粘贴到 Claude Code 的 MCP 设置即可')),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('获取配置失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  String _wechatStatusText() {
    final s = _wechatStatus;
    if (s == null) return '等待首次同步…';
    if (s['starting'] == true) return '正在启动…（如有系统弹窗，请点"允许"）';
    final keys = WechatKeysInfo.fromStatus(s);
    if (keys != null && keys.needsRefresh) {
      return keys.dbsFailing > 0
          ? '需要重新获取密钥（${keys.dbsFailing} 个数据库）'
          : '需要重新获取密钥';
    }
    final errors = (s['errors'] as List?) ?? const [];
    if (errors.isNotEmpty) {
      // An older node does not say whether the keys are at fault.
      return keys == null
          ? '需要重新获取密钥或同步出错（${errors.length} 项）'
          : '同步出错（${errors.length} 项）';
    }
    final last = (s['last_run_at'] as num?)?.toInt() ?? 0;
    if (last == 0) return '已开启，尚未同步';
    final dt = DateTime.fromMillisecondsSinceEpoch(last * 1000);
    final hh = dt.hour.toString().padLeft(2, '0');
    final mm = dt.minute.toString().padLeft(2, '0');
    return '最近同步 ${dt.month}月${dt.day}日 $hh:$mm';
  }

  /// Lines under the sync status: how many of each kind's messages have their
  /// file on this machine, and when the chat store was last copied to the
  /// external drive. Images and videos split into the original copy and a
  /// thumbnail or cover only: for old history WeChat often keeps nothing else
  /// on the Mac.
  List<String> _wechatMediaLines() {
    final s = _wechatStatus;
    if (s == null) return const [];
    final lines = <String>[];
    final link = s['link'];
    if (link is Map) {
      final split = <String>[];
      final linkedParts = <String>[];
      var thumbOnlyTotal = 0;
      for (final (kind, label, originalLabel, thumbLabel) in const [
        ('image', '图片', '原图', '仅缩略图'),
        ('video', '视频', '原视频', '仅封面'),
        ('file', '文件', null, null),
        ('voice', '语音', null, null),
      ]) {
        final c = link[kind];
        if (c is! Map) continue;
        final total = (c['total'] as num?)?.toInt() ?? 0;
        if (total == 0) continue;
        final original = c['original'];
        final thumbOnly = c['thumb_only'];
        if (originalLabel != null &&
            thumbLabel != null &&
            original is num &&
            thumbOnly is num) {
          thumbOnlyTotal += thumbOnly.toInt();
          split.add('$label：$originalLabel ${_thousands(original.toInt())}'
              ' · $thumbLabel ${_thousands(thumbOnly.toInt())}'
              ' · 共 ${_thousands(total)}');
          continue;
        }
        final linked = (c['linked'] as num?)?.toInt() ?? 0;
        linkedParts.add('$label ${_thousands(linked)}/${_thousands(total)}');
      }
      lines.addAll(split);
      if (thumbOnlyTotal > 0) {
        lines.add('电脑微信里只有缩略图的旧图片和视频，任我存只能备份到缩略图');
      }
      if (linkedParts.isNotEmpty) lines.add('已关联：${linkedParts.join(' · ')}');
      final at = (s['snapshot_at'] as num?)?.toInt() ?? 0;
      lines.add(at == 0
          ? '移动硬盘上的聊天记录快照：尚未生成'
          : '移动硬盘上的聊天记录快照：${_dayClock(DateTime.fromMillisecondsSinceEpoch(at * 1000))}');
    }
    final ocr = s['ocr'];
    if (ocr is Map) {
      final total = (ocr['total'] as num?)?.toInt() ?? 0;
      final done = (ocr['done'] as num?)?.toInt() ?? 0;
      if (ocr['ready'] != true) {
        if (total > 0) lines.add('图片/视频封面文字识别：未开启（缺少识别工具）');
      } else if (total > 0) {
        lines.add('图片/视频封面文字识别：已识别 ${_thousands(done)}/${_thousands(total)}');
      }
    }
    final asr = s['asr'];
    if (asr is Map) {
      final total = (asr['total'] as num?)?.toInt() ?? 0;
      final done = (asr['done'] as num?)?.toInt() ?? 0;
      if (asr['ready'] != true) {
        if (total > 0) lines.add('语音/视频转文字：未开启（缺少转写工具）');
      } else if (total > 0) {
        lines.add('语音/视频转文字：已转写 ${_thousands(done)}/${_thousands(total)}');
      }
    }
    final media = s['media'];
    final failed = media is Map ? (media['failed'] as num?)?.toInt() ?? 0 : 0;
    if (failed > 0) lines.add('媒体导入失败 $failed 个');
    return lines;
  }

  /// "今天 14:03" for today, else "9月28日 14:03".
  static String _dayClock(DateTime t) {
    final now = DateTime.now();
    final hm =
        '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}';
    if (t.year == now.year && t.month == now.month && t.day == now.day) {
      return '今天 $hm';
    }
    return '${t.month}月${t.day}日 $hm';
  }

  static String _thousands(int n) {
    final digits = n.toString();
    final b = StringBuffer();
    for (var i = 0; i < digits.length; i++) {
      if (i > 0 && (digits.length - i) % 3 == 0) b.write(',');
      b.write(digits[i]);
    }
    return b.toString();
  }

  /// The 人物识别 line from /library/status's "faces" object; '' when the
  /// node sends none (no face runtime, an older node) or has nothing yet.
  String _facesLine(Map<String, dynamic> s) {
    final f = s['faces'];
    if (f is! Map) return '';
    if (f['enabled'] == false) return '人物识别：已关闭';
    int n(String key) => (f[key] as num?)?.toInt() ?? 0;
    final total = n('total');
    if (total == 0) return '';
    final failed = n('failed');
    return '人物识别：已处理 ${_thousands(n('done'))}/${_thousands(total)} 张，'
        '找到 ${_thousands(n('faces'))} 张脸，归成 ${_thousands(n('people'))} 个人'
        '${failed > 0 ? '，失败 ${_thousands(failed)}' : ''}';
  }

  /// The 时间线 line from /library/status's "timeline" object; '' when the
  /// node sends none (no timeline runtime, an older node).
  String _timelineLine(Map<String, dynamic> s) {
    final t = s['timeline'];
    if (t is! Map) return '';
    String str(String k) => (t[k] as String?) ?? '';
    int n(String k) => (t[k] as num?)?.toInt() ?? 0;
    final from = str('done_from');
    switch (str('state')) {
      case 'error':
        return '时间线：出错（${str('error')}），1 小时后重试';
      case 'building':
        final head = str('reason') == 'zone' ? '时间线：常用时区改了，正在重新整理' : '时间线：正在整理';
        return from.isEmpty ? head : '$head，已完成到 $from';
      case 'ready':
        final at = n('updated_at');
        return '时间线：已整理 ${_thousands(n('days'))} 天、${_thousands(n('trips'))} 次旅行'
            '${at > 0 ? '，最近更新 ${_dayClock(DateTime.fromMillisecondsSinceEpoch(at * 1000))}' : ''}';
    }
    return '';
  }

  /// Progress lines under "AI 助手".
  List<String> _libraryLines() {
    final s = _libraryStatus;
    if (s == null) return const ['等待节点启动…'];
    if (s['ready'] != true) {
      return [
        _facesLine(s),
        _timelineLine(s),
        ...((s['waiting'] as List?) ?? const []).cast<String>(),
      ].where((l) => l.isNotEmpty).toList();
    }
    String line(String key, String label, String verb) {
      final m = s[key];
      if (m is! Map) return '';
      final done = (m['done'] as num?)?.toInt() ?? 0;
      final total = (m['total'] as num?)?.toInt() ?? 0;
      final failed = (m['failed'] as num?)?.toInt() ?? 0;
      return total == 0
          ? ''
          : '$label：$verb ${_thousands(done)}/${_thousands(total)}'
              '${failed > 0 ? '，失败 ${_thousands(failed)}' : ''}';
    }

    final at = (s['snapshot_at'] as num?)?.toInt() ?? 0;
    return [
      line('ocr', '照片文字识别', '已识别'),
      line('places', '地名', '已查'),
      line('transcripts', '视频转写', '已转写'),
      _facesLine(s),
      _timelineLine(s),
      at == 0
          ? '移动硬盘上的索引快照：尚未生成'
          : '移动硬盘上的索引快照：${_dayClock(DateTime.fromMillisecondsSinceEpoch(at * 1000))}',
      ...((s['waiting'] as List?) ?? const []).cast<String>(),
    ].where((l) => l.isNotEmpty).toList();
  }

  Future<void> _toggleLaunchAtLogin(bool enabled) async {
    final launcher = _launcher;
    if (launcher == null) return;
    setState(() => _launchAtLogin = enabled);
    try {
      await launcher.setEnabled(enabled, await SharedPreferences.getInstance());
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(enabled ? '已开启开机自动启动' : '已关闭开机自动启动')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _launchAtLogin = !enabled);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<void> _toggleMobileBackup(bool enabled) async {
    setState(() => _savingMobileBackup = true);
    try {
      final updated = await widget.api.updateConfig({
        'mobile_backup_enabled': enabled,
      });
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingMobileBackup = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(enabled ? '手机备份已开启' : '手机备份已关闭')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingMobileBackup = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<void> _pickSecondaryFolder() async {
    final result = await FilePicker.platform.getDirectoryPath(
      dialogTitle: '选择二级备份目录',
    );
    if (result == null) return;
    setState(() => _savingSecondary = true);
    try {
      final updated = await widget.api.updateConfig({
        'secondary_backup_dir': result,
      });
      if (!mounted) return;
      setState(() {
        _config = updated;
        _savingSecondary = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('二级备份目录已更新')),
      );
    } catch (e) {
      if (!mounted) return;
      setState(() => _savingSecondary = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('操作失败: $e'), backgroundColor: _errorSnackBg),
      );
    }
  }

  Future<bool> _savePrimaryFolder(String path) async {
    final nextPath = path.trim();
    if (nextPath.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('请输入存储目录路径')),
      );
      return false;
    }

    setState(() => _saving = true);
    try {
      final updated = await widget.api.updateConfig({'data_dir': nextPath});
      if (!mounted) return false;
      setState(() {
        _config = updated;
        _saving = false;
      });
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('存储目录已更新，正在重启服务…')),
      );
      widget.onNeedsServerRestart?.call();
      return true;
    } catch (e) {
      if (!mounted) return false;
      setState(() => _saving = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('更新失败: $e'), backgroundColor: _errorSnackBg),
      );
      return false;
    }
  }

  Map<String, dynamic> get _remoteBackupStatus {
    final raw = _config?['remote_backup'];
    if (raw is Map) {
      return Map<String, dynamic>.from(raw);
    }
    return const {};
  }

  String get _remoteBackupText {
    final status = _remoteBackupStatus;
    if (_config?['mobile_backup_enabled'] != true) {
      return '远程通道未启用';
    }
    if (status['running'] == true) {
      final address = status['public_address'] as String? ?? '';
      final port = (status['public_port'] as num?)?.toInt();
      return address.isNotEmpty && port != null
          ? '远程通道已连接 $address:$port'
          : '远程通道已连接';
    }
    final state = status['state'] as String? ?? '';
    if (state == 'error') return '远程通道异常，查看网络日志';
    if (state == 'disabled') return '远程通道未连接';
    if (state == 'secondary') return '手机在外面时由主节点提供服务';
    return '远程通道启动中';
  }

  Future<void> _showPrimaryFolderDialog() async {
    final controller = TextEditingController(
      text: _config?['data_dir'] as String? ?? '',
    );
    String? pickerError;
    bool browsing = false;

    await showDialog<void>(
      context: context,
      builder: (dialogContext) {
        return StatefulBuilder(
          builder: (context, setDialogState) {
            return AlertDialog(
              title: const Text('更改存储位置'),
              content: SizedBox(
                width: 520,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    TextField(
                      controller: controller,
                      autofocus: true,
                      decoration: const InputDecoration(
                        labelText: '存储路径',
                        hintText: '/Volumes/Drive/rwc',
                      ),
                    ),
                    if (pickerError != null) ...[
                      const SizedBox(height: 8),
                      Text(pickerError!,
                          style: const TextStyle(
                              color: PbColors.coral, fontSize: 12)),
                    ],
                  ],
                ),
              ),
              actions: [
                TextButton(
                  onPressed:
                      _saving ? null : () => Navigator.of(dialogContext).pop(),
                  child: const Text('取消'),
                ),
                TextButton.icon(
                  onPressed: browsing || _saving
                      ? null
                      : () async {
                          setDialogState(() {
                            browsing = true;
                            pickerError = null;
                          });
                          try {
                            final result =
                                await FilePicker.platform.getDirectoryPath(
                              dialogTitle: '选择存储位置',
                            );
                            if (result != null) controller.text = result;
                          } catch (_) {
                            pickerError = '目录选择器打不开，请直接输入路径保存';
                          } finally {
                            if (dialogContext.mounted) {
                              setDialogState(() => browsing = false);
                            }
                          }
                        },
                  icon: const Icon(Icons.folder_open_rounded, size: 16),
                  label: Text(browsing ? '打开中…' : '浏览'),
                ),
                FilledButton(
                  onPressed: _saving
                      ? null
                      : () async {
                          final saved =
                              await _savePrimaryFolder(controller.text);
                          if (saved && dialogContext.mounted) {
                            Navigator.of(dialogContext).pop();
                          }
                        },
                  child: const Text('保存'),
                ),
              ],
            );
          },
        );
      },
    );

    controller.dispose();
  }

  Future<void> _removeDevice(Map<String, dynamic> device) async {
    final name = device['name'] ?? '未知设备';
    final id = device['id'] as String?;
    if (id == null) return;

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('移除设备'),
        content: Text('确认移除「$name」？'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: FilledButton.styleFrom(
              backgroundColor: PbColors.coral,
              foregroundColor: const Color(0xFF2B0B04),
            ),
            child: const Text('移除'),
          ),
        ],
      ),
    );

    if (confirmed != true) return;
    try {
      await widget.api.deleteDevice(id);
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('移除失败: $e'), backgroundColor: _errorSnackBg),
      );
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

  String _formatTime(String? iso) {
    if (iso == null) return '';
    final dt = DateTime.tryParse(iso);
    if (dt == null) return iso;
    final diff = DateTime.now().difference(dt);
    if (diff.inMinutes < 1) return '刚刚';
    if (diff.inHours < 1) return '${diff.inMinutes} 分钟前';
    if (diff.inDays < 1) return '${diff.inHours} 小时前';
    if (diff.inDays < 7) return '${diff.inDays} 天前';
    return '${dt.year}-${dt.month.toString().padLeft(2, '0')}-${dt.day.toString().padLeft(2, '0')}';
  }

  String _formatBytes(num bytes) {
    if (bytes < 1024) return '$bytes B';
    if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
    if (bytes < 1024 * 1024 * 1024) {
      return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
    }
    return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(1)} GB';
  }

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          const _Header(),
          Expanded(
            child: _loading
                ? const Center(
                    child: CircularProgressIndicator(strokeWidth: 2.5))
                : SingleChildScrollView(
                    padding: const EdgeInsets.fromLTRB(
                        _kSidePadding, 0, _kSidePadding, 48),
                    child: _CardGrid(sections: _sections(context)),
                  ),
          ),
        ],
      ),
    );
  }

  /// The page's cards in order, each with the warnings that follow it.
  List<_Section> _sections(BuildContext context) {
    final secondaryDir = _config?['secondary_backup_dir'] as String? ?? '';
    final wechatDir = _config?['wechat_data_dir'] as String? ?? '';
    final secondaryMode = _config?['secondary_backup_mode'] as String?;
    final secondaryTrees =
        ((_config?['secondary_backup_trees'] as List?) ?? const [])
            .cast<String>();
    final secondaryTreeChoices =
        ((_config?['secondary_backup_tree_choices'] as List?) ?? const [])
            .cast<String>();
    return [
      _Section(
        _Card(
          title: '存储',
          children: [
            _SettingTile(
              label: '备份位置',
              hint: _config?['data_dir'] as String? ?? '未设置',
              hintStyle: _mono,
              trailing: FilledButton.tonalIcon(
                onPressed: _saving ? null : _showPrimaryFolderDialog,
                style: _outlinePill,
                icon: const Icon(Icons.folder_open_rounded, size: 16),
                label: const Text('更改'),
              ),
            ),
            if (_status != null) ...[
              const SizedBox(height: 14),
              _StorageBar(
                used: (_status!['disk_used'] as num?)?.toInt() ?? 0,
                total: (_status!['disk_total'] as num?)?.toInt() ?? 1,
                free: (_status!['disk_free'] as num?)?.toInt() ?? 0,
                formatBytes: _formatBytes,
              ),
            ],
          ],
        ),
        after: [
          if (desktopStorageWarning(StorageHealthInfo.fromStatus(_status),
                  dataDir: _config?['data_dir'] as String?,
                  os: currentDesktopOs())
              case final warning?)
            RelayCertBanner(text: warning, maxLines: 3),
        ],
      ),
      _Section(
        _Card(
          title: '手机备份',
          children: [
            _SettingTile(
              label: '允许手机备份',
              hint: _config?['mobile_backup_enabled'] == true
                  ? _remoteBackupText
                  : '关闭后手机无法连接到这台电脑备份',
              trailing: _savingMobileBackup
                  ? const _Spinner()
                  : Switch(
                      value: _config?['mobile_backup_enabled'] == true,
                      onChanged: _toggleMobileBackup,
                    ),
            ),
            if (_launcher != null) ...[
              const _Hairline(),
              _SettingTile(
                label: '开机自动启动',
                hint: _launchAtLogin == false
                    ? '关闭后,Mac 重启或本应用意外退出时,手机将无法备份'
                    : '登录 Mac 后自动运行;意外退出会自动重新打开',
                trailing: Switch(
                  value: _launchAtLogin ?? false,
                  onChanged:
                      _launchAtLogin == null ? null : _toggleLaunchAtLogin,
                ),
              ),
            ],
          ],
        ),
        after: [
          if (relayCertWarning(RelayCertInfo.fromStatus(_status))
              case final warning?)
            RelayCertBanner(text: warning),
        ],
      ),
      _Section(
        _Card(
          title: '电脑上的 AI',
          children: [
            _SettingTile(
              label: '允许手机控制 AI',
              hint: '打开后，可以在手机上让这台电脑上的 Claude Code 开对话、改文件、运行命令',
              trailing: AgentOperateSwitch(
                  baseUrl: widget.api.baseUrl,
                  localToken: widget.api.localToken),
            ),
          ],
        ),
      ),
      _Section(
        _Card(
          title: '调度助手',
          children: [
            DispatchSettingsCard(
                api: DispatchSettingsClient(widget.api.baseUrl,
                    localToken: widget.api.localToken)),
          ],
        ),
      ),
      _Section(
        _Card(
          title: '主机互联',
          children: [
            MeshDesktopCard(
                api: MeshNodeClient(widget.api.baseUrl,
                    localToken: widget.api.localToken)),
          ],
        ),
      ),
      _Section(
        _Card(
          title: '插件',
          subtitle: '备份以外的功能都是插件，可以单独关掉；关掉的插件完全不运行',
          children: [
            PluginsCard(
                api: PluginsClient(widget.api.baseUrl,
                    localToken: widget.api.localToken)),
          ],
        ),
      ),
      _Section(_Card(
        title: '已连接设备',
        subtitle: '已连接到这台电脑的手机和设备',
        trailing: IconButton(
          icon: const Icon(Icons.refresh_rounded, size: 18),
          tooltip: '刷新',
          onPressed: _load,
        ),
        children: [
          if (_devices.isEmpty)
            const Padding(
              padding: EdgeInsets.symmetric(vertical: 12),
              child: Center(
                child: Text('暂无已连接设备',
                    style: TextStyle(color: PbColors.text2, fontSize: 13)),
              ),
            )
          else
            for (final (i, d) in _devices.indexed) ...[
              if (i > 0) const SizedBox(height: 8),
              _DeviceRow(
                device: d,
                icon: _platformIcon(d['platform'] as String? ?? ''),
                lastSync: _formatTime(d['last_sync'] as String?),
                onRemove: () => _removeDevice(d),
              ),
            ],
        ],
      )),
      _Section(_Card(
        title: '导入照片',
        children: [
          _SettingTile(
            label: '从文件夹导入',
            hint: '把旧硬盘/电脑里的照片、视频导入库中。仅复制,原文件不动;重复的自动跳过',
            trailing: FilledButton.tonalIcon(
              onPressed:
                  _importStatus?['running'] == true ? null : _pickAndImport,
              style: _outlinePill,
              icon: const Icon(Icons.folder_open_rounded, size: 16),
              label: const Text('选择文件夹'),
            ),
          ),
          // Only show progress once an import is running or has run —
          // otherwise total==0 makes the bar indeterminate (endlessly
          // animating) even though nothing is importing.
          if (_importStatus != null &&
              (_importStatus!['running'] == true ||
                  ((_importStatus!['total'] ?? 0) as int) > 0)) ...[
            const SizedBox(height: 14),
            Builder(builder: (_) {
              final s = _importStatus!;
              final stopped = desktopImportStoppedLine(s,
                  dataDir: _config?['data_dir'] as String?,
                  os: currentDesktopOs());
              final total = (s['total'] ?? 0) as int;
              final done = ((s['imported'] ?? 0) as int) +
                  ((s['skipped'] ?? 0) as int) +
                  ((s['failed'] ?? 0) as int);
              final running = s['running'] == true;
              return Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  _Bar(value: total > 0 ? done / total : null),
                  const SizedBox(height: 8),
                  Text(
                    running
                        ? '导入中 $done / $total · 正在:${s['current'] ?? ''}'
                        : stopped ??
                            '完成:导入 ${s['imported'] ?? 0},跳过重复 ${s['skipped'] ?? 0}'
                                '${(s['failed'] ?? 0) != 0 ? ',失败 ${s['failed']}' : ''}',
                    style: _hint,
                  ),
                ],
              );
            }),
          ],
        ],
      )),
      _Section(_Card(title: '时区', children: [_homeZoneRow()])),
      _Section(
        _Card(
          title: '二级备份',
          children: [
            _SettingTile(
              label: '启用二级备份',
              hint: '自动把选中的内容复制到第二个位置，降低单盘故障风险',
              trailing: _savingSecondary
                  ? const _Spinner()
                  : Switch(
                      value: _config?['secondary_backup_enabled'] == true,
                      onChanged: (_config?['secondary_backup_dir'] ?? '') == ''
                          ? null
                          : _toggleSecondaryBackup,
                    ),
            ),
            const _Hairline(),
            _SettingTile(
              label: '备份路径',
              hint: secondaryDir.isNotEmpty ? secondaryDir : '未配置',
              hintStyle: secondaryDir.isNotEmpty
                  ? _mono
                  : _mono.copyWith(color: PbColors.text3),
              trailing: FilledButton.tonalIcon(
                onPressed: _savingSecondary ? null : _pickSecondaryFolder,
                style: _outlinePill,
                icon: const Icon(Icons.folder_open_rounded, size: 16),
                label: const Text('选择'),
              ),
            ),
            if (secondaryDir.isNotEmpty && secondaryTreeChoices.isNotEmpty) ...[
              const _Hairline(),
              const Text('备份内容', style: _label),
              const SizedBox(height: 10),
              _secondaryTreesPicker(secondaryTreeChoices, secondaryTrees),
              const SizedBox(height: 8),
              Text(
                secondaryTrees.contains('projects')
                    ? '项目文件夹按原样复制（含 .git），源里删掉的文件备份里也会删；每晚 2–5 点同步一次'
                    : '只复制选中的内容；取消某项后，已经复制过去的部分会留在备份盘上',
                style: _hint,
              ),
            ],
            if (_config?['secondary_backup_enabled'] == true) ...[
              const _Hairline(),
              const Text('备份时机', style: _label),
              const SizedBox(height: 10),
              SegmentedButton<String>(
                segments: const [
                  ButtonSegment(
                    value: 'immediate',
                    label: Text('同时备份'),
                    icon: Icon(Icons.bolt_rounded, size: 15),
                  ),
                  ButtonSegment(
                    value: 'idle',
                    label: Text('空闲时再备份'),
                    icon: Icon(Icons.nightlight_round, size: 15),
                  ),
                ],
                selected: {secondaryMode == 'idle' ? 'idle' : 'immediate'},
                showSelectedIcon: false,
                onSelectionChanged:
                    _savingSecondary ? null : (s) => _setSecondaryMode(s.first),
              ),
              const SizedBox(height: 8),
              Text(
                secondaryMode == 'idle'
                    ? '上传时不占磁盘,等没有备份活动了再复制,传大数据更快'
                    : '每传完一个就立刻复制,最安全,但会和上传抢磁盘',
                style: _hint,
              ),
              const SizedBox(height: 12),
              _StatusPill(
                active: _config?['secondary_backup_syncing'] != true,
                text: _config?['secondary_backup_syncing'] == true
                    ? '同步中…'
                    : '已启用',
              ),
            ],
          ],
        ),
        after: [
          if (_config?['secondary_backup_enabled'] == true)
            if (desktopSecondaryStorageNote(
                    StorageHealthInfo.fromStatus(_status))
                case final note?)
              RelayCertBanner(text: note, maxLines: 3),
        ],
      ),
      if (_status != null)
        _Section(_Card(
          title: '统计',
          children: [
            Row(
              children: [
                _StatCard(
                  icon: Icons.photo_library_rounded,
                  label: '图片',
                  value: '${_status!['photo_count'] ?? 0}',
                ),
                const SizedBox(width: 10),
                _StatCard(
                  icon: Icons.videocam_rounded,
                  label: '视频',
                  value: '${_status!['video_count'] ?? 0}',
                ),
                const SizedBox(width: 10),
                _StatCard(
                  icon: Icons.pending_rounded,
                  label: '缩略图队列',
                  value: '${_status!['thumb_queue'] ?? 0}',
                ),
              ],
            ),
          ],
        )),
      _Section(_Card(
        title: 'AI 助手',
        subtitle:
            '让 Claude 通过 MCP 查你的照片、视频、录音和微信：按时间、地点、图中文字和照片里的人找照片，替你整理相册。仅本机可访问。',
        children: [
          for (final (i, line) in _libraryLines().indexed) ...[
            if (i > 0) const SizedBox(height: 6),
            Text(line, style: _hint),
          ],
          // Older nodes don't send the key: no switch for them.
          if (_config?.containsKey('face_recognition_enabled') == true) ...[
            const _Hairline(),
            _SettingTile(
              label: '人物识别',
              hint: '认出照片里的人，归成一个个人物（只在本机处理）',
              trailing: _savingFaces
                  ? const _Spinner()
                  : Switch(
                      key: const ValueKey('face-recognition-switch'),
                      value: _config?['face_recognition_enabled'] == true,
                      onChanged: _toggleFaceRecognition,
                    ),
            ),
          ],
          const SizedBox(height: 16),
          Align(
            alignment: Alignment.centerLeft,
            child: FilledButton.tonalIcon(
              onPressed: _copyMcpConfig,
              style: _outlinePill,
              icon: const Icon(Icons.copy_rounded, size: 16),
              label: const Text('复制 MCP 配置'),
            ),
          ),
        ],
      )),
      _Section(_Card(
        title: '微信聊天记录',
        children: [
          _SettingTile(
            label: '同步微信聊天记录',
            hint: '把本机微信的聊天记录，连同图片、视频、文件，备份到节点，供 Claude 通过 MCP 查询。'
                '需先用取密钥工具获取密钥；仅本机可访问。',
            trailing: _savingWechat
                ? const _Spinner()
                : Switch(
                    value: _config?['wechat_sync_enabled'] == true,
                    onChanged: _toggleWechatSync,
                  ),
          ),
          const _Hairline(),
          _SettingTile(
            label: '微信数据位置',
            hint: wechatDir.isNotEmpty ? wechatDir : '微信默认位置（本机）',
            hintStyle: wechatDir.isNotEmpty
                ? _mono
                : _mono.copyWith(color: PbColors.text3),
            trailing: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (wechatDir.isNotEmpty) ...[
                  TextButton(
                    onPressed:
                        _savingWechat ? null : () => _saveWechatDataDir(''),
                    child: const Text('恢复默认'),
                  ),
                  const SizedBox(width: 6),
                ],
                FilledButton.tonalIcon(
                  onPressed: _savingWechat ? null : _pickWechatDataDir,
                  style: _outlinePill,
                  icon: const Icon(Icons.folder_open_rounded, size: 16),
                  label: const Text('选择'),
                ),
              ],
            ),
          ),
          if (_config?['wechat_sync_enabled'] == true) ...[
            if (WechatKeysInfo.fromStatus(_wechatStatus)?.needsRefresh ??
                false) ...[
              const SizedBox(height: 14),
              RelayCertBanner(
                text: _wechatPlugin == null
                    ? '$wechatKeysNotice$wechatKeysPluginHint'
                    : wechatKeysNotice,
                maxLines: 4,
              ),
              if (_wechatPlugin != null) ...[
                const SizedBox(height: 12),
                FilledButton.icon(
                  key: const ValueKey('wechat-refresh-keys'),
                  onPressed: _refreshingKeys ? null : _refreshWechatKeys,
                  style: _amberPill,
                  icon: const Icon(Icons.key_rounded, size: 16),
                  label: const Text('重新获取密钥'),
                ),
              ],
            ],
            const SizedBox(height: 14),
            _StatusPill(
              active: (_wechatStatus?['errors'] as List?)?.isEmpty ?? true,
              text: _wechatStatusText(),
            ),
            for (final line in _wechatMediaLines()) ...[
              const SizedBox(height: 6),
              Text(line, style: _hint),
            ],
            const SizedBox(height: 14),
            FilledButton.tonalIcon(
              onPressed: _syncingWechat ? null : _syncWechatNow,
              style: _outlinePill,
              icon: _syncingWechat
                  ? const SizedBox(
                      width: 14,
                      height: 14,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.sync_rounded, size: 16),
              label: const Text('立即同步'),
            ),
          ],
        ],
      )),
      _Section(_Card(
        title: '网络',
        children: [
          _NetworkStatus(
            api: widget.api,
            config: _config,
            onLogs: () => _showNetworkLogs(context),
          ),
        ],
      )),
      if (_members != null && (_config?['node_id'] as String? ?? '').isNotEmpty)
        _Section(_Card(
          title: '用户管理',
          subtitle: '其他用户用自己的手机号登录任我存，就能备份到这台电脑',
          children: [
            MembersPanel(
              nodeId: _config!['node_id'] as String,
              service: _members!,
              // The node takes the change at once, not at its next look.
              onChanged: (_) => widget.api.syncNodeUsers().ignore(),
            ),
          ],
        )),
      _Section(_Card(
        title: '共享',
        children: [
          _SettingTile(
            label: '在时间线显示共享给我的照片',
            hint: '别人共享给你的相册里的照片，按日期显示在「图片」里',
            trailing: Switch(
              key: const ValueKey('settings-include-shared'),
              value: _includeShared,
              onChanged: (on) {
                setState(() => _includeShared = on);
                SharedPhotosPref.save(on);
              },
            ),
          ),
        ],
      )),
      _Section(_Card(
        title: '账号',
        children: [
          ListTile(
            contentPadding: const EdgeInsets.symmetric(horizontal: 6),
            leading: const Icon(Icons.account_circle_outlined,
                color: PbColors.text2),
            title: Text(_accountDisplay.isEmpty ? '未登录' : _accountDisplay,
                style: _label),
            subtitle: _isLoggedIn
                ? const Text('已登录', style: _hint)
                : const Text('未登录', style: _hint),
          ),
          if (_isLoggedIn)
            ListTile(
              contentPadding: const EdgeInsets.symmetric(horizontal: 6),
              leading: const Icon(Icons.logout_rounded, color: PbColors.coral),
              title: const Text('退出登录',
                  style: TextStyle(
                      color: PbColors.coral,
                      fontSize: 14,
                      fontWeight: FontWeight.w600)),
              onTap: () async {
                final confirmed = await showDialog<bool>(
                  context: context,
                  builder: (ctx) => AlertDialog(
                    title: const Text('退出登录'),
                    content: const Text('退出后手机将无法备份，确认退出？'),
                    actions: [
                      TextButton(
                        onPressed: () => Navigator.pop(ctx, false),
                        child: const Text('取消'),
                      ),
                      TextButton(
                        onPressed: () => Navigator.pop(ctx, true),
                        child: const Text('退出',
                            style: TextStyle(color: PbColors.coral)),
                      ),
                    ],
                  ),
                );
                if (confirmed == true && context.mounted) {
                  widget.onLogout?.call();
                }
              },
            ),
        ],
      )),
    ];
  }
}

/// The primary action inside a card: the theme's amber pill at the card
/// buttons' 40-high size.
final ButtonStyle _amberPill = FilledButton.styleFrom(
  minimumSize: const Size(64, 40),
  padding: const EdgeInsets.symmetric(horizontal: 16),
  shape: const StadiumBorder(),
  textStyle: const TextStyle(
    fontFamily: PbFonts.text,
    fontFamilyFallback: PbFonts.fallback,
    fontSize: 13,
    fontWeight: FontWeight.w600,
  ),
);

/// The secondary buttons inside a card: a 40-high outline pill. They stay
/// [FilledButton]s, as they were.
final ButtonStyle _outlinePill = FilledButton.styleFrom(
  backgroundColor: Colors.transparent,
  foregroundColor: PbColors.text,
  iconColor: PbColors.text2,
  disabledBackgroundColor: Colors.transparent,
  disabledForegroundColor: PbColors.text3,
  disabledIconColor: PbColors.text3,
  side: const BorderSide(color: PbColors.border),
  minimumSize: const Size(64, 40),
  padding: const EdgeInsets.symmetric(horizontal: 16),
  shape: const StadiumBorder(),
  textStyle: const TextStyle(
    fontFamily: PbFonts.text,
    fontFamilyFallback: PbFonts.fallback,
    fontSize: 13,
    fontWeight: FontWeight.w600,
  ),
);

/// The page header: 设置 (30 bold) over one line of text2, with the rest of
/// the row a window drag area.
class _Header extends StatelessWidget {
  const _Header();

  @override
  Widget build(BuildContext context) {
    return const Padding(
      padding: EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 22),
      child: SizedBox(
        height: 60,
        child: Row(
          children: [
            Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '设置',
                  style: TextStyle(
                    color: PbColors.text,
                    fontSize: 30,
                    height: 38 / 30,
                    letterSpacing: 0.5,
                    fontWeight: FontWeight.w700,
                  ),
                ),
                SizedBox(height: 4),
                Text(
                  '存储位置、手机备份、AI 助手和微信聊天记录',
                  maxLines: 1,
                  style: TextStyle(
                      color: PbColors.text2, fontSize: 13, height: 18 / 13),
                ),
              ],
            ),
            Expanded(child: DragToMoveArea(child: SizedBox.expand())),
          ],
        ),
      ),
    );
  }
}

/// One card of the page, and the warnings shown under it across the full
/// width.
class _Section {
  final Widget card;
  final List<Widget> after;

  const _Section(this.card, {this.after = const []});
}

/// The cards in one column, or paired up in two when the page is wide
/// enough, in the same order. A card's warnings follow its row at full
/// width, so they never wrap into a narrow column.
class _CardGrid extends StatelessWidget {
  final List<_Section> sections;

  const _CardGrid({required this.sections});

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, constraints) {
      final twoColumns = constraints.maxWidth >= 2 * _kColumnMin + _kCardGap;
      final children = <Widget>[];
      void add(Widget child, double gap) {
        if (children.isNotEmpty) children.add(SizedBox(height: gap));
        children.add(child);
      }

      if (!twoColumns) {
        for (final s in sections) {
          add(s.card, _kCardGap);
          for (final w in s.after) {
            add(w, 10);
          }
        }
      } else {
        for (var i = 0; i < sections.length; i += 2) {
          final a = sections[i];
          final b = i + 1 < sections.length ? sections[i + 1] : null;
          add(
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Expanded(child: a.card),
                const SizedBox(width: _kCardGap),
                Expanded(child: b?.card ?? const SizedBox.shrink()),
              ],
            ),
            _kCardGap,
          );
          for (final w in [...a.after, ...?b?.after]) {
            add(w, 10);
          }
        }
      }
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: children,
      );
    });
  }
}

/// A surface card: radius 22, a hairline border, padding 18, and a 16/22
/// bold title with an optional line under it and an optional action.
class _Card extends StatelessWidget {
  final String title;
  final String? subtitle;
  final Widget? trailing;
  final List<Widget> children;

  const _Card({
    required this.title,
    this.subtitle,
    this.trailing,
    required this.children,
  });

  @override
  Widget build(BuildContext context) {
    // A Material, not a decorated box: the 账号 rows ink on it.
    return Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.card),
        side: const BorderSide(color: PbColors.hairline),
      ),
      child: Padding(
        padding: const EdgeInsets.all(18),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        title,
                        style: const TextStyle(
                          color: PbColors.text,
                          fontSize: 16,
                          height: 22 / 16,
                          fontWeight: FontWeight.w700,
                        ),
                      ),
                      if (subtitle != null) ...[
                        const SizedBox(height: 2),
                        Text(subtitle!, style: _hint),
                      ],
                    ],
                  ),
                ),
                if (trailing != null) trailing!,
              ],
            ),
            const SizedBox(height: 16),
            ...children,
          ],
        ),
      ),
    );
  }
}

/// A setting: its name (14 semibold) over a hint (12 text2), and the
/// control on the right.
class _SettingTile extends StatelessWidget {
  final String label;
  final String? hint;
  final TextStyle hintStyle;
  final Widget? trailing;

  const _SettingTile({
    required this.label,
    this.hint,
    this.hintStyle = _hint,
    this.trailing,
  });

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(label, style: _label),
              if (hint != null) ...[
                const SizedBox(height: 2),
                Text(hint!, style: hintStyle),
              ],
            ],
          ),
        ),
        if (trailing != null) ...[
          const SizedBox(width: 12),
          trailing!,
        ],
      ],
    );
  }
}

/// The line between two settings in a card.
class _Hairline extends StatelessWidget {
  const _Hairline();

  @override
  Widget build(BuildContext context) {
    return Container(
      height: 1,
      margin: const EdgeInsets.symmetric(vertical: 14),
      color: PbColors.hairline,
    );
  }
}

/// Shown in place of a switch while its change is saved.
class _Spinner extends StatelessWidget {
  const _Spinner();

  @override
  Widget build(BuildContext context) {
    return const SizedBox(
      width: 52,
      child: Center(
        child: SizedBox(
          width: 20,
          height: 20,
          child: CircularProgressIndicator(strokeWidth: 2),
        ),
      ),
    );
  }
}

/// An amber bar on a faint track; indeterminate when [value] is null.
class _Bar extends StatelessWidget {
  final double? value;
  final Color color;
  final double height;

  const _Bar({this.value, this.color = PbColors.amber, this.height = 6});

  @override
  Widget build(BuildContext context) {
    return ClipRRect(
      borderRadius: BorderRadius.circular(height / 2),
      child: LinearProgressIndicator(
        value: value,
        minHeight: height,
        backgroundColor: Colors.white.withValues(alpha: 0.09),
        valueColor: AlwaysStoppedAnimation(color),
      ),
    );
  }
}

class _DeviceRow extends StatelessWidget {
  final Map<String, dynamic> device;
  final IconData icon;
  final String lastSync;
  final VoidCallback onRemove;

  const _DeviceRow({
    required this.device,
    required this.icon,
    required this.lastSync,
    required this.onRemove,
  });

  @override
  Widget build(BuildContext context) {
    final nodeAddress = device['node_address'] as String? ?? '';
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 10, 6, 10),
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(PbRadii.row),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        children: [
          Container(
            width: 40,
            height: 40,
            decoration: BoxDecoration(
              color: PbColors.surface2,
              borderRadius: BorderRadius.circular(12),
            ),
            child: Icon(icon, color: PbColors.text2, size: 20),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  device['name'] as String? ?? '未知设备',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: _label,
                ),
                const SizedBox(height: 2),
                Text(
                  [
                    device['platform'] as String? ?? '',
                    if (nodeAddress.isNotEmpty) nodeAddress,
                  ].where((v) => v.isNotEmpty).join(' · '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: _mono,
                ),
              ],
            ),
          ),
          if (lastSync.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(left: 10, right: 4),
              child: Text(lastSync, style: _hint),
            ),
          IconButton(
            icon: const Icon(Icons.delete_outline_rounded, size: 18),
            tooltip: '移除设备',
            onPressed: onRemove,
          ),
        ],
      ),
    );
  }
}

/// The 网络 card's content: the connection state with its dot, the last
/// error, and the node's addresses.
class _NetworkStatus extends StatelessWidget {
  final ApiService api;
  final Map<String, dynamic>? config;
  final VoidCallback onLogs;

  const _NetworkStatus({
    required this.api,
    required this.config,
    required this.onLogs,
  });

  @override
  Widget build(BuildContext context) {
    return FutureBuilder<Map<String, dynamic>>(
      future: api.getNetworkStatus(),
      builder: (ctx, snap) {
        if (snap.connectionState == ConnectionState.waiting) {
          return const Center(
            child: SizedBox(
              width: 20,
              height: 20,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
          );
        }
        final data = snap.data;
        final nodeAddress = data?['node_address'] as String? ?? '';
        final connectionState = data?['connection_state'] as String? ?? '';
        final lastError = data?['last_error'] as String? ?? '';
        final devices = data?['paired_devices'] as List? ?? [];
        final remoteRaw = data?['remote_backup'];
        final remote = remoteRaw is Map
            ? Map<String, dynamic>.from(remoteRaw)
            : <String, dynamic>{};
        final remoteRunning = remote['running'] == true;
        final remoteAddress = remote['public_address'] as String? ?? '';
        final remotePort = (remote['public_port'] as num?)?.toInt();
        final isConnected = nodeAddress.isNotEmpty;
        final isConnecting = connectionState == 'connecting';
        final isError = connectionState == 'error';
        final dot = isConnected
            ? PbColors.green
            : isConnecting
                ? PbColors.amber
                : isError
                    ? PbColors.coral
                    : PbColors.text3;

        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Container(
                  width: 8,
                  height: 8,
                  decoration: BoxDecoration(color: dot, shape: BoxShape.circle),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Text(
                    isConnected
                        ? '连接正常'
                        : isConnecting
                            ? '连接启动中…'
                            : isError
                                ? '连接异常'
                                : '连接未就绪',
                    style: _label,
                  ),
                ),
                IconButton(
                  icon: const Icon(Icons.bug_report_outlined, size: 18),
                  tooltip: '查看日志',
                  onPressed: onLogs,
                ),
              ],
            ),
            if (isError && lastError.isNotEmpty) ...[
              const SizedBox(height: 10),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(10),
                decoration: BoxDecoration(
                  color: PbColors.coral.withValues(alpha: 0.10),
                  borderRadius: BorderRadius.circular(12),
                  border: Border.all(color: PbColors.coralBorder),
                ),
                child: Text(
                  lastError,
                  style: _mono.copyWith(color: PbColors.coral),
                ),
              ),
            ],
            const SizedBox(height: 8),
            if (isConnected) _SettingRow(label: '节点地址', value: nodeAddress),
            _SettingRow(
              label: '远程备份',
              value: remoteRunning
                  ? [
                      '已连接',
                      if (remoteAddress.isNotEmpty && remotePort != null)
                        '$remoteAddress:$remotePort',
                    ].join(' · ')
                  : switch (remote['state']) {
                      'secondary' => '由主节点提供',
                      'waiting' => '启动中',
                      final String state => state,
                      _ => '未连接',
                    },
            ),
            _SettingRow(label: '配对设备', value: '${devices.length}'),
            _SettingRow(
              label: '实例 ID',
              value: (config?['instance_id'] as String? ?? '').length > 8
                  ? '${(config!['instance_id'] as String).substring(0, 8)}...'
                  : config?['instance_id'] ?? '',
            ),
          ],
        );
      },
    );
  }
}

class _SettingRow extends StatelessWidget {
  final String label;
  final String value;
  const _SettingRow({required this.label, required this.value});

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        children: [
          SizedBox(
            width: 88,
            child: Text(label, style: _hint),
          ),
          Expanded(
            child: Text(value, style: _mono.copyWith(color: PbColors.text)),
          ),
        ],
      ),
    );
  }
}

class _StorageBar extends StatelessWidget {
  final int used;
  final int total;
  final int free;
  final String Function(num) formatBytes;

  const _StorageBar({
    required this.used,
    required this.total,
    required this.free,
    required this.formatBytes,
  });

  @override
  Widget build(BuildContext context) {
    final usedFraction = total > 0 ? used / total : 0.0;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _Bar(
          value: usedFraction.clamp(0.0, 1.0),
          height: 8,
          color: usedFraction > 0.9 ? PbColors.coral : PbColors.amber,
        ),
        const SizedBox(height: 8),
        Row(
          children: [
            Text('已使用 ${formatBytes(used)}', style: _mono),
            const Spacer(),
            Text('剩余 ${formatBytes(free)}', style: _mono),
          ],
        ),
      ],
    );
  }
}

/// A status chip: green tint when all is well, amber while busy or wrong.
class _StatusPill extends StatelessWidget {
  final bool active;
  final String text;

  const _StatusPill({required this.active, required this.text});

  @override
  Widget build(BuildContext context) {
    final color = active ? PbColors.green : PbColors.amber;
    return Container(
      constraints: const BoxConstraints(minHeight: 24),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Text(
        text,
        style: TextStyle(
          color: color,
          fontSize: 12,
          height: 16 / 12,
          fontWeight: FontWeight.w600,
        ),
      ),
    );
  }
}

class _StatCard extends StatelessWidget {
  final IconData icon;
  final String label;
  final String value;

  const _StatCard({
    required this.icon,
    required this.label,
    required this.value,
  });

  @override
  Widget build(BuildContext context) {
    return Expanded(
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: PbColors.surface2,
          borderRadius: BorderRadius.circular(PbRadii.row),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(icon, size: 18, color: PbColors.amber),
            const SizedBox(height: 10),
            Text(
              value,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                color: PbColors.text,
                fontFamily: PbFonts.mono,
                fontFamilyFallback: PbFonts.monoFallback,
                fontSize: 20,
                height: 26 / 20,
                fontWeight: FontWeight.w700,
              ),
            ),
            const SizedBox(height: 2),
            Text(label, style: _hint),
          ],
        ),
      ),
    );
  }
}
