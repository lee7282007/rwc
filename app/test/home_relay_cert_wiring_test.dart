import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/screens/home_screen.dart';
import 'package:rwc_app/services/connection_service.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';
import 'package:shared_preferences/shared_preferences.dart';

// 中转证书到期提醒, end to end on the phone: what a node says about the relay
// certificate in /api/system/status reaches HomeScreen's banner.

/// Storage nodes on a real loopback socket. Installed as HttpOverrides, it
/// gives every HttpClient a connectionFactory that dials the loopback server
/// whatever host the URL names, so the HomeScreen's own ApiService and Dio
/// are what is tested. Each node is told apart by its Host header.
class _Nodes extends HttpOverrides {
  late final HttpServer _server;

  /// What each node host answers GET /api/system/status with. A node host
  /// not here answers 503, as a node the relay cannot reach does; any other
  /// host (the registry) answers 404.
  final Map<String, Map<String, dynamic>> status = {};

  /// "host path" of every request, in order.
  final List<String> seen = [];

  Future<void> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    _server.listen((req) async {
      await req.drain<void>();
      final host = req.headers.host ?? '';
      seen.add('$host ${req.uri.path}');
      final body = req.uri.path == '/api/system/status' ? status[host] : null;
      final res = req.response..persistentConnection = false;
      if (body != null) {
        res
          ..statusCode = 200
          ..headers.contentType = ContentType.json
          ..write(jsonEncode(body));
      } else {
        res.statusCode = host.startsWith('node-') ? 503 : 404;
      }
      await res.close();
    });
  }

  Future<void> stop() => _server.close(force: true);

  bool asked(String host) => seen.contains('$host /api/system/status');

  @override
  HttpClient createHttpClient(SecurityContext? context) =>
      super.createHttpClient(context)
        // An https_proxy in the environment would otherwise get a CONNECT.
        ..findProxy = ((_) => 'DIRECT')
        ..connectionFactory = (uri, proxyHost, proxyPort) =>
            Socket.startConnect(InternetAddress.loopbackIPv4, _server.port);
}

const _photoChannel = MethodChannel('com.fluttercandies/photo_manager');

/// What the photo library grants; it holds no photos either way.
var _permission = PermissionState.authorized;

/// The photo library, left in place for the whole file: HomeScreen stops
/// listening to it when it goes, after a test's own teardown has run.
void _mockPhotoLibrary() {
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(_photoChannel, (call) async {
    switch (call.method) {
      case 'requestPermissionExtend':
        return _permission.index;
      case 'getAssetPathList':
        return <String, dynamic>{'data': <dynamic>[]};
    }
    return null;
  });
}

/// Lets the real sockets and the fake clock take turns until [until] holds.
/// The fake clock moves too: the HTTP stack waits on short timers of its own.
Future<void> _settle(WidgetTester tester, bool Function() until) async {
  Future<void> turn() async {
    await tester
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 10)));
    await tester.pump(const Duration(milliseconds: 10));
  }

  for (var i = 0; i < 300 && !until(); i++) {
    await turn();
  }
  // Whatever the answer set off, let it land.
  for (var i = 0; i < 10; i++) {
    await turn();
  }
}

Map<String, dynamic> _relayCert(Map<String, dynamic> cert) => {
      'photo_count': 0,
      'relay_cert': cert,
    };

/// HomeScreen on a phone whose saved node is node-a.test, answering through
/// [nodes].
Future<void> _pumpHome(WidgetTester tester, _Nodes nodes) async {
  await tester.binding.setSurfaceSize(const Size(375, 812));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester.pumpWidget(const MaterialApp(home: HomeScreen()));
}

/// Takes HomeScreen down so its timers stop, and lets what it had started
/// finish.
Future<void> _unmount(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox());
  await _settle(tester, () => true);
  await tester.pump(const Duration(minutes: 1));
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  _mockPhotoLibrary();

  late _Nodes nodes;
  late HttpOverrides? previous;

  setUp(() {
    SharedPreferences.setMockInitialValues({
      'server_url': 'http://node-a.test:18081',
    });
    FlutterSecureStorage.setMockInitialValues({});
    _permission = PermissionState.authorized;
    RelayTlsWatch.resetForTest();
  });

  Future<void> startNodes(WidgetTester tester) async {
    nodes = _Nodes();
    await tester.runAsync(nodes.start);
    previous = HttpOverrides.current;
    HttpOverrides.global = nodes;
    addTearDown(() async {
      HttpOverrides.global = previous;
      await tester.runAsync(nodes.stop);
    });
  }

  testWidgets("the node's warning shows on an empty library", (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] =
        _relayCert({'level': 'soon', 'days_left': 10});

    await _pumpHome(tester, nodes);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

    expect(find.text('相册是空的'), findsOneWidget);
    expect(find.text('中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。'), findsOneWidget);
    await _unmount(tester);
  });

  testWidgets('and on the photo permission screen', (tester) async {
    _permission = PermissionState.denied;
    await startNodes(tester);
    nodes.status['node-a.test'] =
        _relayCert({'level': 'bad', 'days_left': -2, 'error': 'expired'});

    await _pumpHome(tester, nodes);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

    expect(find.text('需要相册访问权限'), findsOneWidget);
    expect(find.text(relayCertBadText), findsOneWidget);
    await _unmount(tester);
  });

  testWidgets('no banner when the node says the certificate is fine',
      (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] = _relayCert({'level': 'ok', 'days_left': 80});

    await _pumpHome(tester, nodes);
    await _settle(tester, () => nodes.asked('node-a.test'));

    expect(nodes.asked('node-a.test'), isTrue);
    expect(find.text('相册是空的'), findsOneWidget);
    expect(find.byType(RelayCertBanner), findsNothing);
    await _unmount(tester);
  });

  testWidgets("a switch to another node drops the previous node's warning",
      (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] =
        _relayCert({'level': 'soon', 'days_left': 10});

    await _pumpHome(tester, nodes);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);
    expect(find.byType(RelayCertBanner), findsOneWidget);

    // node-b cannot be reached yet: nothing is known about what it sees.
    await ConnectionService().saveSelectedServer(
      instanceId: 'node-b',
      serverIP: 'node-b.test',
      servicePort: 18081,
    );
    await _settle(tester, () => nodes.asked('node-b.test'));

    expect(nodes.asked('node-b.test'), isTrue);
    expect(find.byType(RelayCertBanner), findsNothing,
        reason: "node-a's word on the certificate is not node-b's");
    await _unmount(tester);
  });
}
