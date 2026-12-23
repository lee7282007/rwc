import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/recording.dart';
import 'package:rwc_app/services/recording_upload_client.dart';

/// A node in a box: answers the recording endpoints and keeps the bytes it
/// was sent, so a test can check exactly what arrived.
class FakeNode implements HttpClientAdapter {
  final List<RequestOptions> requests = [];
  final BytesBuilder received = BytesBuilder();
  bool duplicate = false;
  int startOffset = 0;
  int? conflictOnce;
  int completeStatus = 201;
  Map<String, dynamic> completeBody = {'id': 'node-1'};

  /// Ids the node says it lacks when the meeting completes.
  List<String>? missingOnComplete;

  /// Photo-library uploads: their init bodies, and the bytes per upload.
  final List<Map> photoInits = [];
  final Map<String, BytesBuilder> photoBytes = {};

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    requests.add(options);
    final path = options.path;
    if (path == '/api/photos/resumable/init') {
      final body = options.data as Map;
      photoInits.add(body);
      final id = (body['checksum'] as String).padRight(64, 'p');
      photoBytes[id] = BytesBuilder();
      return _json({'upload_id': id, 'offset': 0});
    }
    final photoChunk =
        RegExp(r'^/api/photos/resumable/([^/]+)$').firstMatch(path);
    if (photoChunk != null && photoBytes.containsKey(photoChunk[1])) {
      final bytes = <int>[];
      await for (final c in requestStream!) {
        bytes.addAll(c);
      }
      photoBytes[photoChunk[1]]!.add(bytes);
      final offset = int.parse(options.queryParameters['offset'] as String);
      return _json({'offset': offset + bytes.length});
    }
    if (path.startsWith('/api/photos/resumable/') &&
        path.endsWith('/complete')) {
      return _json({'id': 'photo'}, status: 201);
    }
    if (path.startsWith('/api/recordings/upload/') &&
        path.endsWith('/complete') &&
        missingOnComplete != null) {
      return _json(
          {'error': 'meeting items missing', 'missing': missingOnComplete},
          status: 409);
    }
    if (path == '/api/recordings/upload/init') {
      if (duplicate) {
        return _json({
          'duplicate': true,
          'recording': {'id': 'node-dup'}
        });
      }
      return _json({'upload_id': 'u' * 64, 'offset': startOffset});
    }
    if (path.startsWith('/api/photos/resumable/')) {
      final offset = int.parse(options.queryParameters['offset'] as String);
      if (conflictOnce != null) {
        final at = conflictOnce!;
        conflictOnce = null;
        return _json({'offset': at}, status: 409);
      }
      final bytes = <int>[];
      await for (final c in requestStream!) {
        bytes.addAll(c);
      }
      received.add(bytes);
      return _json({'offset': offset + bytes.length});
    }
    if (path.endsWith('/complete')) {
      return _json(completeBody, status: completeStatus);
    }
    return _json({'error': 'unexpected $path'}, status: 404);
  }

  ResponseBody _json(Object body, {int status = 200}) =>
      ResponseBody.fromString(
        jsonEncode(body),
        status,
        headers: {
          Headers.contentTypeHeader: [Headers.jsonContentType]
        },
      );

  @override
  void close({bool force = false}) {}
}

void main() {
  late Directory dir;
  late File audio;
  late Recording rec;

  setUp(() async {
    dir = await Directory.systemTemp.createTemp('recup');
    audio = File('${dir.path}/rec.m4a');
    await audio.writeAsBytes(List.generate(25, (i) => i));
    rec = Recording(
      id: 'rec-1',
      filename: 'rec.m4a',
      path: audio.path,
      durationMs: 5400000,
      createdAt: DateTime.utc(2026, 9, 24, 6, 30),
      status: UploadStatus.pending,
      checksum: 'c' * 64,
      title: '周会',
      tzOffsetMin: 480,
    );
  });
  tearDown(() => dir.delete(recursive: true));

  ResumableRecordingUploadClient client(FakeNode node) {
    final dio = Dio(BaseOptions(baseUrl: 'http://node'));
    dio.httpClientAdapter = node;
    return ResumableRecordingUploadClient.withDio(dio, chunkSize: 10);
  }

  test('sends the meeting details and every byte, then completes', () async {
    final node = FakeNode();
    final out = await client(node).upload(rec);

    expect(out.ok, isTrue);
    expect(out.remoteId, 'node-1');
    final init = node.requests.first.data as Map;
    expect(init['title'], '周会');
    expect(init['duration_ms'], 5400000);
    expect(init['tz_offset_min'], 480);
    expect(init['recorded_at'], '2026-09-24T06:30:00.000Z');
    expect(init['size'], 25);
    expect(node.received.toBytes(), List.generate(25, (i) => i));
    expect(node.requests.where((r) => r.method == 'PUT').length, 3);
  });

  test('picks up where an interrupted upload stopped', () async {
    final node = FakeNode()..startOffset = 20;
    final out = await client(node).upload(rec);
    expect(out.ok, isTrue);
    expect(node.received.toBytes(), List.generate(5, (i) => i + 20));
  });

  test('re-syncs when the node has a different amount', () async {
    final node = FakeNode()..conflictOnce = 10;
    final out = await client(node).upload(rec);
    expect(out.ok, isTrue);
    expect(node.received.toBytes(), List.generate(15, (i) => i + 10));
  });

  test('a recording the node already has is done at once', () async {
    final node = FakeNode()..duplicate = true;
    final out = await client(node).upload(rec);
    expect(out.ok, isTrue);
    expect(out.remoteId, 'node-dup');
    expect(node.requests.length, 1);
  });

  test('a lost complete response retried is still success', () async {
    final node = FakeNode()..completeStatus = 409;
    expect((await client(node).upload(rec)).ok, isTrue);
  });

  group('a meeting with a video and a photo', () {
    late Recording meeting;
    final t0 = DateTime.utc(2026, 10, 20, 6, 41);

    setUp(() async {
      final video = File('${dir.path}/vid-000.mov')..writeAsStringSync('VIDEO');
      final photo = File('${dir.path}/pic-000.jpg')..writeAsStringSync('PIC');
      meeting = rec.copyWith(items: [
        CaptureItem(
            id: 'aud-000',
            kind: CaptureKind.audio,
            path: audio.path,
            startedAt: t0,
            durationMs: 300000),
        CaptureItem(
            id: 'vid-000',
            kind: CaptureKind.video,
            path: video.path,
            startedAt: t0.add(const Duration(minutes: 5)),
            durationMs: 30000,
            checksum: 'v' * 64),
        CaptureItem(
            id: 'pic-000',
            kind: CaptureKind.photo,
            path: photo.path,
            startedAt: t0.add(const Duration(minutes: 6)),
            checksum: 'q' * 64),
        CaptureItem(
            id: 'aud-005',
            kind: CaptureKind.audio,
            path: audio.path,
            startedAt: t0.add(const Duration(minutes: 5, seconds: 31)),
            durationMs: 120000),
      ]);
    });

    test(
        'sends the video and photo to the library, then the audio with its '
        'item list', () async {
      final node = FakeNode();
      final out = await client(node).upload(meeting);
      expect(out.ok, isTrue);

      // Library first, each at the moment it was taken.
      expect(node.photoInits.map((b) => b['checksum']), ['v' * 64, 'q' * 64]);
      expect(node.photoInits.first['taken_at'], '2026-10-20T06:46:00.000Z');
      expect(node.photoInits.first['asset_id'], 'meeting:rec-1/vid-000');
      expect(node.photoInits.first['filename'], 'rec-1-vid-000.mov');
      expect(
          String.fromCharCodes(node.photoBytes['v' * 64]!.toBytes()), 'VIDEO');
      final initAt = node.requests
          .indexWhere((r) => r.path == '/api/recordings/upload/init');
      // The audio's own chunks share the photo chunk route; the library
      // uploads are the ones completed there.
      final lastPhoto = node.requests.lastIndexWhere((r) =>
          r.path.startsWith('/api/photos/') && r.path.endsWith('/complete'));
      expect(lastPhoto, greaterThan(0));
      expect(lastPhoto, lessThan(initAt));

      final init = node.requests[initAt].data as Map;
      expect(init['meeting_id'], 'rec-1');
      final items = (init['items'] as List).cast<Map>();
      expect(items.map((i) => i['id']),
          ['aud-000', 'vid-000', 'aud-005', 'pic-000']);
      expect(items[0], {
        'id': 'aud-000',
        'kind': 'audio',
        'started_at': '2026-10-20T06:41:00.000Z',
        'duration_ms': 300000,
      });
      expect(items[1]['checksum'], 'v' * 64);
      expect(items[3]['kind'], 'photo');
    });

    // Only what the node names with the phone's own bytes counts as held.
    test('the node\'s answer says which videos and photos it holds', () async {
      final node = FakeNode()
        ..completeBody = {
          'id': 'node-1',
          'items': [
            {'item_id': 'aud-000', 'kind': 'audio'},
            {
              'item_id': 'vid-000',
              'kind': 'video',
              'photo_id': 'p-v',
              'checksum': 'v' * 64
            },
            {
              'item_id': 'pic-000',
              'kind': 'photo',
              'photo_id': 'p-p',
              'checksum': 'x' * 64 // not the phone's bytes
            },
          ],
        };
      final out = await client(node).upload(meeting);
      expect(out.ok, isTrue);
      expect(out.onNode, {'vid-000'});
    });

    test('a node from before meetings confirms nothing', () async {
      final out = await client(FakeNode()).upload(meeting);
      expect(out.ok, isTrue);
      expect(out.onNode, isEmpty);
    });

    test('a node still missing items is not a success', () async {
      final node = FakeNode()..missingOnComplete = ['vid-000'];
      expect((await client(node).upload(meeting)).ok, isFalse);
    });

    // Step 4 frees the phone's copies once the node has them; a later
    // re-upload of the audio must not stumble on their absence.
    test('a video already freed from the phone is skipped', () async {
      File(meeting.visualItems.first.path).deleteSync();
      final node = FakeNode();
      expect((await client(node).upload(meeting)).ok, isTrue);
      expect(node.photoInits.map((b) => b['checksum']), ['q' * 64]);
    });
  });

  test('a recording without items sends no item list', () async {
    final node = FakeNode();
    await client(node).upload(rec);
    final init = node.requests.first.data as Map;
    expect(init.containsKey('items'), isFalse);
    expect(init.containsKey('meeting_id'), isFalse);
  });

  test('a missing file fails without contacting the node', () async {
    final node = FakeNode();
    final out =
        await client(node).upload(rec.copyWith(path: '${dir.path}/gone.m4a'));
    expect(out.ok, isFalse);
    expect(node.requests, isEmpty);
  });
}
