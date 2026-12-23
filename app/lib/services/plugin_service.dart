import 'package:dio/dio.dart';

class PluginInfo {
  final String id;
  final String name;
  final String version;
  final String description;
  final String author;
  final String entry;
  final List<String> permissions;
  final String dataFlow;
  final String status;

  const PluginInfo({
    required this.id,
    required this.name,
    required this.version,
    required this.description,
    required this.author,
    required this.entry,
    required this.permissions,
    required this.dataFlow,
    required this.status,
  });

  factory PluginInfo.fromJson(Map<String, dynamic> json) => PluginInfo(
        id: json['id'] as String? ?? '',
        name: json['name'] as String? ?? '',
        version: json['version'] as String? ?? '',
        description: json['description'] as String? ?? '',
        author: json['author'] as String? ?? '',
        entry: json['entry'] as String? ?? '',
        permissions:
            (json['permissions'] as List<dynamic>? ?? []).cast<String>(),
        dataFlow: json['data_flow'] as String? ?? 'local',
        status: json['status'] as String? ?? 'enabled',
      );

  bool get isEnabled => status == 'enabled';
}

class PluginTokenResult {
  final String token;
  final String entryUrl;
  const PluginTokenResult({required this.token, required this.entryUrl});
}

class PluginService {
  final Dio _dio;

  PluginService(String serverUrl)
      : _dio = Dio(BaseOptions(baseUrl: '$serverUrl/api'));

  Future<List<PluginInfo>> listPlugins() async {
    final resp = await _dio.get('/plugins');
    final list = (resp.data['plugins'] as List<dynamic>? ?? []);
    return list
        .map((e) => PluginInfo.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<PluginInfo> installPlugin(Map<String, dynamic> manifest) async {
    final resp = await _dio.post('/plugins', data: manifest);
    return PluginInfo.fromJson(resp.data as Map<String, dynamic>);
  }

  Future<void> setPluginStatus(String pluginId, String status) async {
    await _dio.put('/plugins/$pluginId/status', data: {'status': status});
  }

  Future<void> uninstallPlugin(String pluginId) async {
    await _dio.delete('/plugins/$pluginId');
  }

  Future<PluginTokenResult> issueToken(String pluginId) async {
    final resp = await _dio.post('/plugins/$pluginId/token');
    return PluginTokenResult(
      token: resp.data['token'] as String,
      entryUrl: resp.data['entry_url'] as String,
    );
  }

  Future<Map<String, dynamic>> getTaskStatus(
      String taskId, String token) async {
    final resp = await _dio.get(
      '/plugin/tasks/$taskId',
      options: Options(headers: {'Authorization': 'Bearer $token'}),
    );
    return resp.data as Map<String, dynamic>;
  }
}
