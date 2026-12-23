import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/node_credentials.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// Answers each request with [answer], or throws what it returns.
class _Adapter implements HttpClientAdapter {
  _Adapter(this.answer);
  Object Function(RequestOptions options) answer;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    final a = answer(options);
    if (a is ResponseBody) return a;
    throw a;
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _json(Object body, [int status = 200]) => ResponseBody.fromString(
      jsonEncode(body),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );

final _expired = HandshakeException(
  'Handshake error in client',
  const OSError(
      'CERTIFICATE_VERIFY_FAILED: certificate has expired(handshake.cc:393)',
      1),
);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    NodeCredentials.resetForTest();
    RelayTlsWatch.resetForTest();
  });
  tearDown(() {
    NodeCredentials.resetForTest();
    RelayTlsWatch.resetForTest();
  });

  group('RelayCertInfo.fromStatus', () {
    test('reads relay_cert from the node status', () {
      final info = RelayCertInfo.fromStatus({
        'photo_count': 3,
        'relay_cert': {'level': 'soon', 'days_left': 10, 'host': 'x:443'},
      });
      expect(info?.level, 'soon');
      expect(info?.daysLeft, 10);
    });

    test('is null for a node that does not report one', () {
      expect(RelayCertInfo.fromStatus({'photo_count': 3}), isNull);
      expect(RelayCertInfo.fromStatus(null), isNull);
      expect(RelayCertInfo.fromStatus({'relay_cert': 'bogus'}), isNull);
      expect(
          RelayCertInfo.fromStatus({
            'relay_cert': {'level': ''}
          }),
          isNull);
    });

    test('reads when the certificate runs out', () {
      final info = RelayCertInfo.fromStatus({
        'relay_cert': {
          'level': 'soon',
          'days_left': 10.0,
          'not_after': '2026-10-17T12:00:00Z',
        },
      });
      expect(info?.daysLeft, 10);
      expect(info?.notAfter, DateTime.utc(2026, 10, 17, 12));
      expect(
          RelayCertInfo.fromStatus({
            'relay_cert': {'level': 'soon', 'not_after': 'soon-ish'},
          })?.notAfter,
          isNull);
    });
  });

  group('relayCertWarning', () {
    test('warns with the days left when it is soon', () {
      expect(
        relayCertWarning(const RelayCertInfo(level: 'soon', daysLeft: 10)),
        '中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。',
      );
    });

    // 20:00 in Beijing. A certificate that runs out at 08:00 tomorrow is
    // 12 hours away, not "today".
    final now = DateTime.utc(2026, 10, 7, 12);
    String? soonAt(Duration left, {int? daysLeft}) => relayCertWarning(
          RelayCertInfo(
              level: 'soon', daysLeft: daysLeft, notAfter: now.add(left)),
          now: now,
        );

    test('counts hours, not "today", under a day left', () {
      expect(soonAt(const Duration(hours: 12), daysLeft: 0),
          '中转服务器证书将在 12 小时后过期，过期后手机不在家时无法备份。');
    });

    test('a full day left is a day; a minute less is 23 hours', () {
      expect(soonAt(const Duration(hours: 24), daysLeft: 1),
          '中转服务器证书将在 1 天后过期，过期后手机不在家时无法备份。');
      expect(soonAt(const Duration(hours: 24) - const Duration(minutes: 1)),
          '中转服务器证书将在 23 小时后过期，过期后手机不在家时无法备份。');
    });

    test('a full hour left is an hour; less is "within the hour"', () {
      expect(
          soonAt(const Duration(hours: 1)), '中转服务器证书将在 1 小时后过期，过期后手机不在家时无法备份。');
      expect(soonAt(const Duration(minutes: 59)),
          '中转服务器证书将在 1 小时内过期，过期后手机不在家时无法备份。');
    });

    test('counts days from when it runs out, not from the last check', () {
      // Checked a while ago, when it said 11; it is 10 days away now.
      expect(soonAt(const Duration(days: 10, hours: 5), daysLeft: 11),
          '中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。');
    });

    test('once it has run out it says so', () {
      expect(soonAt(Duration.zero), relayCertBadText);
      expect(
          soonAt(const Duration(minutes: -1), daysLeft: 0), relayCertBadText);
    });

    test('without the date, 0 days is only "soon"', () {
      expect(
        relayCertWarning(const RelayCertInfo(level: 'soon', daysLeft: 0)),
        '中转服务器证书即将过期，过期后手机不在家时无法备份。',
      );
      expect(
        relayCertWarning(const RelayCertInfo(level: 'soon')),
        '中转服务器证书即将过期，过期后手机不在家时无法备份。',
      );
    });

    test('says the certificate is invalid when it is bad', () {
      expect(
        relayCertWarning(const RelayCertInfo(level: 'bad', daysLeft: -2)),
        '中转服务器证书已失效，手机不在家时无法备份。',
      );
    });

    test('stays quiet for ok, unknown and nothing reported', () {
      expect(relayCertWarning(const RelayCertInfo(level: 'ok', daysLeft: 60)),
          isNull);
      expect(relayCertWarning(const RelayCertInfo(level: 'unknown')), isNull);
      expect(relayCertWarning(null), isNull);
    });
  });

  group('phoneRelayCertBanner', () {
    test("the phone's own failed handshake comes first", () {
      expect(
        phoneRelayCertBanner(
          relayTlsFailing: true,
          node: const RelayCertInfo(level: 'soon', daysLeft: 3),
        ),
        '无法安全连接中转服务器（证书无效或已过期），手机不在家时暂时无法备份。',
      );
    });

    test("otherwise the node's check", () {
      expect(
        phoneRelayCertBanner(
          relayTlsFailing: false,
          node: const RelayCertInfo(level: 'bad'),
        ),
        '中转服务器证书已失效，手机不在家时无法备份。',
      );
      expect(
        phoneRelayCertBanner(
          relayTlsFailing: false,
          node: const RelayCertInfo(level: 'ok', daysLeft: 80),
        ),
        isNull,
      );
    });
  });

  group('isTlsCertificateError', () {
    RequestOptions opts() =>
        RequestOptions(path: '/api/system/status', baseUrl: 'https://relay');

    test('a certificate the TLS stack refused', () {
      expect(isTlsCertificateError(_expired), isTrue);
      expect(
          isTlsCertificateError(
              DioException(requestOptions: opts(), error: _expired)),
          isTrue);
      expect(
          isTlsCertificateError(
              DioException.badCertificate(requestOptions: opts())),
          isTrue);
      expect(
          isTlsCertificateError(const TlsException(
              'BAD_CERTIFICATE', OSError('bad certificate'))),
          isTrue);
      expect(isTlsCertificateError(const CertificateException('bad')), isTrue);
      // An alert from the server about a CA it does not know of, in BoringSSL's
      // spelling and in words.
      expect(
          isTlsCertificateError(const TlsException(
              'Handshake error', OSError('TLSV1_ALERT_UNKNOWN_CA'))),
          isTrue);
      expect(
          isTlsCertificateError(const HandshakeException(
              'Handshake error', OSError('alert unknown ca'))),
          isTrue);
    });

    test('not a dropped connection or a missing network', () {
      expect(
          isTlsCertificateError(const HandshakeException(
              'Connection terminated during handshake')),
          isFalse);
      expect(
          isTlsCertificateError(DioException.connectionError(
              requestOptions: opts(),
              reason: 'Failed host lookup',
              error: const SocketException('Failed host lookup'))),
          isFalse);
      expect(
          isTlsCertificateError(DioException.connectionTimeout(
              requestOptions: opts(), timeout: const Duration(seconds: 5))),
          isFalse);
      expect(
          isTlsCertificateError(DioException.badResponse(
              statusCode: 502,
              requestOptions: opts(),
              response: Response(requestOptions: opts(), statusCode: 502))),
          isFalse);
      expect(isTlsCertificateError(null), isFalse);
    });
  });

  group('RelayTlsWatch', () {
    test('a relay request refused on the certificate is recorded', () async {
      final dio = Dio(BaseOptions(baseUrl: 'https://relay.example.com'));
      RelayTlsWatch.attach(dio);
      dio.httpClientAdapter = _Adapter((_) => _expired);

      await expectLater(
          dio.get('/api/system/status'), throwsA(isA<DioException>()));
      expect(RelayTlsWatch.failing.value, isTrue);
    });

    test('the next relay request that gets through clears it', () async {
      final dio = Dio(BaseOptions(baseUrl: 'https://relay.example.com'));
      RelayTlsWatch.attach(dio);
      final adapter = _Adapter((_) => _expired);
      dio.httpClientAdapter = adapter;
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));
      expect(RelayTlsWatch.failing.value, isTrue);

      adapter.answer = (_) => _json({'ok': true});
      await dio.get('/api/x');
      expect(RelayTlsWatch.failing.value, isFalse);
    });

    test('an HTTP error status still proves the handshake worked', () async {
      final dio = Dio(BaseOptions(baseUrl: 'https://relay.example.com'));
      RelayTlsWatch.attach(dio);
      final adapter = _Adapter((_) => _expired);
      dio.httpClientAdapter = adapter;
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));

      adapter.answer = (_) => _json({'error': 'node offline'}, 502);
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));
      expect(RelayTlsWatch.failing.value, isFalse);
    });

    test('a network failure leaves the state alone', () async {
      final dio = Dio(BaseOptions(baseUrl: 'https://relay.example.com'));
      RelayTlsWatch.attach(dio);
      final adapter = _Adapter((_) => _expired);
      dio.httpClientAdapter = adapter;
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));

      adapter.answer = (_) => const SocketException('Network is unreachable');
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));
      expect(RelayTlsWatch.failing.value, isTrue);
    });

    test('LAN and P2P requests are not relay requests', () async {
      final dio = Dio(BaseOptions(baseUrl: 'http://192.168.1.20:18081'));
      RelayTlsWatch.attach(dio);
      dio.httpClientAdapter = _Adapter((_) => _expired);
      await expectLater(dio.get('/api/x'), throwsA(isA<DioException>()));
      expect(RelayTlsWatch.failing.value, isFalse);
    });

    test("the phone's node and upload clients carry the watch", () async {
      final api = ApiService('https://relay.example.com');
      api.dio.httpClientAdapter = _Adapter((_) => _expired);
      expect(await api.ping(), isFalse);
      expect(RelayTlsWatch.failing.value, isTrue);

      for (final dio in [
        BackupService('https://relay.example.com', deviceId: 'd').uploadDio,
        buildRelayUploadDio('https://relay.example.com', 'd'),
      ]) {
        RelayTlsWatch.resetForTest();
        dio.httpClientAdapter = _Adapter((_) => _expired);
        await expectLater(dio.get('/api/photos/backed-up-assets'),
            throwsA(isA<DioException>()));
        expect(RelayTlsWatch.failing.value, isTrue);
      }
    });
  });

  group('ApiService.pingStatus', () {
    test('hands back the status the node answered with', () async {
      final api = ApiService('http://192.168.1.20:18081');
      api.dio.httpClientAdapter = _Adapter((_) => _json({
            'photo_count': 1,
            'relay_cert': {'level': 'bad'},
          }));
      final status = await api.pingStatus();
      expect(status?['relay_cert'], {'level': 'bad'});
      expect(await api.ping(), isTrue);
    });

    test('is null when the node cannot be reached', () async {
      final api = ApiService('http://192.168.1.20:18081');
      api.dio.httpClientAdapter =
          _Adapter((_) => const SocketException('No route to host'));
      expect(await api.pingStatus(), isNull);
      expect(await api.ping(), isFalse);
    });
  });

  testWidgets('RelayCertBanner shows its warning', (tester) async {
    await tester.pumpWidget(const MaterialApp(
      home: Scaffold(
        body: RelayCertBanner(text: '中转服务器证书已失效，手机不在家时无法备份。'),
      ),
    ));
    expect(find.text('中转服务器证书已失效，手机不在家时无法备份。'), findsOneWidget);
    expect(find.byIcon(Icons.warning_amber_rounded), findsOneWidget);
  });

  testWidgets('RelayCertBanner is solid, so photos never show through',
      (tester) async {
    await tester.pumpWidget(const MaterialApp(
      home: Scaffold(body: RelayCertBanner(text: relayCertBadText)),
    ));
    final box = tester
        .widget<Container>(find.descendant(
            of: find.byType(RelayCertBanner), matching: find.byType(Container)))
        .decoration as BoxDecoration;
    expect(box.color?.a, 1.0);
    // And on white it looks as it always did.
    expect(box.color,
        Color.alphaBlend(Colors.orange.withValues(alpha: 0.10), Colors.white));
  });
}
