import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/person.dart';
import 'package:rwc_app/services/api_service.dart';

const _momKey = 'p-7c9e6679-7425-40de-944b-e07fc1f90ae7';
const _intoKey = 'p-1b4e28ba-2fa1-41d2-883f-0016d3cca427';
const _beach = '3f2a9c1e-5b7d-4e8a-9c0f-1a2b3c4d5e6f';
const _dinner = 'c8d1e4b2-0a7f-4c3e-9b5d-6e2f1a8c7d40';

const _faceA = FaceRef(
    faceId: 88231, photoId: _beach, x: 0.4123, y: 0.2201, w: 0.1187, h: 0.1583);
const _faceB = FaceRef(
    faceId: 90112,
    photoId: _dinner,
    x: 0.6011,
    y: 0.2840,
    w: 0.0960,
    h: 0.1280);

/// One request as the loopback node saw it.
class _LoopbackRequest {
  _LoopbackRequest(this.method, this.uri, this.query, this.body, this.headers);
  final String method;
  final Uri uri;
  final Map<String, dynamic> query;
  final Object? body;
  final Map<String, dynamic> headers;
}

/// The node's loopback port in a box: it records each request and answers
/// with [reply] (JSON, status [status]), or throws [fail] as a refused
/// connection would.
class _LoopbackNode implements HttpClientAdapter {
  final List<_LoopbackRequest> seen = [];
  Object reply = const {};
  int status = 200;
  String? text;
  Object? fail;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    seen.add(_LoopbackRequest(
        options.method,
        options.uri,
        Map.of(options.queryParameters),
        options.data,
        Map.of(options.headers)));
    if (fail != null) throw fail!;
    if (text != null) {
      return ResponseBody.fromString(text!, status, headers: {
        Headers.contentTypeHeader: ['text/plain; charset=utf-8']
      });
    }
    return ResponseBody.fromString(jsonEncode(reply), status, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType]
    });
  }

  @override
  void close({bool force = false}) {}
}

(ApiService, _LoopbackNode) _loopbackApi() {
  final api = ApiService('http://127.0.0.1:18081', localToken: 'desktop-tok');
  final node = _LoopbackNode();
  api.localDio.httpClientAdapter = node;
  return (api, node);
}

/// A photo as the node lists it, from the phone's camera. The node keeps one
/// photo per device and checksum, so each has its own SHA-256 and its own
/// phone asset id.
Map<String, dynamic> _photoJson(String id, String takenAt,
        {required String filename,
        required String checksum,
        required String assetId}) =>
    {
      'id': id,
      'filename': filename,
      'mime_type': 'image/heic',
      'size': 2483017,
      'width': 4032,
      'height': 3024,
      'taken_at': takenAt,
      'created_at': '2026-09-28T12:00:31Z',
      'checksum': checksum,
      'has_thumb': true,
      'device_id': 'b0c6a1d2-7e3f-4a5b-8c9d-0e1f2a3b4c5d',
      'client_asset_id': assetId,
    };

void main() {
  test('people calls go to the loopback port, without the node token',
      () async {
    final (api, node) = _loopbackApi();
    expect(api.localDio.options.baseUrl, 'http://127.0.0.1:18083');
    expect(api.localDio.options.connectTimeout, const Duration(seconds: 5));
    expect(api.localDio.options.receiveTimeout, const Duration(seconds: 60));

    node.reply = {
      'enabled': true,
      'ready': true,
      'progress': {'done': 19237, 'total': 19237},
      'me_prompt': null,
      'unnamed_frequent': 0,
      'people': [
        {'key': _momKey, 'name': '王秀兰', 'named': true, 'photo_count': 1284},
      ],
      'others': [],
      'others_total': 0,
      'hidden': [],
      'undo': null,
    };
    final o = await api.peopleOverview();

    expect(o.people.single.name, '王秀兰');
    final s = node.seen.single;
    expect(s.method, 'GET');
    expect(s.uri.toString(), 'http://127.0.0.1:18083/people');
    expect(s.headers.containsKey('X-Local-Token'), isFalse);
    expect(s.headers.containsKey('Authorization'), isFalse);
  });

  test('detail and faces of a person', () async {
    final (api, node) = _loopbackApi();
    node.reply = {
      'key': _momKey,
      'name': '王秀兰',
      'faces': [_faceA.toJson()],
      'face_total': 1391,
    };
    final d = await api.personDetail(_momKey);
    expect(d.faceTotal, 1391);
    expect(node.seen.last.method, 'GET');
    expect(node.seen.last.uri.path, '/people/$_momKey');

    node.reply = {
      'faces': [_faceB.toJson()],
      'total': 1391,
    };
    final first = await api.personFaces(_momKey);
    expect(node.seen.last.uri.path, '/people/$_momKey/faces');
    expect(node.seen.last.query, {'offset': 0, 'limit': 200});
    expect(first.faces.single.faceId, 90112);
    expect(first.total, 1391);

    await api.personFaces(_momKey, offset: 200, limit: 500);
    expect(node.seen.last.query, {'offset': 200, 'limit': 500});
  });

  test('photos of a person page on the (time, id) cursor', () async {
    final (api, node) = _loopbackApi();
    node.reply = {
      'photos': [
        _photoJson(_beach, '2026-09-28T11:42:05Z',
            filename: 'IMG_4821.HEIC',
            checksum:
                'c7e4097d569119612d3da48ca940bb1e174381e11e1f25232263b9cac709c01c',
            assetId: '7832D4C2-414E-4F53-8385-10D67ED6E790/L0/001'),
        _photoJson(_dinner, '2026-09-27T10:01:44Z',
            filename: 'IMG_4790.HEIC',
            checksum:
                '89cdf9b063f9aa83474eacba05e522a19fa566c79f60e78ef7e4cc35274d3c58',
            assetId: '320E8064-BDCF-44FB-A8F5-53C392DC4892/L0/001'),
      ],
      'total': 1284,
    };
    final first = await api.personPhotos(_momKey);
    expect(node.seen.last.method, 'GET');
    expect(node.seen.last.uri.path, '/people/$_momKey/photos');
    expect(node.seen.last.query, {'limit': 100});
    expect([for (final p in first.photos) p.id], [_beach, _dinner]);
    expect(first.total, 1284);

    await api.personPhotos(_momKey,
        before: DateTime.utc(2026, 9, 27, 10, 1, 44),
        beforeId: _dinner,
        limit: 50);
    expect(node.seen.last.query, {
      'limit': 50,
      'before': '2026-09-27T10:01:44.000Z',
      'before_id': _dinner,
    });
  });

  test('PUT /people/{key} sends only the fields given', () async {
    final (api, node) = _loopbackApi();
    node.reply = {'key': _momKey, 'summary': '起名：王秀兰；改称呼：王秀兰'};

    final w = await api
        .updatePerson(_momKey, name: '王秀兰', aliases: const ['妈妈', '老妈']);
    expect(w.key, _momKey);
    expect(w.summary, '起名：王秀兰；改称呼：王秀兰');
    expect(node.seen.last.method, 'PUT');
    expect(node.seen.last.uri.path, '/people/$_momKey');
    expect(node.seen.last.body, {
      'name': '王秀兰',
      'aliases': ['妈妈', '老妈'],
    });

    await api.updatePerson('g-12', hidden: true);
    expect(node.seen.last.uri.path, '/people/g-12');
    expect(node.seen.last.body, {'hidden': true});

    await api.updatePerson(_momKey, isMe: false);
    expect(node.seen.last.body, {'is_me': false});

    await api.updatePerson(_momKey, aliases: const []);
    expect(node.seen.last.body, {'aliases': []});
  });

  test('writes post their bodies to their routes', () async {
    final (api, node) = _loopbackApi();
    node.reply = {'key': _intoKey, 'summary': '合并：老妈 → 王秀兰'};

    expect((await api.mergePerson(_momKey, _intoKey)).key, _intoKey);
    expect(node.seen.last.method, 'POST');
    expect(node.seen.last.uri.path, '/people/$_momKey/merge');
    expect(node.seen.last.body, {'into': _intoKey});

    await api.unmergePerson(_intoKey, _momKey);
    expect(node.seen.last.uri.path, '/people/$_intoKey/unmerge');
    expect(node.seen.last.body, {'from': _momKey});

    await api.removeFaces(_momKey, const [_faceA, _faceB]);
    expect(node.seen.last.uri.path, '/people/$_momKey/remove');
    expect(node.seen.last.body, {
      'faces': [
        {
          'face_id': 88231,
          'photo_id': _beach,
          'box': [0.4123, 0.2201, 0.1187, 0.1583],
        },
        {
          'face_id': 90112,
          'photo_id': _dinner,
          'box': [0.6011, 0.2840, 0.0960, 0.1280],
        },
      ],
    });

    await api.splitFaces('g-12', const [_faceB]);
    expect(node.seen.last.uri.path, '/people/g-12/split');
    expect((node.seen.last.body as Map)['faces'], hasLength(1));

    await api.linkPerson(_momKey, 'phone_contact', '12');
    expect(node.seen.last.uri.path, '/people/$_momKey/link');
    expect(node.seen.last.body, {'kind': 'phone_contact', 'ref': '12'});

    await api.unlinkPerson(_momKey, 'wechat', 'wxid_k3m9x2p7q1');
    expect(node.seen.last.uri.path, '/people/$_momKey/unlink');
    expect(node.seen.last.body, {'kind': 'wechat', 'ref': 'wxid_k3m9x2p7q1'});

    for (final s in node.seen) {
      expect(s.method, 'POST');
    }
  });

  test('me prompt, undo, contacts and the face-index delete', () async {
    final (api, node) = _loopbackApi();

    node.reply = {'ok': true};
    await api.answerMePrompt('g-3', true);
    expect(node.seen.last.method, 'POST');
    expect(node.seen.last.uri.path, '/people/me-prompt');
    expect(node.seen.last.body, {'key': 'g-3', 'answer': 'yes'});
    await api.answerMePrompt('g-3', false);
    expect(node.seen.last.body, {'key': 'g-3', 'answer': 'no'});

    node.reply = {'ok': true, 'summary': '已撤销：起名：王秀兰'};
    expect(await api.undoPeopleChange(), '已撤销：起名：王秀兰');
    expect(node.seen.last.method, 'POST');
    expect(node.seen.last.uri.path, '/people/undo');
    expect(node.seen.last.body, <String, dynamic>{});

    node.reply = {
      'phone': {
        'available': true,
        'results': [
          {
            'kind': 'phone_contact',
            'ref': '12',
            'name': '王秀兰',
            'subtitle': '138 0013 8000'
          },
        ],
      },
      'wechat': {'available': false, 'results': []},
    };
    final found = await api.searchPeopleContacts('王');
    expect(node.seen.last.method, 'GET');
    expect(node.seen.last.uri.path, '/people/contacts');
    expect(node.seen.last.query, {'q': '王'});
    expect(found.phone.single.ref, '12');
    expect(found.wechatAvailable, isFalse);

    node.reply = {'ok': true, 'drive_copies_removed': false};
    expect(await api.deleteFaceIndex(), isFalse);
    expect(node.seen.last.method, 'POST');
    expect(node.seen.last.uri.path, '/faces/index/delete');
    expect(node.seen.last.body, <String, dynamic>{});
    node.reply = {'ok': true, 'drive_copies_removed': true};
    expect(await api.deleteFaceIndex(), isTrue);
  });

  test('a refusal comes back as PeopleApiException with its code', () async {
    final (api, node) = _loopbackApi();
    node.status = 400;
    node.reply = {'error': 'bad_request', 'message': '名字不能为空，最多 40 个字'};

    await expectLater(
      api.updatePerson(_momKey, name: ' '),
      throwsA(isA<PeopleApiException>()
          .having((e) => e.code, 'code', 'bad_request')
          .having((e) => e.message, 'message', '名字不能为空，最多 40 个字')),
    );

    node.status = 404;
    node.reply = {'error': 'not_found', 'message': '找不到这个人物'};
    await expectLater(
      api.personDetail('g-99'),
      throwsA(isA<PeopleApiException>()
          .having((e) => e.code, 'code', 'not_found')
          .having((e) => e.toString(), 'toString', '找不到这个人物')),
    );
  });

  test('no node, or a plain-text guard refusal, is a network error', () async {
    final (api, node) = _loopbackApi();
    node.fail = const SocketException('Connection refused');
    await expectLater(
      api.peopleOverview(),
      throwsA(isA<PeopleApiException>()
          .having((e) => e.code, 'code', 'network')
          .having((e) => e.message, 'message', '连不上本机节点')),
    );

    node.fail = null;
    node.status = 403;
    node.text = 'forbidden\n';
    await expectLater(
      api.undoPeopleChange(),
      throwsA(
          isA<PeopleApiException>().having((e) => e.code, 'code', 'network')),
    );
  });

  test('the crop URL is on the loopback port and keys on photo and box', () {
    final (api, _) = _loopbackApi();
    expect(
      api.faceCropUrl(_faceA),
      'http://127.0.0.1:18083/people/crop?photo=$_beach'
      '&box=0.4123,0.2201,0.1187,0.1583&size=160',
    );
    final url = Uri.parse(api.faceCropUrl(_faceB, size: 96));
    expect(url.path, '/people/crop');
    expect(url.queryParameters,
        {'photo': _dinner, 'box': '0.6011,0.2840,0.0960,0.1280', 'size': '96'});
  });
}
