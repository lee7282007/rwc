import 'package:dio/dio.dart';

// 设置 › 插件: every plugin of this computer's rwc in one list. The
// built-in ones (远程桌面, 调度助手, 录音转写 …) can each be switched off
// without restarting the node; programs installed beside rwc (微信)
// are listed with what they may do. The core (backup and restore) is never
// one of them.

/// Kinds of plugin, as the node names them.
const pluginKindBuiltin = 'builtin';
const pluginKindProcess = 'process';
const pluginKindWeb = 'web';

/// What each permission lets a plugin do, in the owner's words.
String permissionLabel(String p) {
  const labels = {
    'read:photos': '读照片和视频',
    'read:recordings': '读录音',
    'read:documents': '读文档',
    'read:personal': '读通讯录和日程',
    'read:wechat': '读微信聊天记录',
    'serve:local': '在这台电脑上开 AI 工具接口',
    'write:tags': '给照片打标签',
    'write:albums': '改相册',
    'mesh:dial': '连到账号里的其他电脑',
    'mesh:expose': '在主机互联上开放端口',
    'exec': '在这台电脑上运行程序',
    'admin': '要管理员权限',
    'memo.read': '读备忘录',
    'memo.write': '往备忘录里加待办',
  };
  if (p.startsWith('network:')) return '访问 ${p.substring(8)}';
  return labels[p] ?? p;
}

/// One plugin as the node lists it (GET /api/x).
class PluginInfo {
  final String id;

  /// builtin, process or web; a node from before the kinds says none,
  /// and everything it listed was built in.
  final String kind;
  final String name;
  final String description;
  final List<String> permissions;
  final String version;
  final bool enabled;

  /// Whether the switch works on it: built-in plugins this computer can run.
  final bool switchable;

  /// off, starting, running, failed or unsupported; installed for a
  /// program that runs only when called on.
  final String state;
  final String reason;

  /// The plugin's own word while it runs: ok, degraded or failed.
  final String? healthStatus;
  final String? healthDetail;

  const PluginInfo({
    required this.id,
    required this.name,
    this.kind = pluginKindBuiltin,
    this.description = '',
    this.permissions = const [],
    this.version = '',
    this.enabled = false,
    this.switchable = true,
    this.state = 'off',
    this.reason = '',
    this.healthStatus,
    this.healthDetail,
  });

  factory PluginInfo.fromJson(Map<String, dynamic> j) {
    final health = j['health'];
    final kind = j['kind']?.toString() ?? pluginKindBuiltin;
    final state = j['state']?.toString() ?? 'off';
    return PluginInfo(
      id: j['id']?.toString() ?? '',
      kind: kind,
      name: j['name']?.toString() ?? '',
      description: j['description']?.toString() ?? '',
      permissions: [
        for (final p in (j['permissions'] as List?) ?? const []) p.toString(),
      ],
      version: j['version']?.toString() ?? '',
      enabled: j['enabled'] == true,
      switchable: j['switchable'] is bool
          ? j['switchable'] as bool
          : kind == pluginKindBuiltin && state != 'unsupported',
      state: state,
      reason: j['reason']?.toString() ?? '',
      healthStatus: health is Map ? health['status']?.toString() : null,
      healthDetail: health is Map ? health['detail']?.toString() : null,
    );
  }

  bool get supported => state != 'unsupported';

  /// What it may do, one line: empty when it asks for nothing.
  String get permissionLine => permissions.isEmpty
      ? ''
      : '能做的事：${permissions.map(permissionLabel).join('、')}';

  /// The line under the plugin's name.
  String get statusLine {
    switch (state) {
      case 'running':
        final d = healthDetail ?? '';
        if (healthStatus != null && healthStatus != 'ok') {
          return d.isEmpty ? '在运行，但有问题' : '在运行，但有问题：$d';
        }
        return d.isEmpty ? '在运行' : '在运行 · $d';
      case 'starting':
        return '正在启动…';
      case 'failed':
        return reason.isEmpty ? '出错停了' : reason;
      case 'unsupported':
        return '这台电脑上用不了';
      case 'installed':
        final line = version.isEmpty ? '已安装' : '已安装 · 版本 $version';
        return reason.isEmpty ? line : '$line · $reason';
    }
    // A tab app is switched on the phone, not here.
    if (kind == pluginKindWeb) return '已关闭 · 在手机「我的 › 应用」里打开';
    return '已关闭';
  }
}

/// What the plugin card needs from this computer's node.
abstract class PluginsApi {
  Future<List<PluginInfo>> list();
  Future<PluginInfo> setEnabled(String id, bool on);
}

class PluginsClient implements PluginsApi {
  PluginsClient(String baseUrl, {String? localToken})
      : _dio = Dio(
          BaseOptions(
            baseUrl: baseUrl,
            connectTimeout: const Duration(seconds: 5),
            receiveTimeout: const Duration(seconds: 30),
            headers: {
              if (localToken != null && localToken.isNotEmpty)
                'X-Local-Token': localToken,
            },
          ),
        );

  final Dio _dio;

  Future<Map<String, dynamic>> _do(
    Future<Response<dynamic>> Function() call,
  ) async {
    try {
      final resp = await call();
      return (resp.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      final data = e.response?.data;
      if (data is Map && data['error'] is String) {
        throw PluginsException(data['error'] as String);
      }
      if (e.response?.statusCode == 404) {
        throw const PluginsException('这台电脑上的 rwc 还不支持插件，请先更新');
      }
      throw const PluginsException('连不上这台电脑的 rwc');
    }
  }

  @override
  Future<List<PluginInfo>> list() async {
    final body = await _do(() => _dio.get('/api/x'));
    return [
      for (final p in (body['plugins'] as List?) ?? const [])
        PluginInfo.fromJson((p as Map).cast<String, dynamic>()),
    ];
  }

  @override
  Future<PluginInfo> setEnabled(String id, bool on) async =>
      PluginInfo.fromJson(
        await _do(() => _dio.put('/api/x/$id/enabled', data: {'enabled': on})),
      );
}

class PluginsException implements Exception {
  final String message;
  const PluginsException(this.message);

  @override
  String toString() => message;
}
