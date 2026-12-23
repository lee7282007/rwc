import 'dart:convert';
import 'dart:io' show gzip;
import 'dart:isolate';
import 'dart:typed_data';

import 'package:dio/dio.dart';

import 'node_credentials.dart';
import 'phone_sync_models.dart';
import 'phone_sync_settings.dart';

/// The node's answer to a manifest: the keys it wants uploaded (sorted), its
/// live row count for this device and kind, and how many rows this call
/// marked deleted.
class ManifestReply {
  const ManifestReply(
      {required this.need, required this.total, required this.deleted});

  final List<String> need;
  final int total;
  final int deleted;
}

/// The node's answer to one items batch.
class ItemsReply {
  const ItemsReply({required this.saved, required this.rejected});

  final int saved;

  /// Keys the node could not store (a malformed item); the rest were saved.
  final List<String> rejected;
}

/// A failed sync call. [code] is a PhoneSyncError value.
class PhoneSyncException implements Exception {
  PhoneSyncException(this.code, {this.status, this.detail});

  final String code;
  final int? status;
  final String? detail;

  @override
  String toString() => 'PhoneSyncException($code, status: $status, $detail)';
}

/// Maps a failed response to a PhoneSyncError code (D31).
String classifySyncError(int? status, Object? body) {
  // No response, or the relay/nginx couldn't reach the node (offline, tunnel
  // down, or 允许手机备份 off, which also stops the tunnel).
  if (status == null || status == 502 || status == 503 || status == 504) {
    return PhoneSyncError.network;
  }
  // A node without these routes answers gin's text 404.
  if (status == 404) return PhoneSyncError.oldNode;
  if (status == 401) {
    // The registry's own 401: its relay does not forward these paths yet.
    return body is Map && body['error'] == 'unauthorized'
        ? PhoneSyncError.relayNotReady
        : PhoneSyncError.unauthorized;
  }
  if (status == 403 &&
      body is Map &&
      body['error'] == 'mobile backup is disabled') {
    return PhoneSyncError.backupDisabled;
  }
  if (status == 413) return PhoneSyncError.tooLarge;
  return PhoneSyncError.server;
}

/// [body] as gzipped JSON. A Uint8List, so Dio sends the bytes as they are.
Uint8List gzipJson(Object body) =>
    Uint8List.fromList(gzip.encode(utf8.encode(jsonEncode(body))));

/// gzipJson through [offload]; top-level so the closure captures only [body].
Future<Uint8List> gzipJsonOff(Object body, PhoneSyncOffload offload) =>
    offload(() => gzipJson(body));

typedef PhoneSyncClientFactory = PhoneSyncClient Function(
    String baseUrl, String deviceId);

/// Talks to the node's /api/calendar and /api/contacts endpoints over the URL
/// photo backup uses (LAN, 直连 loopback or 中转). Every body is gzipped JSON.
class PhoneSyncClient {
  PhoneSyncClient(String baseUrl,
      {required String deviceId, PhoneSyncOffload? offload})
      : this.withDio(_dioFor(baseUrl, deviceId),
            deviceId: deviceId, offload: offload);

  PhoneSyncClient.withDio(this._dio,
      {required this.deviceId, PhoneSyncOffload? offload})
      : _offload = offload ?? Isolate.run;

  final Dio _dio;
  final PhoneSyncOffload _offload;
  final String deviceId;

  /// Headers and timeouts (D33). The client test reaches this only through
  /// the default constructor, on a real socket.
  static Dio _dioFor(String baseUrl, String deviceId) {
    final dio = Dio(BaseOptions(
      baseUrl: baseUrl,
      connectTimeout: const Duration(seconds: 10),
      // The relay runs at 1 MB/s; a 4 MiB batch must fit comfortably.
      sendTimeout: const Duration(minutes: 2),
      receiveTimeout: const Duration(minutes: 2),
      headers: {
        'X-Device-ID': deviceId,
        if (baseUrl.toLowerCase().startsWith('https://')) 'X-Relay': '1',
      },
    ));
    dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      if (!options.headers.containsKey('Authorization')) {
        final token = await NodeCredentials.token();
        if (token.isNotEmpty) {
          options.headers['Authorization'] = 'Bearer $token';
        }
      }
      // Checked before the account token on the node, so rows land in the
      // right account even after the account token has expired.
      final deviceToken = NodeCredentials.deviceToken;
      if (deviceToken.isNotEmpty) {
        options.headers['X-Device-Token'] = deviceToken;
      }
      handler.next(options);
    }));
    return dio;
  }

  /// `POST /api/<kind>/manifest` with every item's key+fp.
  Future<ManifestReply> postManifest(
      PhoneDataKind kind, List<PhoneSyncItem> items) async {
    final data = await _post('/api/${kind.pathSegment}/manifest', {
      'device_id': deviceId,
      'items': [for (final i in items) i.manifestEntry()],
    });
    return ManifestReply(
      need: [for (final k in data['need'] as List? ?? const []) k as String],
      total: (data['total'] as num?)?.toInt() ?? 0,
      deleted: (data['deleted'] as num?)?.toInt() ?? 0,
    );
  }

  /// `POST /api/<kind>/items` with one batch (the service keeps it ≤ 500 items
  /// and ≈ 4 MiB).
  Future<ItemsReply> postItems(
      PhoneDataKind kind, List<PhoneSyncItem> batch) async {
    final data = await _post('/api/${kind.pathSegment}/items', {
      'device_id': deviceId,
      'items': [for (final i in batch) i.toJson()],
    });
    return ItemsReply(
      saved: (data['saved'] as num?)?.toInt() ?? 0,
      rejected: [
        for (final k in data['rejected'] as List? ?? const []) k as String
      ],
    );
  }

  Future<Map<String, dynamic>> _post(
      String path, Map<String, Object?> body) async {
    // The body is built here; encoding and gzip run in the offload.
    final bytes = await gzipJsonOff(body, _offload);
    final Response<Object?> resp;
    try {
      resp = await _dio.post<Object?>(
        path,
        data: bytes,
        options: Options(
          contentType: Headers.jsonContentType,
          headers: {'Content-Encoding': 'gzip'},
        ),
      );
    } on DioException catch (e) {
      final status = e.response?.statusCode;
      throw PhoneSyncException(
        classifySyncError(status, e.response?.data),
        status: status,
        detail: e.message,
      );
    }
    final data = resp.data;
    if (data is Map<String, dynamic>) return data;
    // A 2xx that isn't the node's JSON (a captive portal, say).
    throw PhoneSyncException(PhoneSyncError.server,
        status: resp.statusCode, detail: 'unexpected reply to $path');
  }
}
