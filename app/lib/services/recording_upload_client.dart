import 'dart:io';

import 'package:dio/dio.dart';
import 'package:path/path.dart' as p;

import '../models/recording.dart';
import 'node_credentials.dart';
import 'resumable_upload_client.dart';

/// What happened to one upload attempt.
class UploadOutcome {
  final bool ok;

  /// The node's id for the recording, when it has one.
  final String? remoteId;

  /// The meeting's videos and photos the node says it holds with the same
  /// bytes as the phone's.
  final Set<String> onNode;
  const UploadOutcome(
      {required this.ok, this.remoteId, this.onNode = const {}});
}

abstract class RecordingUploadClient {
  Future<UploadOutcome> upload(Recording r);
}

/// Uploads a meeting recording in resumable chunks.
///
/// A two-hour meeting is about 60 MB; over the relay that is a minute of
/// transfer and plenty of time for a connection to drop. The node keeps what
/// arrived, so a retry — now or on the next app launch — continues from the
/// last byte instead of starting over.
class ResumableRecordingUploadClient implements RecordingUploadClient {
  ResumableRecordingUploadClient(String serverUrl, {String? deviceId})
      : this.withDio(_dioFor(serverUrl, deviceId));

  ResumableRecordingUploadClient.withDio(this._dio,
      {int chunkSize = 8 * 1024 * 1024})
      : _chunks = ResumableUploadClient(_dio, chunkSize: chunkSize);

  final Dio _dio;
  final ResumableUploadClient _chunks;

  static Dio _dioFor(String serverUrl, String? deviceId) {
    final dio = Dio(BaseOptions(
      baseUrl: serverUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(minutes: 2),
      sendTimeout: const Duration(minutes: 2),
      headers: {
        if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
        // Relay uploads are capped by the node; direct ones run at full speed.
        if (serverUrl.toLowerCase().startsWith('https://')) 'X-Relay': '1',
      },
    ));
    dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      final token = await NodeCredentials.token();
      if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
        options.headers['Authorization'] = 'Bearer $token';
      }
      handler.next(options);
    }));
    return dio;
  }

  /// A meeting's videos and photos go to the photo library first, as the
  /// photo backup sends them; the node finds them there by checksum when the
  /// audio completes. One already there is a duplicate and costs nothing.
  Future<bool> _uploadVisuals(Recording r) async {
    for (final item in r.visualItems) {
      final file = File(item.path);
      // Freed from the phone after an earlier upload: the node has it.
      if (!await file.exists()) continue;
      final ok = await _chunks.upload(
        file: file,
        filename: '${r.id}-${item.id}${p.extension(item.path)}',
        checksum: item.checksum,
        assetId: 'meeting:${r.id}/${item.id}',
        takenAt: item.startedAt.toUtc().toIso8601String(),
        localAlbums: '',
      );
      if (!ok) return false;
    }
    return true;
  }

  @override
  Future<UploadOutcome> upload(Recording r) async {
    final file = File(r.path);
    if (r.path.isEmpty || !await file.exists()) {
      return const UploadOutcome(ok: false);
    }
    try {
      if (!await _uploadVisuals(r)) return const UploadOutcome(ok: false);
      final size = await file.length();
      final init = await _dio.post(
        '/api/recordings/upload/init',
        data: {
          'checksum': r.checksum,
          'size': size,
          'title': r.title,
          'duration_ms': r.durationMs,
          'recorded_at': r.createdAt.toUtc().toIso8601String(),
          'tz_offset_min': r.tzOffsetMin,
          if (r.items.isNotEmpty) ...{
            'meeting_id': r.id,
            'items': [for (final i in r.items) i.toManifest()],
          },
        },
        options: Options(
          sendTimeout: const Duration(seconds: 30),
          receiveTimeout: const Duration(seconds: 60),
        ),
      );
      final body = init.data as Map;
      if (body['duplicate'] == true) {
        return _stored(r, body['recording']);
      }
      final uploadId = body['upload_id'] as String;
      await _chunks.putChunks(
        uploadId: uploadId,
        file: file,
        offset: (body['offset'] as num).toInt(),
        size: size,
      );
      try {
        final done =
            await _dio.post('/api/recordings/upload/$uploadId/complete');
        return _stored(r, done.data);
      } on DioException catch (e) {
        final data = e.response?.data;
        // The node lacks some of the meeting's videos or photos: the audio
        // stays staged there, and the next attempt sends them first.
        if (e.response?.statusCode == 409 &&
            data is Map &&
            data['missing'] != null) {
          return const UploadOutcome(ok: false);
        }
        // A retried complete after a lost response: already filed.
        if (e.response?.statusCode == 409) {
          return _stored(r, data is Map ? data['recording'] : null);
        }
        rethrow;
      }
    } catch (_) {
      return const UploadOutcome(ok: false);
    }
  }

  /// Where to stream a recording the node holds, with the headers it needs:
  /// a meeting freed from the phone plays from there.
  Future<(Uri, Map<String, String>)> playbackSource(String remoteId) async {
    final token = await NodeCredentials.token();
    final headers = <String, String>{
      for (final e in _dio.options.headers.entries)
        if (e.value is String) e.key: e.value as String,
      if (token.isNotEmpty) 'Authorization': 'Bearer $token',
    };
    final base = Uri.parse(_dio.options.baseUrl);
    return (
      base.replace(path: '${base.path}/api/recordings/$remoteId/file'),
      headers,
    );
  }

  /// Whether the node answers at all — any HTTP answer counts, even a
  /// refusal: the question is whether the network is back, not whether this
  /// request is welcome.
  Future<bool> reachable() async {
    try {
      await _dio.get('/api/system/status',
          options: Options(
            sendTimeout: const Duration(seconds: 10),
            receiveTimeout: const Duration(seconds: 10),
          ));
      return true;
    } on DioException catch (e) {
      return e.response != null;
    } catch (_) {
      return false;
    }
  }

  /// Renames a recording the node already has, which renames its file.
  Future<bool> renameRemote(String remoteId, String title) async {
    try {
      await _dio.patch('/api/recordings/$remoteId', data: {'title': title});
      return true;
    } catch (_) {
      return false;
    }
  }

  static String? _idOf(Object? recording) =>
      recording is Map ? recording['id'] as String? : null;

  /// The node's answer about a stored recording: its id, and which of the
  /// meeting's videos and photos it holds — the same item, filed in the
  /// library, with the phone's checksum. A node from before meetings lists
  /// none, so nothing of theirs is ever freed on its word.
  static UploadOutcome _stored(Recording r, Object? recording) {
    final onNode = <String>{};
    final items = recording is Map ? recording['items'] : null;
    if (items is List) {
      final mine = {for (final i in r.visualItems) i.id: i.checksum};
      for (final it in items.whereType<Map>()) {
        final id = it['item_id'];
        final photoId = it['photo_id'];
        if (id is String &&
            mine.containsKey(id) &&
            photoId is String &&
            photoId.isNotEmpty &&
            it['checksum'] == mine[id]) {
          onNode.add(id);
        }
      }
    }
    return UploadOutcome(ok: true, remoteId: _idOf(recording), onNode: onNode);
  }
}
