import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/node_credentials.dart';
import 'package:rwc_app/services/resumable_upload_client.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// Records the headers each request arrives with and answers resumable init.
class _HeaderRecorder implements HttpClientAdapter {
  final List<Map<String, dynamic>> headers = [];

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    headers.add(Map.of(options.headers));
    return ResponseBody.fromString(
      jsonEncode({'upload_id': 'u' * 64, 'offset': 0}),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

Future<void> _init(Dio dio) => ResumableUploadClient(dio).initSession(
      size: 100 * 1024 * 1024,
      filename: 'IMG_0001.MOV',
      checksum: 'c' * 64,
      assetId: 'asset-1',
      takenAt: '2026-04-03T13:37:49Z',
      localAlbums: '[]',
    );

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    NodeCredentials.resetForTest();
  });
  tearDown(NodeCredentials.resetForTest);

  // The node now wants a credential on relayed requests, and only the chunk
  // PUT and complete get a grace pass. The handoff opens its sessions with
  // its own Dio, so without the account token every large relay upload would
  // die at init with 401.
  test('relay handoff init carries the account token', () async {
    NodeCredentials.configure(() async => 'tok-1');
    final dio = buildRelayUploadDio('https://relay.example.com', 'dev-1');
    final recorder = _HeaderRecorder();
    dio.httpClientAdapter = recorder;

    await _init(dio);

    expect(recorder.headers.single['Authorization'], 'Bearer tok-1');
    expect(recorder.headers.single['X-Device-ID'], 'dev-1');
    expect(recorder.headers.single['X-Relay'], '1');
  });

  test('an explicit Authorization header is left alone', () async {
    NodeCredentials.configure(() async => 'tok-1');
    final dio = buildRelayUploadDio('https://relay.example.com', 'dev-1');
    final recorder = _HeaderRecorder();
    dio.httpClientAdapter = recorder;
    dio.options.headers['Authorization'] = 'Bearer other';

    await _init(dio);

    expect(recorder.headers.single['Authorization'], 'Bearer other');
  });

  test('no token, no Authorization header', () async {
    NodeCredentials.configure(() async => '');
    final dio = buildRelayUploadDio('https://relay.example.com', 'dev-1');
    final recorder = _HeaderRecorder();
    dio.httpClientAdapter = recorder;

    await _init(dio);

    expect(recorder.headers.single.containsKey('Authorization'), isFalse);
  });
}
