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
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';
import 'package:shared_preferences/shared_preferences.dart';

// 移动硬盘状态提醒, end to end on the phone: what a node says about its data
// drive in /api/system/status reaches HomeScreen's banner.

/// Storage nodes on a real loopback socket, as in
/// home_relay_cert_wiring_test.dart: every HttpClient dials the loopback
/// server whatever host the URL names, and each node is told apart by its
/// Host header.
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
Future<void> _settle(WidgetTester tester, bool Function() until) async {
  Future<void> turn() async {
    await tester
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 10)));
    await tester.pump(const Duration(milliseconds: 10));
  }

  for (var i = 0; i < 300 && !until(); i++) {
    await turn();
  }
  for (var i = 0; i < 10; i++) {
    await turn();
  }
}

Map<String, dynamic> _status({String? storage, Map<String, dynamic>? cert}) => {
      'photo_count': 0,
      if (cert != null) 'relay_cert': cert,
      if (storage != null)
        'storage': {'state': storage, 'free_bytes': 1438110711808},
    };

final _readOnlyText = phoneStorageWarning('read_only')!;

/// Every phone text of contract 1.6.
final _allPhoneTexts = [
  for (final s in ['read_only', 'unwritable', 'missing', 'full', 'low_space'])
    phoneStorageWarning(s)!,
];

Future<void> _pumpHome(WidgetTester tester) async {
  await tester.binding.setSurfaceSize(const Size(375, 812));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester.pumpWidget(const MaterialApp(home: HomeScreen()));
}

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
    NodeStorageWatch.resetForTest();
  });
  tearDown(NodeStorageWatch.resetForTest);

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

  testWidgets("a read-only drive shows on an empty library", (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] = _status(storage: 'read_only');

    await _pumpHome(tester);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

    expect(find.text('相册是空的'), findsOneWidget);
    expect(find.text(_readOnlyText), findsOneWidget);
    expect(NodeStorageWatch.state.value, 'read_only');
    await _unmount(tester);
  });

  testWidgets('and on the photo permission screen', (tester) async {
    _permission = PermissionState.denied;
    await startNodes(tester);
    nodes.status['node-a.test'] = _status(storage: 'read_only');

    await _pumpHome(tester);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

    expect(find.text('需要相册访问权限'), findsOneWidget);
    expect(find.text(_readOnlyText), findsOneWidget);
    await _unmount(tester);
  });

  testWidgets('no drive text when the node says the drive is fine',
      (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] = _status(storage: 'ok');

    await _pumpHome(tester);
    await _settle(tester, () => nodes.asked('node-a.test'));

    expect(nodes.asked('node-a.test'), isTrue);
    expect(find.text('相册是空的'), findsOneWidget);
    for (final text in _allPhoneTexts) {
      expect(find.text(text), findsNothing, reason: text);
    }
    expect(find.byType(RelayCertBanner), findsNothing);
    expect(NodeStorageWatch.state.value, 'ok');
    await _unmount(tester);
  });

  testWidgets('a blocking drive comes before a bad relay certificate',
      (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] = _status(
      storage: 'read_only',
      cert: {'level': 'bad', 'days_left': -2, 'error': 'expired'},
    );

    await _pumpHome(tester);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

    expect(find.text(_readOnlyText), findsOneWidget);
    expect(find.text(relayCertBadText), findsNothing);
    expect(find.byType(RelayCertBanner), findsOneWidget);
    await _unmount(tester);
  });

  group('with backup on', () {
    // A start shows at the node as the run's first request.
    bool started() =>
        nodes.seen.contains('node-a.test /api/photos/backed-up-assets');

    setUp(() {
      SharedPreferences.setMockInitialValues({
        'server_url': 'http://node-a.test:18081',
        'backup_enabled': true,
      });
      // The heartbeat, which re-reads the status, needs a device id.
      FlutterSecureStorage.setMockInitialValues({'device_id': 'dev-1'});
    });

    /// One heartbeat minute, and what it set off.
    Future<void> nextMinute(WidgetTester tester, bool Function() until) async {
      await tester.pump(const Duration(seconds: 60));
      await _settle(tester, until);
    }

    testWidgets(
        'backup waits while the drive blocks, and starts once it is '
        'fine', (tester) async {
      await startNodes(tester);
      nodes.status['node-a.test'] = _status(storage: 'read_only');

      await _pumpHome(tester);
      await _settle(
          tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);
      expect(find.text(_readOnlyText), findsOneWidget);
      expect(started(), isFalse, reason: 'no run while the drive is read-only');

      nodes.status['node-a.test'] = _status(storage: 'ok');
      await nextMinute(tester, started);

      expect(started(), isTrue);
      expect(find.text(_readOnlyText), findsNothing);
      expect(NodeStorageWatch.state.value, 'ok');
      await _unmount(tester);
    });

    testWidgets('one missed status answer does not end the re-check',
        (tester) async {
      await startNodes(tester);
      nodes.status['node-a.test'] = _status(storage: 'read_only');

      await _pumpHome(tester);
      await _settle(
          tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);

      // The node is away for a minute (the Mac restarting, say): the phone
      // keeps the node's last word.
      nodes.status.remove('node-a.test');
      final before = nodes.seen.length;
      await nextMinute(tester, () => nodes.seen.length > before + 1);
      expect(find.text(_readOnlyText), findsOneWidget);

      nodes.status['node-a.test'] = _status(storage: 'ok');
      await nextMinute(tester, started);

      expect(find.text(_readOnlyText), findsNothing);
      expect(started(), isTrue);
      await _unmount(tester);
    });
  });

  testWidgets("a switch to another node drops the previous node's drive",
      (tester) async {
    await startNodes(tester);
    nodes.status['node-a.test'] = _status(storage: 'read_only');

    await _pumpHome(tester);
    await _settle(
        tester, () => find.byType(RelayCertBanner).evaluate().isNotEmpty);
    expect(find.text(_readOnlyText), findsOneWidget);

    // node-b cannot be reached yet: nothing is known about its drive.
    await ConnectionService().saveSelectedServer(
      instanceId: 'node-b',
      serverIP: 'node-b.test',
      servicePort: 18081,
    );
    await _settle(tester, () => nodes.asked('node-b.test'));

    expect(nodes.asked('node-b.test'), isTrue);
    expect(NodeStorageWatch.state.value, isNull,
        reason: "node-a's drive is not node-b's");
    expect(find.text(_readOnlyText), findsNothing);
    expect(find.byType(RelayCertBanner), findsNothing);
    await _unmount(tester);
  });
}
