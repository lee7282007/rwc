import 'dart:convert';
import 'dart:io';
import 'dart:typed_data' show BytesBuilder;

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/resumable_upload_client.dart';

/// In-memory stub of the server's resumable upload endpoints.
class _StubServer {
  _StubServer({this.initialOffset = 0, this.duplicate = false});

  final int initialOffset;
  final bool duplicate;

  late HttpServer _server;
  final received = BytesBuilder();
  final appendOffsets = <int>[];
  bool completed = false;
  int conflictsToServe = 0;
  int conflictOffset = 0;

  Future<String> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    received.add(List.filled(initialOffset, 0x5a));
    _server.listen(_handle);
    return 'http://127.0.0.1:${_server.port}';
  }

  Future<void> _handle(HttpRequest req) async {
    final path = req.uri.path;
    if (path == '/api/photos/resumable/init') {
      await utf8.decodeStream(req);
      final body = duplicate
          ? {'duplicate': true}
          : {'upload_id': 'a' * 64, 'offset': received.length};
      req.response
        ..statusCode = 200
        ..headers.contentType = ContentType.json
        ..write(jsonEncode(body));
      await req.response.close();
      return;
    }
    if (path.endsWith('/complete')) {
      completed = true;
      req.response
        ..statusCode = 201
        ..headers.contentType = ContentType.json
        ..write(jsonEncode({'id': 'photo-1'}));
      await req.response.close();
      return;
    }
    // Chunk append.
    final bytes = <int>[];
    await for (final chunk in req) {
      bytes.addAll(chunk);
    }
    if (conflictsToServe > 0) {
      conflictsToServe--;
      req.response
        ..statusCode = 409
        ..headers.contentType = ContentType.json
        ..write(
            jsonEncode({'error': 'offset mismatch', 'offset': conflictOffset}));
      await req.response.close();
      return;
    }
    appendOffsets.add(int.parse(req.uri.queryParameters['offset']!));
    received.add(bytes);
    req.response
      ..statusCode = 200
      ..headers.contentType = ContentType.json
      ..write(jsonEncode({'offset': received.length}));
    await req.response.close();
  }

  Future<void> stop() => _server.close(force: true);
}

Future<File> _tempFile(List<int> bytes) async {
  final dir = await Directory.systemTemp.createTemp('resumable_test');
  final f = File('${dir.path}/clip.mp4');
  await f.writeAsBytes(bytes);
  return f;
}

void main() {
  test('uploads a file in chunks and completes', () async {
    final content = List<int>.generate(100, (i) => i % 251);
    final server = _StubServer();
    final base = await server.start();
    addTearDown(server.stop);

    final client = ResumableUploadClient(
      Dio(BaseOptions(baseUrl: base)),
      chunkSize: 32,
    );
    final file = await _tempFile(content);

    final ok = await client.upload(
      file: file,
      filename: 'clip.mp4',
      checksum: 'c' * 64,
      assetId: 'asset-1',
      takenAt: '2026-07-08T00:00:00Z',
      localAlbums: '[]',
    );

    expect(ok, isTrue);
    expect(server.completed, isTrue);
    expect(server.received.toBytes(), content);
    expect(server.appendOffsets, [0, 32, 64, 96]);
  });

  test('resumes from the server-reported offset', () async {
    final content = List<int>.generate(100, (i) => i % 251);
    final server = _StubServer(initialOffset: 64);
    final base = await server.start();
    addTearDown(server.stop);

    final client = ResumableUploadClient(
      Dio(BaseOptions(baseUrl: base)),
      chunkSize: 32,
    );
    final file = await _tempFile(content);

    final ok = await client.upload(
      file: file,
      filename: 'clip.mp4',
      checksum: 'c' * 64,
      assetId: 'asset-1',
      takenAt: '2026-07-08T00:00:00Z',
      localAlbums: '[]',
    );

    expect(ok, isTrue);
    // Only the missing tail was sent.
    expect(server.appendOffsets, [64, 96]);
    expect(server.received.length, 100);
  });

  test('recovers when the server reports an offset conflict', () async {
    final content = List<int>.generate(64, (i) => i);
    final server = _StubServer()
      ..conflictsToServe = 1
      ..conflictOffset = 0;
    final base = await server.start();
    addTearDown(server.stop);

    final client = ResumableUploadClient(
      Dio(BaseOptions(baseUrl: base)),
      chunkSize: 32,
    );
    final file = await _tempFile(content);

    final ok = await client.upload(
      file: file,
      filename: 'clip.mp4',
      checksum: 'c' * 64,
      assetId: 'asset-1',
      takenAt: '2026-07-08T00:00:00Z',
      localAlbums: '[]',
    );

    expect(ok, isTrue);
    expect(server.received.toBytes(), content);
    expect(server.completed, isTrue);
  });

  test('returns true immediately for duplicates without sending bytes',
      () async {
    final server = _StubServer(duplicate: true);
    final base = await server.start();
    addTearDown(server.stop);

    final client = ResumableUploadClient(Dio(BaseOptions(baseUrl: base)));
    final file = await _tempFile([1, 2, 3]);

    final ok = await client.upload(
      file: file,
      filename: 'clip.mp4',
      checksum: 'c' * 64,
      assetId: 'asset-1',
      takenAt: '2026-07-08T00:00:00Z',
      localAlbums: '[]',
    );

    expect(ok, isTrue);
    expect(server.appendOffsets, isEmpty);
    expect(server.completed, isFalse);
  });
}
