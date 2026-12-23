import 'package:dio/dio.dart';

import '../agents/agent_client.dart';
import '../services/connection_service.dart';
import '../services/node_credentials.dart';
import 'dispatch_models.dart';

/// A refused 调度助手 request: code is the node's (unavailable, not_owner,
/// unauthorized, local_only, bad_request, …), or offline.
class DispatchException implements Exception {
  final String code;
  final String message;
  const DispatchException(this.code, this.message);

  @override
  String toString() => message;
}

DispatchException dispatchError(DioException e) {
  final status = e.response?.statusCode;
  final data = e.response?.data;
  if (data is Map && data['error'] is String) {
    return DispatchException(
        data['code']?.toString() ?? 'internal', data['error'] as String);
  }
  if (status == 404) {
    return const DispatchException('unsupported', '电脑上的 rwc 还没有调度助手，请先更新');
  }
  if (status != null) return DispatchException('internal', '节点返回 $status');
  return const DispatchException('offline', '连不上电脑');
}

/// The node's /api/dispatch.
abstract class DispatchStore {
  /// Entries after [after]; with [wait] > 0, holds until something changed
  /// after [version].
  Future<DispatchSnapshot> fetch(
      {int after = 0, int version = -1, int wait = 0});

  /// Something the owner said. [commandId] stays the same across retries.
  Future<DispatchMessage> say(String text, {required String commandId});

  /// The owner's own answer to what a task's AI asks.
  Future<void> respond(int taskId, String requestId,
      {required bool allow, String message = ''});

  /// The conversations of a task's host, through this node.
  AgentsStore agentsFor(String nodeId);
}

class DispatchClient implements DispatchStore {
  DispatchClient(this._serverUrl, {String? deviceId, String? localToken})
      : _deviceId = deviceId,
        _dio = Dio(BaseOptions(
          baseUrl: _serverUrl,
          connectTimeout: const Duration(seconds: 10),
          // Long polls hold for up to 25 s; the model can take a while too.
          receiveTimeout: const Duration(seconds: 60),
          headers: {
            if (deviceId != null && deviceId.isNotEmpty)
              'X-Device-ID': deviceId,
            if (localToken != null && localToken.isNotEmpty)
              'X-Local-Token': localToken,
          },
        )) {
    _dio.interceptors.add(_auth());
  }

  final String _serverUrl;
  final String? _deviceId;
  final Dio _dio;

  static InterceptorsWrapper _auth() =>
      InterceptorsWrapper(onRequest: (options, handler) async {
        final token = await NodeCredentials.token();
        if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
          options.headers['Authorization'] = 'Bearer $token';
        }
        handler.next(options);
      });

  Future<Map<String, dynamic>> _do(
      Future<Response<dynamic>> Function() call) async {
    try {
      final resp = await call();
      return (resp.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      throw dispatchError(e);
    }
  }

  @override
  Future<DispatchSnapshot> fetch(
          {int after = 0, int version = -1, int wait = 0}) async =>
      DispatchSnapshot.fromJson(
          await _do(() => _dio.get('/api/dispatch', queryParameters: {
                'after': after,
                'v': version,
                if (wait > 0) 'wait': wait,
              })));

  @override
  Future<DispatchMessage> say(String text, {required String commandId}) async {
    final body = await _do(() => _dio.post('/api/dispatch/messages',
        data: {'command_id': commandId, 'text': text}));
    return DispatchMessage.fromJson((body['message'] as Map).cast());
  }

  @override
  Future<void> respond(int taskId, String requestId,
      {required bool allow, String message = ''}) async {
    await _do(() => _dio.post(
        '/api/dispatch/tasks/$taskId/requests/${Uri.encodeComponent(requestId)}',
        data: {'allow': allow, 'message': message}));
  }

  /// Asks the node to tell this phone, through Apple push, what the
  /// assistant says while the app is closed.
  Future<void> registerPush(String token,
      {required String env, String? deviceId}) async {
    await _do(() => _dio.post('/api/dispatch/push-token', data: {
          'token': token,
          'env': env,
          if (deviceId != null) 'device_id': deviceId,
        }));
  }

  @override
  AgentsStore agentsFor(String nodeId) => AgentsClient(
      '$_serverUrl/api/dispatch/hosts/${Uri.encodeComponent(nodeId)}',
      deviceId: _deviceId);
}

/// The paired node's assistant, or null before pairing.
Future<DispatchStore?> pairedDispatchStore() async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) return null;
  return DispatchClient(url, deviceId: await conn.getDeviceId());
}

/// This computer's assistant settings, from its own desktop app.
abstract class DispatchSettingsApi {
  Future<DispatchSettings> get();

  /// Changes what is given; an empty [apiKey] keeps the saved key.
  Future<DispatchSettings> update({
    String? provider,
    String? apiKey,
    String? baseUrl,
    String? model,
    String? taskMode,
    bool? noConfirm,
  });
}

class DispatchSettingsClient implements DispatchSettingsApi {
  DispatchSettingsClient(String baseUrl, {String? localToken})
      : _dio = Dio(BaseOptions(
          baseUrl: baseUrl,
          connectTimeout: const Duration(seconds: 5),
          receiveTimeout: const Duration(seconds: 15),
          headers: {
            if (localToken != null && localToken.isNotEmpty)
              'X-Local-Token': localToken,
          },
        ));

  DispatchSettingsClient.withDio(this._dio);

  final Dio _dio;

  @override
  Future<DispatchSettings> get() async {
    try {
      final r = await _dio.get('/api/dispatch/settings');
      return DispatchSettings.fromJson((r.data as Map).cast());
    } on DioException catch (e) {
      throw dispatchError(e);
    }
  }

  @override
  Future<DispatchSettings> update({
    String? provider,
    String? apiKey,
    String? baseUrl,
    String? model,
    String? taskMode,
    bool? noConfirm,
  }) async {
    try {
      final r = await _dio.put('/api/dispatch/settings', data: {
        if (provider != null) 'provider': provider,
        if (apiKey != null && apiKey.trim().isNotEmpty)
          'api_key': apiKey.trim(),
        if (baseUrl != null) 'base_url': baseUrl,
        if (model != null) 'model': model,
        if (taskMode != null) 'task_mode': taskMode,
        if (noConfirm != null) 'no_confirm': noConfirm,
      });
      return DispatchSettings.fromJson((r.data as Map).cast());
    } on DioException catch (e) {
      throw dispatchError(e);
    }
  }
}
