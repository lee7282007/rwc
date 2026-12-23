import 'dart:typed_data';

import 'package:dio/dio.dart';

import '../services/connection_service.dart';
import '../services/node_credentials.dart';
import 'app_models.dart';

/// A failed bridge call, as the page sees it: code is one of bad_request,
/// permission_denied, not_found, too_large, data_full, unknown_method,
/// disabled, offline, internal.
class AppCallException implements Exception {
  final String code;
  final String message;

  const AppCallException(this.code, this.message);

  Map<String, String> toJson() => {'code': code, 'message': message};

  @override
  String toString() => 'AppCallException($code: $message)';
}

/// The node's /api/apps and /api/tabs.
abstract class AppsStore {
  Future<AppsSnapshot> snapshot();
  Future<List<AppFileEntry>> files(String id, int rev);
  Future<Uint8List> raw(String id, int rev, String path);
  Future<InstalledApp> grant(String id, List<String> granted, {int rev = 0});
  Future<InstalledApp> rollback(String id);
  Future<InstalledApp> setEnabled(String id, bool enabled);
  Future<void> remove(String id);
  Future<List<String>> setTabs(List<String> tabs);

  /// One window.rwc call of app id; throws [AppCallException].
  Future<Object?> call(String id, String method, Object? args);
}

class AppsClient implements AppsStore {
  AppsClient(String serverUrl, {String? deviceId})
      : _dio = Dio(BaseOptions(
          baseUrl: serverUrl,
          connectTimeout: const Duration(seconds: 10),
          receiveTimeout: const Duration(seconds: 60),
          headers: {
            if (deviceId != null && deviceId.isNotEmpty)
              'X-Device-ID': deviceId,
          },
        )) {
    _dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      final token = await NodeCredentials.token();
      if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
        options.headers['Authorization'] = 'Bearer $token';
      }
      handler.next(options);
    }));
  }

  AppsClient.withDio(this._dio);

  final Dio _dio;

  static String _seg(String id) => Uri.encodeComponent(id);

  static String _path(String p) =>
      p.split('/').map(Uri.encodeComponent).join('/');

  static InstalledApp _app(Object? data) =>
      InstalledApp.fromJson((data as Map).cast<String, dynamic>());

  @override
  Future<AppsSnapshot> snapshot() async {
    final resp = await _dio.get('/api/apps');
    return AppsSnapshot.fromJson((resp.data as Map).cast());
  }

  @override
  Future<List<AppFileEntry>> files(String id, int rev) async {
    final resp = await _dio.get('/api/apps/${_seg(id)}/versions/$rev');
    return [
      for (final f in ((resp.data as Map)['files'] as List<dynamic>? ?? []))
        AppFileEntry.fromJson((f as Map).cast())
    ];
  }

  @override
  Future<Uint8List> raw(String id, int rev, String path) async {
    final resp = await _dio.get<List<int>>(
      '/api/apps/${_seg(id)}/versions/$rev/raw/${_path(path)}',
      options: Options(responseType: ResponseType.bytes),
    );
    return Uint8List.fromList(resp.data ?? const []);
  }

  @override
  Future<InstalledApp> grant(String id, List<String> granted,
          {int rev = 0}) async =>
      _app((await _dio.put('/api/apps/${_seg(id)}/grants',
              data: {'granted': granted, 'rev': rev}))
          .data);

  @override
  Future<InstalledApp> rollback(String id) async =>
      _app((await _dio.post('/api/apps/${_seg(id)}/rollback')).data);

  @override
  Future<InstalledApp> setEnabled(String id, bool enabled) async =>
      _app((await _dio
              .put('/api/apps/${_seg(id)}/enabled', data: {'enabled': enabled}))
          .data);

  @override
  Future<void> remove(String id) async {
    await _dio.delete('/api/apps/${_seg(id)}');
  }

  @override
  Future<List<String>> setTabs(List<String> tabs) async {
    final resp = await _dio.put('/api/tabs', data: {'tabs': tabs});
    return [
      for (final t in ((resp.data as Map)['tabs'] as List<dynamic>? ?? []))
        t.toString()
    ];
  }

  @override
  Future<Object?> call(String id, String method, Object? args) async {
    try {
      final resp = await _dio.post('/api/apps/${_seg(id)}/call',
          data: {'method': method, 'args': args});
      final body = (resp.data as Map).cast<String, dynamic>();
      final err = body['error'];
      if (err is Map) {
        throw AppCallException(err['code']?.toString() ?? 'internal',
            err['message']?.toString() ?? '调用失败');
      }
      return body['result'];
    } on DioException catch (e) {
      final status = e.response?.statusCode;
      if (status == 404) {
        throw const AppCallException('not_found', '节点上没有这个应用');
      }
      if (status != null) {
        throw AppCallException('internal', '节点返回 $status');
      }
      throw const AppCallException('offline', '连不上存储节点');
    }
  }
}

/// A short reason for a failed request, for the owner.
String appsErrorText(Object e) {
  if (e is DioException) {
    final data = e.response?.data;
    if (data is Map && data['error'] is String) return data['error'] as String;
    if (e.response == null) return '连不上存储节点';
    return '节点返回 ${e.response?.statusCode}';
  }
  if (e is AppCallException) return e.message;
  return e.toString();
}

/// The paired node's apps, or null before pairing.
Future<AppsStore?> pairedAppsStore() async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) return null;
  return AppsClient(url, deviceId: await conn.getDeviceId());
}
