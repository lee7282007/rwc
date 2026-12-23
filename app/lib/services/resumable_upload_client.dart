import 'dart:io';
import 'dart:math';

import 'package:dio/dio.dart';

/// Files at or above this size skip the single-shot multipart upload and use
/// the resumable chunked path, so a dropped connection only costs one chunk.
const int largeFileThresholdBytes = 64 * 1024 * 1024;

/// Result of opening (or resuming) a resumable upload session.
class ResumableInitResult {
  const ResumableInitResult({
    required this.duplicate,
    this.uploadId,
    this.offset = 0,
  });

  /// Server already has this content for this device.
  final bool duplicate;
  final String? uploadId;
  final int offset;
}

/// Chunked, resumable uploader for large files (videos).
///
/// Talks to the storage node's `/api/photos/resumable/*` endpoints. Progress
/// lives on the server (keyed by device + checksum), so an interrupted backup
/// continues from the last received byte after a restart instead of
/// re-sending the whole file.
class ResumableUploadClient {
  ResumableUploadClient(this._dio, {this.chunkSize = 8 * 1024 * 1024});

  final Dio _dio;
  final int chunkSize;

  /// Open (or resume) a session for the given content. The server keys the
  /// session by device + checksum, so this also reports the resume offset.
  Future<ResumableInitResult> initSession({
    required int size,
    required String filename,
    required String checksum,
    required String assetId,
    required String takenAt,
    required String localAlbums,
  }) async {
    // Tiny request/response: never let it queue behind bulk uploads on a
    // congested link for the default 10 minutes.
    final init = await _dio.post(
      '/api/photos/resumable/init',
      data: {
        'checksum': checksum,
        'size': size,
        'filename': filename,
        'asset_id': assetId,
        'taken_at': takenAt,
        'local_albums': localAlbums,
      },
      options: Options(
        sendTimeout: const Duration(seconds: 30),
        receiveTimeout: const Duration(seconds: 60),
      ),
    );
    final initData = init.data as Map;
    if (initData['duplicate'] == true) {
      return const ResumableInitResult(duplicate: true);
    }
    return ResumableInitResult(
      duplicate: false,
      uploadId: initData['upload_id'] as String,
      offset: (initData['offset'] as num).toInt(),
    );
  }

  /// Uploads [file], resuming any partial transfer the server already has.
  /// Returns true once the server has the complete file (either uploaded now
  /// or already known as a duplicate).
  Future<bool> upload({
    required File file,
    required String filename,
    required String checksum,
    required String assetId,
    required String takenAt,
    required String localAlbums,
    void Function(int sent, int total)? onProgress,
  }) async {
    final size = await file.length();

    final init = await initSession(
      size: size,
      filename: filename,
      checksum: checksum,
      assetId: assetId,
      takenAt: takenAt,
      localAlbums: localAlbums,
    );
    if (init.duplicate) return true;

    final uploadId = init.uploadId!;
    await putChunks(
      uploadId: uploadId,
      file: file,
      offset: init.offset,
      size: size,
      onProgress: onProgress,
    );

    try {
      await _dio.post('/api/photos/resumable/$uploadId/complete');
      return true;
    } on DioException catch (e) {
      // Duplicate at completion time means another path already stored it.
      if (e.response?.statusCode == 409) return true;
      rethrow;
    }
  }

  /// Sends [file] from [offset] to [size] in chunks to an open session.
  /// Shared by photo and recording uploads: only opening and completing a
  /// session differ between them.
  Future<void> putChunks({
    required String uploadId,
    required File file,
    required int offset,
    required int size,
    void Function(int sent, int total)? onProgress,
  }) async {
    onProgress?.call(offset, size);

    final raf = await file.open();
    try {
      while (offset < size) {
        final len = min(chunkSize, size - offset);
        await raf.setPosition(offset);
        final bytes = await raf.read(len);

        try {
          final resp = await _dio.put(
            '/api/photos/resumable/$uploadId',
            queryParameters: {'offset': '$offset'},
            data: Stream<List<int>>.fromIterable([bytes]),
            options: Options(
              contentType: 'application/octet-stream',
              headers: {Headers.contentLengthHeader: bytes.length},
              // Per-chunk cap: a stalled direct connection recovers in
              // minutes instead of the client's global 10-minute timeout.
              sendTimeout: const Duration(minutes: 2),
              receiveTimeout: const Duration(minutes: 2),
            ),
          );
          offset = ((resp.data as Map)['offset'] as num).toInt();
        } on DioException catch (e) {
          final data = e.response?.data;
          if (e.response?.statusCode == 409 && data is Map) {
            // Server has a different amount than we thought; re-sync.
            offset = (data['offset'] as num).toInt();
            continue;
          }
          rethrow;
        }
        onProgress?.call(offset, size);
      }
    } finally {
      await raf.close();
    }
  }
}
