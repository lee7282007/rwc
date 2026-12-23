import 'dart:convert';
import 'dart:io';
import 'dart:isolate';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/node_credentials.dart';
import 'package:rwc_app/services/phone_sync_client.dart';
import 'package:rwc_app/services/phone_sync_fingerprint.dart';
import 'package:rwc_app/services/phone_sync_models.dart';
import 'package:rwc_app/services/phone_sync_settings.dart';

/// The iPhone's identifierForVendor, as the app sends it in X-Device-ID.
const _deviceId = '6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C';

/// The LAN and relay URLs HomeScreen hands the client.
const _lan = 'http://192.168.1.20:18081';
const _relay = 'https://registry.example.com';

/// A registry access token as GenerateAccessToken mints it: HS256 over
/// {"sub":"3f2b8c1e-7a4d-4e9b-9c1f-5d6e7a8b9c0d","network_user":"pb_3f2b8c1e",
/// "exp":0,"iat":0}. And a node device credential (64 hex).
const _accountToken = 'eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9'
    '.eyJzdWIiOiIzZjJiOGMxZS03YTRkLTRlOWItOWMxZi01ZDZlN2E4YjljMGQiLCJuZXR3b3'
    'JrX3VzZXIiOiJwYl8zZjJiOGMxZSIsImV4cCI6MCwiaWF0IjowfQ'
    '.0XpE-ELV7io6XN5gNu2ySkhTUHcz5BelKRqfPgWJF0o';
const _deviceToken =
    '9f2c4e6a8b0d1f3e5a7c9e1b3d5f7a9c0e2b4d6f8a1c3e5b7d9f0a2c4e6b8d0f';

/// What a hotel Wi-Fi's captive portal answers to any request before login.
const _portalPage = '<html><head><meta http-equiv="refresh" '
    'content="0; url=http://10.0.0.1/portal/login"></head>'
    '<body>正在跳转到上网认证页面…</body></html>';

/// A text/html reply body for [_Node].
class _Html {
  const _Html(this.page);

  final String page;
}

/// A node (or the relay in front of it) in a box: keeps every request and
/// answers each with the next canned reply.
class _Node implements HttpClientAdapter {
  _Node(this.replies);

  /// (status, body) per request, in order. A null body is an empty reply
  /// (the registry proxy's 502), a String is text/plain (gin's 404), an
  /// [_Html] is text/html, anything else is JSON.
  final List<(int, Object?)> replies;
  final List<RequestOptions> requests = [];

  /// Refuse the connection, like a P2P loopback whose proxy has died.
  bool refuse = false;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    requests.add(options);
    if (refuse) throw const SocketException('Connection refused');
    final (status, body) = replies.removeAt(0);
    if (body == null) return ResponseBody.fromString('', status);
    if (body is String) {
      return ResponseBody.fromString(body, status, headers: {
        Headers.contentTypeHeader: ['text/plain']
      });
    }
    if (body is _Html) {
      return ResponseBody.fromString(body.page, status, headers: {
        Headers.contentTypeHeader: ['text/html; charset=utf-8']
      });
    }
    return ResponseBody.fromString(jsonEncode(body), status, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType]
    });
  }

  @override
  void close({bool force = false}) {}
}

/// One request as [_Wire] saw it. Header names are lower case.
typedef _Seen = ({
  String method,
  String path,
  Map<String, String> headers,
  Map<String, dynamic> body,
});

/// A node on a real loopback socket, for what only the production Dio adds:
/// the headers and the connect timeout. Installed as HttpOverrides.global, it
/// gives every HttpClient a connectionFactory that dials the loopback server
/// whatever host the URL names. HttpClient uses such a socket as it is,
/// without TLS, so the https relay URL arrives here as plain HTTP too.
class _Wire extends HttpOverrides {
  late final HttpServer _server;
  final List<_Seen> requests = [];

  /// Every HttpClient Dio created, so a test can read its connectionTimeout.
  final List<HttpClient> clients = [];

  Future<void> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    _server.listen((req) async {
      final bytes = await req
          .fold<List<int>>(<int>[], (all, chunk) => all..addAll(chunk));
      final headers = <String, String>{};
      req.headers.forEach((name, values) => headers[name] = values.join(', '));
      requests.add((
        method: req.method,
        path: req.uri.path,
        headers: headers,
        body:
            jsonDecode(utf8.decode(gzip.decode(bytes))) as Map<String, dynamic>,
      ));
      req.response
        ..statusCode = 200
        ..headers.contentType = ContentType.json
        ..write(jsonEncode({'need': <String>[], 'total': 0, 'deleted': 0}));
      await req.response.close();
    });
    HttpOverrides.global = this;
  }

  Future<void> stop() async {
    HttpOverrides.global = null;
    await _server.close(force: true);
  }

  @override
  HttpClient createHttpClient(SecurityContext? context) {
    final client = super.createHttpClient(context)
      // An https_proxy in the environment would otherwise get a CONNECT.
      ..findProxy = ((_) => 'DIRECT')
      ..connectionFactory = (uri, proxyHost, proxyPort) =>
          Socket.startConnect(InternetAddress.loopbackIPv4, _server.port);
    clients.add(client);
    return client;
  }
}

/// A timed meeting and an all-day holiday, as CalendarReader returns them.
final Map<String, Object?> _meeting = {
  'key': 'CAL-1|EV-9|2026-09-30T01:20:00Z',
  'calendar_id': 'CAL-1',
  'calendar_name': '工作',
  'account_name': 'iCloud',
  'title': '项目评审',
  'all_day': false,
  'start': '2026-09-30T01:20:00Z',
  'end': '2026-09-30T02:00:00Z',
  'time_zone': 'Asia/Shanghai',
  'start_date': '',
  'end_date': '',
  'location': '会议室 3',
  'notes': '带上周报',
  'attendees': [
    {
      'name': '何伟',
      'email': 'hewei@example.com',
      'status': 'accepted',
      'role': 'required'
    },
  ],
  'recurring': false,
  'recurrence_rule': '',
  'url': '',
};

final Map<String, Object?> _holiday = {
  'key': 'CAL-2|EV-7|2026-10-01',
  'calendar_id': 'CAL-2',
  'calendar_name': '中国节假日',
  'account_name': '订阅日历',
  'title': '国庆节',
  'all_day': true,
  'start': '',
  'end': '',
  'time_zone': '',
  'start_date': '2026-10-01',
  'end_date': '2026-10-07',
  'location': '',
  'notes': '',
  'attendees': <Object?>[],
  'recurring': false,
  'recurrence_rule': '',
  'url': '',
};

/// A contact, as ContactsReader returns it on iOS.
final Map<String, Object?> _heWei = {
  'key': '410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson',
  'display_name': '何伟',
  'name': {
    'given': '伟',
    'middle': '',
    'family': '何',
    'prefix': '',
    'suffix': '',
    'nickname': '',
    'phonetic_given': 'wei',
    'phonetic_middle': '',
    'phonetic_family': 'he',
  },
  'phones': [
    {'value': '+86 138-0013-8000', 'label': 'mobile', 'custom_label': ''},
    {'value': '010-12345678', 'label': 'custom', 'custom_label': '工作2'},
  ],
  'emails': [
    {'value': 'hewei@example.com', 'label': 'work', 'custom_label': ''},
  ],
  'addresses': <Object?>[],
  'organizations': [
    {'company': '某某科技', 'department': '产品部', 'job_title': '产品经理'},
  ],
  'dates': [
    {
      'year': 1990,
      'month': 2,
      'day': 29,
      'label': 'birthday',
      'custom_label': ''
    },
  ],
  'websites': <Object?>[],
  'social': [
    {'value': '12345', 'label': 'qq', 'custom_label': ''},
  ],
  'relations': <Object?>[],
  'groups': ['同事'],
  'avatar': '/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsL',
};

void main() {
  setUp(NodeCredentials.resetForTest);
  tearDown(NodeCredentials.resetForTest);

  /// A client over [node]; the production headers are tested with [_Wire].
  PhoneSyncClient client(_Node node, {String baseUrl = _lan}) =>
      PhoneSyncClient.withDio(
          Dio(BaseOptions(baseUrl: baseUrl))..httpClientAdapter = node,
          deviceId: _deviceId,
          offload: phoneSyncInline);

  Map<String, dynamic> sent(RequestOptions r) =>
      jsonDecode(utf8.decode(gzip.decode(r.data as List<int>)))
          as Map<String, dynamic>;

  test('manifest: gzipped keys and fps', () async {
    final node = _Node([
      (
        200,
        {
          'need': ['CAL-1|EV-9|2026-09-30T01:20:00Z'],
          'total': 2,
          'deleted': 1
        }
      ),
    ]);

    final reply = await client(node).postManifest(
        PhoneDataKind.calendar, buildSyncItems([_meeting, _holiday]));

    expect(reply.need, ['CAL-1|EV-9|2026-09-30T01:20:00Z']);
    expect(reply.total, 2);
    expect(reply.deleted, 1);
    final r = node.requests.single;
    expect(r.method, 'POST');
    expect(r.uri.toString(), 'http://192.168.1.20:18081/api/calendar/manifest');
    expect(r.headers['Content-Encoding'], 'gzip');
    expect(r.contentType, Headers.jsonContentType);
    expect(r.data, isA<Uint8List>());
    expect(sent(r), {
      'device_id': _deviceId,
      'items': [
        {
          'key': 'CAL-1|EV-9|2026-09-30T01:20:00Z',
          'fp': fingerprintOf(_meeting)
        },
        {'key': 'CAL-2|EV-7|2026-10-01', 'fp': fingerprintOf(_holiday)},
      ],
    });
  });

  test('items: every field plus fp, on the contacts path', () async {
    final node = _Node([
      (200, {'saved': 1, 'rejected': <String>[]}),
    ]);

    final reply = await client(node)
        .postItems(PhoneDataKind.contacts, buildSyncItems([_heWei]));

    expect(reply.saved, 1);
    expect(reply.rejected, isEmpty);
    final r = node.requests.single;
    expect(r.path, '/api/contacts/items');
    expect(sent(r), {
      'device_id': _deviceId,
      'items': [
        {..._heWei, 'fp': fingerprintOf(_heWei)},
      ],
    });
  });

  test('the node names the items it refused', () async {
    final node = _Node([
      (
        200,
        {
          'saved': 1,
          'rejected': ['CAL-2|EV-7|2026-10-01']
        }
      ),
    ]);

    final reply = await client(node).postItems(
        PhoneDataKind.calendar, buildSyncItems([_meeting, _holiday]));

    expect(reply.saved, 1);
    expect(reply.rejected, ['CAL-2|EV-7|2026-10-01']);
  });

  group('on a real socket', () {
    late _Wire wire;

    setUp(() async {
      wire = _Wire();
      await wire.start();
    });
    tearDown(() => wire.stop());

    test('LAN URL: the phone headers and a 10-s connect timeout', () async {
      NodeCredentials.configure(() async => _accountToken);
      NodeCredentials.setDeviceTokenForTest(_deviceToken);

      await PhoneSyncClient(_lan, deviceId: _deviceId, offload: phoneSyncInline)
          .postManifest(
              PhoneDataKind.calendar, buildSyncItems([_meeting, _holiday]));

      final r = wire.requests.single;
      expect(r.method, 'POST');
      expect(r.path, '/api/calendar/manifest');
      expect(r.headers['host'], '192.168.1.20:18081');
      expect(r.headers['x-device-id'], _deviceId);
      expect(r.headers['authorization'], 'Bearer $_accountToken');
      expect(r.headers['x-device-token'], _deviceToken);
      expect(r.headers['content-encoding'], 'gzip');
      expect(r.headers['content-type'], Headers.jsonContentType);
      expect(r.headers.containsKey('x-relay'), isFalse);
      expect(r.body['device_id'], _deviceId);
      // D33. Dio copies connectTimeout onto the HttpClient; send and receive
      // are Dio's own timers and can't be seen from here.
      expect(
          wire.clients.single.connectionTimeout, const Duration(seconds: 10));
    });

    test('relay URL: X-Relay set, no credential headers when none is known',
        () async {
      await PhoneSyncClient(_relay,
              deviceId: _deviceId, offload: phoneSyncInline)
          .postManifest(PhoneDataKind.contacts, buildSyncItems([_heWei]));

      final r = wire.requests.single;
      expect(r.path, '/api/contacts/manifest');
      expect(r.headers['host'], 'registry.example.com');
      expect(r.headers['x-relay'], '1');
      expect(r.headers['x-device-id'], _deviceId);
      expect(r.headers.containsKey('authorization'), isFalse);
      expect(r.headers.containsKey('x-device-token'), isFalse);
    });
  });

  group('a failed call becomes the error the phone shows', () {
    final cases = <String, ((int, Object?), String)>{
      'old node (gin 404)': (
        (404, '404 page not found'),
        PhoneSyncError.oldNode
      ),
      'registry without the relay route': (
        (401, {'error': 'unauthorized'}),
        PhoneSyncError.relayNotReady
      ),
      'node refused the token': (
        (401, {'error': 'authentication required'}),
        PhoneSyncError.unauthorized
      ),
      '允许手机备份 is off': (
        (403, {'error': 'mobile backup is disabled'}),
        PhoneSyncError.backupDisabled
      ),
      'batch over the node cap': (
        (413, {'error': 'body too large'}),
        PhoneSyncError.tooLarge
      ),
      'node store error': (
        (500, {'error': 'sync failed'}),
        PhoneSyncError.server
      ),
      'relay: node offline or tunnel down': (
        (502, null),
        PhoneSyncError.network
      ),
      'nginx: unavailable': ((503, null), PhoneSyncError.network),
      'nginx: gateway timeout': ((504, null), PhoneSyncError.network),
    };
    cases.forEach((name, c) {
      final (reply, code) = c;
      test('$name → $code', () async {
        final node = _Node([reply]);
        await expectLater(
          client(node)
              .postManifest(PhoneDataKind.calendar, buildSyncItems([_meeting])),
          throwsA(isA<PhoneSyncException>()
              .having((e) => e.code, 'code', code)
              .having((e) => e.status, 'status', reply.$1)),
        );
      });
    });

    test('a 200 that is not the node\'s JSON (captive portal) → server',
        () async {
      final node = _Node([(200, const _Html(_portalPage))]);
      await expectLater(
        client(node)
            .postManifest(PhoneDataKind.calendar, buildSyncItems([_meeting])),
        throwsA(isA<PhoneSyncException>()
            .having((e) => e.code, 'code', PhoneSyncError.server)
            .having((e) => e.status, 'status', 200)),
      );
    });

    test('connection refused → network', () async {
      final node = _Node([])..refuse = true;
      await expectLater(
        client(node)
            .postItems(PhoneDataKind.contacts, buildSyncItems([_heWei])),
        throwsA(isA<PhoneSyncException>()
            .having((e) => e.code, 'code', PhoneSyncError.network)
            .having((e) => e.status, 'status', isNull)),
      );
    });
  });

  test('classifySyncError', () {
    expect(classifySyncError(null, null), PhoneSyncError.network);
    expect(classifySyncError(401, '<html>401 Authorization Required</html>'),
        PhoneSyncError.unauthorized);
    expect(classifySyncError(403, {'error': '该账户没有这台存储节点的权限'}),
        PhoneSyncError.server);
    expect(classifySyncError(400, {'error': 'invalid manifest'}),
        PhoneSyncError.server);
  });

  test('gzipJsonOff runs the encoding on another isolate', () async {
    final body = {
      'device_id': _deviceId,
      'items': [_meeting, _holiday],
    };

    final bytes = await gzipJsonOff(body, Isolate.run);

    expect(bytes, isA<Uint8List>());
    expect(jsonDecode(utf8.decode(gzip.decode(bytes))), body);
    expect(gzip.decode(gzipJson(body)), gzip.decode(bytes));
  });
}
