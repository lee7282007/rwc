// Screenshots of the phone app, to check its look against the boards
// (PhoneMain, PhoneBackingUp, PhoneOffline, PhoneAudio, PhoneMe) without a
// phone. Skipped
// unless PB_SHOTS names a directory:
//
//   PB_SHOTS=/some/dir flutter test test/phone_screens_test.dart
//
// Each shot is <dir>/<name>.png, a 390×844 iPhone at 2x. The real MainScreen
// runs against a fake photo library (the photo_manager channel), a fake node
// on a loopback socket, and a stand-in backup service that uploads nothing.
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/screens/home_screen.dart';
import 'package:rwc_app/screens/login_screen.dart';
import 'package:rwc_app/screens/main_screen.dart';
import 'package:rwc_app/services/app_logger.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:rwc_app/theme/pb_theme.dart';
import 'package:shared_preferences/shared_preferences.dart';

final String? _shotsDir = Platform.environment['PB_SHOTS'];
final bool _enabled = _shotsDir != null && Directory(_shotsDir!).existsSync();

const Size _phone = Size(390, 844);
const double _dpr = 3;

/// Real system fonts under the families the phone theme asks for, so text is
/// not drawn as boxes. The first file that exists wins.
const Map<String, List<String>> _fonts = {
  // Chinese: the theme's fallback family.
  'PingFang SC': [
    '/System/Library/Fonts/Hiragino Sans GB.ttc',
    '/System/Library/Fonts/STHeiti Medium.ttc',
    '/System/Library/Fonts/Supplemental/Songti.ttc',
  ],
  // The families Material's iOS typography uses.
  'CupertinoSystemText': ['/System/Library/Fonts/SFNS.ttf'],
  'CupertinoSystemDisplay': ['/System/Library/Fonts/SFNS.ttf'],
  PbFonts.mono: ['/System/Library/Fonts/Menlo.ttc'],
};

Future<void> _loadFonts() async {
  Future<ByteData> read(String path) async =>
      ByteData.sublistView(await File(path).readAsBytes());

  for (final MapEntry(key: family, value: paths) in _fonts.entries) {
    final path = paths.where((p) => File(p).existsSync()).firstOrNull;
    if (path == null) continue;
    await (FontLoader(family)..addFont(read(path))).load();
  }
  final flutterRoot = Platform.environment['FLUTTER_ROOT'];
  if (flutterRoot != null) {
    final icons = File('$flutterRoot/bin/cache/artifacts/material_fonts/'
        'MaterialIcons-Regular.otf');
    if (icons.existsSync()) {
      await (FontLoader('MaterialIcons')..addFont(read(icons.path))).load();
    }
  }
}

/// A made-up landscape, [seed] picking its colors, as a PNG.
Future<Uint8List> _landscapePng(int seed, int size) async {
  const skies = [
    [Color(0xFF2B5876), Color(0xFFF4A261)],
    [Color(0xFF1D3557), Color(0xFF8AB6D6)],
    [Color(0xFF3A1C71), Color(0xFFFFAF7B)],
    [Color(0xFF0F2027), Color(0xFF5FA8A0)],
    [Color(0xFF614385), Color(0xFFE8C1A0)],
    [Color(0xFF134E5E), Color(0xFFB5D99C)],
    [Color(0xFF355C7D), Color(0xFFF8B195)],
    [Color(0xFF232526), Color(0xFF9DA3A8)],
  ];
  const grounds = [
    Color(0xFF1B3A2F),
    Color(0xFF3B2F2F),
    Color(0xFF22313F),
    Color(0xFF2E3B1F),
    Color(0xFF402A1E),
  ];
  final s = size.toDouble();
  final sky = skies[seed % skies.length];
  final ground = grounds[(seed * 7) % grounds.length];
  final recorder = ui.PictureRecorder();
  final canvas = Canvas(recorder);
  canvas.drawRect(
    Rect.fromLTWH(0, 0, s, s),
    Paint()..shader = ui.Gradient.linear(Offset.zero, Offset(0, s), sky),
  );
  canvas.drawCircle(
    Offset(s * (0.2 + (seed * 37 % 60) / 100), s * 0.38),
    s * 0.09,
    Paint()
      ..color = const Color(0xFFFFE8B0).withValues(alpha: 0.85)
      ..maskFilter = const MaskFilter.blur(BlurStyle.normal, 4),
  );
  for (var layer = 0; layer < 2; layer++) {
    final base = s * (0.6 + layer * 0.12);
    final path = Path()..moveTo(0, base);
    for (var x = 0.0; x <= s; x += s / 8) {
      final bump = ((seed + layer * 3 + x / s * 9).floor() % 4) * s * 0.035;
      path.lineTo(x, base - bump);
    }
    path
      ..lineTo(s, s)
      ..lineTo(0, s)
      ..close();
    canvas.drawPath(
      path,
      Paint()..color = Color.lerp(sky.last, ground, layer == 0 ? 0.55 : 1)!,
    );
  }
  final image = await recorder.endRecording().toImage(size, size);
  final png = await image.toByteData(format: ui.ImageByteFormat.png);
  image.dispose();
  return png!.buffer.asUint8List();
}

/// One photo on the phone: [daysAgo] days back, [video] seconds long when it
/// is a video.
class _Asset {
  _Asset(this.n, this.daysAgo, {this.video});

  final int n;
  final int daysAgo;
  final int? video;

  String get id => 'a$n';
  String get title => 'IMG_${4800 + n}.${video != null ? 'MOV' : 'HEIC'}';

  DateTime get takenAt {
    final now = DateTime.now();
    return DateTime(now.year, now.month, now.day - daysAgo, 9)
        .subtract(Duration(minutes: n * 7));
  }

  Map<String, dynamic> toMap() => {
        'id': id,
        'type': video != null ? 2 : 1,
        'width': 4032,
        'height': 3024,
        'duration': video ?? 0,
        'createDt': takenAt.millisecondsSinceEpoch ~/ 1000,
        'modifiedDt': takenAt.millisecondsSinceEpoch ~/ 1000,
        'title': title,
      };

  /// The node's record of it, once backed up.
  Map<String, dynamic> toServer() => {
        'id': 's$n',
        'filename': title,
        'mime_type': video != null ? 'video/quicktime' : 'image/heic',
        'size': 2400 * 1024,
        'width': 4032,
        'height': 3024,
        'taken_at': takenAt.toUtc().toIso8601String(),
        'created_at': takenAt.toUtc().toIso8601String(),
        'checksum': 'c$n',
        'has_thumb': true,
        'client_asset_id': id,
      };
}

/// Today, two days ago and four days ago, eight each, newest first.
final List<_Asset> _assets = [
  for (var i = 0; i < 8; i++) _Asset(i, 0, video: i == 4 ? 12 : null),
  for (var i = 8; i < 16; i++)
    _Asset(i, 2, video: i == 10 ? 41 : (i == 11 ? 27 : null)),
  for (var i = 16; i < 24; i++) _Asset(i, 4),
];

/// A burst only the node keeps (stored before the phone collapsed bursts).
Map<String, dynamic> _remoteBurst(String id, int daysAgo, int count) {
  final now = DateTime.now();
  final at = DateTime(now.year, now.month, now.day - daysAgo, 7, 30).toUtc();
  return {
    'id': id,
    'filename': 'IMG_$id.HEIC',
    'mime_type': 'image/heic',
    'size': 2100 * 1024,
    'width': 4032,
    'height': 3024,
    'taken_at': at.toIso8601String(),
    'created_at': at.toIso8601String(),
    'checksum': id,
    'has_thumb': true,
    'burst_rep_id': id,
    'burst_count': count,
  };
}

final Map<String, Uint8List> _pngs = {};

Uint8List _png(String id) {
  final seed = int.tryParse(id.replaceAll(RegExp(r'\D'), '')) ?? 0;
  return _pngs['$seed']!;
}

const _photoChannel = MethodChannel('com.fluttercandies/photo_manager');

/// The phone's photo library: [_assets] in one 最近项目 album.
void _mockPhotoLibrary() {
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(_photoChannel, (call) async {
    final args = call.arguments is Map ? call.arguments as Map : const {};
    switch (call.method) {
      case 'requestPermissionExtend':
        return PermissionState.authorized.index;
      case 'getAssetPathList':
        return <String, dynamic>{
          'data': [
            {
              'id': 'recents',
              'name': '最近项目',
              'assetCount': _assets.length,
              'isAll': true,
              'albumType': 1,
            },
          ],
        };
      case 'getAssetCountFromPath':
        return _assets.length;
      case 'getAssetListRange':
        final start = args['start'] as int;
        final end = (args['end'] as int).clamp(0, _assets.length);
        return <String, dynamic>{
          'data': [for (final a in _assets.sublist(start, end)) a.toMap()],
        };
      case 'getThumb':
        return _png(args['id'] as String);
    }
    return null;
  });
}

/// A storage node on a loopback socket, installed as HttpOverrides so every
/// host the screen dials (node, registry) lands here.
class _Node extends HttpOverrides {
  late final HttpServer _server;

  /// Whether /api/system/status answers; offline, it is a 503 as from the
  /// relay.
  bool online = true;

  /// What /api/photos lists.
  List<Map<String, dynamic>> photos = [];

  /// What the registry's /api/nodes lists (the 我的 tab).
  List<Map<String, dynamic>> registryNodes = [];

  Future<void> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    _server.listen((req) async {
      final res = req.response..persistentConnection = false;
      final path = req.uri.path;
      if (path == '/api/system/status') {
        await req.drain<void>();
        if (online) {
          res.headers.contentType = ContentType.json;
          res.write(jsonEncode({'photo_count': photos.length}));
        } else {
          res.statusCode = 503;
        }
      } else if (path == '/api/heartbeat') {
        await req.drain<void>();
        res.headers.contentType = ContentType.json;
        res.write('{}');
      } else if (path == '/api/nodes') {
        await req.drain<void>();
        res.headers.contentType = ContentType.json;
        res.write(jsonEncode({'nodes': registryNodes}));
      } else if (path == '/api/photos' && online) {
        await req.drain<void>();
        final first = !req.uri.queryParameters.containsKey('before');
        res.headers.contentType = ContentType.json;
        res.write(jsonEncode({
          'photos': first ? photos : const [],
          'total': photos.length,
        }));
      } else if (path == '/api/photos/thumbs' && online) {
        final body = jsonDecode(await utf8.decodeStream(req)) as Map;
        final out = BytesBuilder()
          ..add(ascii.encode('PBTB'))
          ..addByte(1);
        for (final id in (body['ids'] as List).cast<String>()) {
          final idBytes = utf8.encode(id);
          final data = _png(id);
          out
            ..add((ByteData(2)..setUint16(0, idBytes.length))
                .buffer
                .asUint8List())
            ..add(idBytes)
            ..add((ByteData(4)..setUint32(0, data.length)).buffer.asUint8List())
            ..add(data);
        }
        res.add(out.toBytes());
      } else {
        await req.drain<void>();
        res.statusCode = 404;
      }
      await res.close();
    });
  }

  Future<void> stop() => _server.close(force: true);

  @override
  HttpClient createHttpClient(SecurityContext? context) =>
      super.createHttpClient(context)
        ..findProxy = ((_) => 'DIRECT')
        ..connectionFactory = (uri, proxyHost, proxyPort) =>
            Socket.startConnect(InternetAddress.loopbackIPv4, _server.port);
}

/// The backup service, standing still in whatever state the shot needs.
class _StillBackup extends BackupService {
  _StillBackup(
    super.serverUrl, {
    super.deviceId,
    required this.running,
    required this.backedUp,
    this.currentId,
    this.inFlightIds = const {},
  });

  final bool running;
  final Set<String> backedUp;
  final String? currentId;
  final Set<String> inFlightIds;

  @override
  bool get isBackingUp => running;

  @override
  int get backedUpLibraryCount =>
      allAssets.where((a) => backedUp.contains(a.id)).length;

  @override
  bool isBackedUp(String assetId) => backedUp.contains(assetId);

  @override
  bool isInFlight(String id) => inFlightIds.contains(id);

  @override
  AssetEntity? get currentAsset =>
      allAssets.where((a) => a.id == currentId).firstOrNull;

  @override
  Future<void> startBackup() async {
    uploadProgress.value = 0.62;
  }

  @override
  void stopBackup() {}

  @override
  Future<void> loadBackedUpIds() async {}
}

/// Lets the real sockets and the fake clock take turns until the images are
/// in. The fake clock moves too: the HTTP stack waits on short timers.
Future<void> _settle(WidgetTester t, {int turns = 120}) async {
  for (var i = 0; i < turns; i++) {
    await t
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 10)));
    await t.pump(const Duration(milliseconds: 20));
  }
}

/// Pumps [home] (the phone app's MainScreen) at 390×844 in the phone theme, lets it
/// load, and writes it to `<PB_SHOTS>/<name>.png`.
Future<void> _shot(WidgetTester t, String name,
    {Widget home = const MainScreen(),
    Future<void> Function(WidgetTester t)? then}) async {
  t.view.physicalSize = _phone * _dpr;
  t.view.devicePixelRatio = _dpr;
  t.view.padding = const FakeViewPadding(top: 47 * _dpr, bottom: 34 * _dpr);
  t.view.viewPadding = const FakeViewPadding(top: 47 * _dpr, bottom: 34 * _dpr);
  addTearDown(t.view.reset);

  final boundary = GlobalKey();
  await t.pumpWidget(RepaintBoundary(
    key: boundary,
    child: MaterialApp(
      debugShowCheckedModeBanner: false,
      theme: pbPhoneTheme(),
      home: home,
    ),
  ));
  await _settle(t);
  if (then != null) {
    await then(t);
    await _settle(t, turns: 40);
  }

  await t.runAsync(() async {
    final render =
        boundary.currentContext!.findRenderObject()! as RenderRepaintBoundary;
    final image = await render.toImage(pixelRatio: 2);
    final png = await image.toByteData(format: ui.ImageByteFormat.png);
    image.dispose();
    await File('$_shotsDir/$name.png').writeAsBytes(png!.buffer.asUint8List());
  });

  // Take the screen down so its timers stop, and let what it started finish.
  await t.pumpWidget(const SizedBox());
  await _settle(t, turns: 10);
  await t.pump(const Duration(minutes: 1));
}

const Map<String, Object> _basePrefs = {
  'server_url': 'http://node-a.test:18081',
  'backup_enabled': true,
};

/// Signed in, with the home node picked through the relay, as on a phone
/// away from home.
const Map<String, Object> _mePrefs = {
  'auth_access_token': 'token',
  'node_id': 'phone-1',
  'paired_server_ip': 'registry.example.com',
  'paired_server_port': 443,
};

/// The registry's nodes: the Mac at home, last seen a minute ago (or two
/// hours ago when offline), and this phone.
List<Map<String, dynamic>> _registryNodes({required bool macOnline}) {
  final now = DateTime.now().toUtc();
  return [
    {
      'node_id': 'mac-1',
      'node_name': 'home-mac-mini.local',
      'node_type': 'server',
      'platform': 'darwin',
      'node_address': 'registry.example.com',
      'service_port': 443,
      'backup_enabled': true,
      'last_seen': now
          .subtract(
              macOnline ? const Duration(minutes: 1) : const Duration(hours: 2))
          .toIso8601String(),
    },
    {
      'node_id': 'phone-1',
      'node_name': 'iPhone',
      'node_type': 'phone',
      'platform': 'ios',
      'node_address': '',
      'last_seen': now.toIso8601String(),
    },
  ];
}

/// Three recordings on the phone: two stored on the node, one whose upload
/// failed.
List<Map<String, dynamic>> _recordings() {
  final now = DateTime.now().toUtc();
  Map<String, dynamic> rec(
          String id, String title, Duration ago, int ms, String status,
          {bool recovered = false}) =>
      {
        'id': id,
        'filename': '$id.m4a',
        'path': '/nonexistent/$id.m4a',
        'durationMs': ms,
        'createdAt': now.subtract(ago).toIso8601String(),
        'status': status,
        'checksum': 'c$id',
        'title': title,
        'segments': <String>[],
        'tzOffsetMin': 480,
        'recovered': recovered,
        if (status == 'uploaded') 'remoteId': 'r$id',
      };
  return [
    rec('m1', '周会', const Duration(hours: 3), 47 * 60000 + 12000, 'uploaded'),
    rec('m2', '客户沟通', const Duration(days: 1, hours: 2), 18 * 60000 + 5000,
        'failed'),
    rec('m3', '测试', const Duration(days: 17), 18000, 'uploaded',
        recovered: true),
  ];
}

const _backgroundChannel = MethodChannel('renwocun/background_upload');

/// Answers the version query the 我的 tab makes; everything else on the
/// channel stays unanswered, as without the mock.
void _mockAppVersion() {
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(_backgroundChannel, (call) async {
    if (call.method == 'appVersion') {
      return <String, dynamic>{'version': '0.2.1', 'build': '84'};
    }
    throw MissingPluginException();
  });
}

void _unmockAppVersion() {
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(_backgroundChannel, null);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  final node = _Node();
  HttpOverrides? previous;

  setUpAll(() async {
    if (!_enabled) return;
    await _loadFonts();
    for (var seed = 0; seed < 40; seed++) {
      _pngs['$seed'] = await _landscapePng(seed, 256);
    }
    _pngs['900'] = await _landscapePng(9, 256);
    _pngs['901'] = await _landscapePng(13, 256);
    _mockPhotoLibrary();
    // The 音频 tab sits in the same IndexedStack and opens a recorder; no
    // recorder here, and nothing it answers matters to these shots.
    for (final name in [
      'com.llfbandit.record/messages',
      'plugins.flutter.io/path_provider',
    ]) {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(MethodChannel(name), (_) async => null);
    }
    await node.start();
    previous = HttpOverrides.current;
    HttpOverrides.global = node;
  });

  tearDownAll(() async {
    if (!_enabled) return;
    HttpOverrides.global = previous;
    await node.stop();
  });

  setUp(() {
    SharedPreferences.setMockInitialValues(_basePrefs);
    FlutterSecureStorage.setMockInitialValues({});
    RelayTlsWatch.resetForTest();
    NodeStorageWatch.reset();
  });

  tearDown(() => HomeScreen.debugBackupServiceFactory = null);

  final iOS = TargetPlatformVariant.only(TargetPlatform.iOS);
  final skip = _enabled ? false : 'set PB_SHOTS to a directory to take shots';
  final bursts = [_remoteBurst('r900', 0, 3), _remoteBurst('r901', 2, 4)];

  group('phone screenshots', skip: skip, () {
    testWidgets('图片, all backed up', variant: iOS, (t) async {
      node
        ..online = true
        ..photos = [for (final a in _assets) a.toServer(), ...bursts];
      HomeScreen.debugBackupServiceFactory = (url, {deviceId}) => _StillBackup(
            url,
            deviceId: deviceId,
            running: false,
            backedUp: {for (final a in _assets) a.id},
          );
      await _shot(t, 'phone_main');
    });

    testWidgets('图片, backing up', variant: iOS, (t) async {
      // Today's eight are still on the phone only; the rest are stored.
      final stored = _assets.where((a) => a.daysAgo > 0);
      node
        ..online = true
        ..photos = [for (final a in stored) a.toServer(), ...bursts];
      HomeScreen.debugBackupServiceFactory = (url, {deviceId}) => _StillBackup(
            url,
            deviceId: deviceId,
            running: true,
            backedUp: {for (final a in stored) a.id},
            currentId: 'a4',
            inFlightIds: {'a3'},
          );
      await _shot(t, 'phone_backing_up');
    });

    void allBackedUp() {
      node
        ..online = true
        ..photos = [for (final a in _assets) a.toServer(), ...bursts];
      HomeScreen.debugBackupServiceFactory = (url, {deviceId}) => _StillBackup(
            url,
            deviceId: deviceId,
            running: false,
            backedUp: {for (final a in _assets) a.id},
          );
    }

    testWidgets('图片, searching', variant: iOS, (t) async {
      allBackedUp();
      await _shot(t, 'phone_search', then: (t) async {
        await t.tap(find.bySemanticsLabel('搜索'));
      });
    });

    testWidgets('图片, selecting', variant: iOS, (t) async {
      allBackedUp();
      await _shot(t, 'phone_select', then: (t) async {
        await t.tap(find.bySemanticsLabel('选择'));
        await t.pump();
        await t.tap(find.byType(Image).at(1));
        await t.tap(find.byType(Image).at(2));
      });
    });

    testWidgets('本机相册', variant: iOS, (t) async {
      allBackedUp();
      await _shot(t, 'phone_collections', then: (t) async {
        await t.tap(find.bySemanticsLabel('本机相册'));
      });
    });

    testWidgets('排序', variant: iOS, (t) async {
      allBackedUp();
      await _shot(t, 'phone_sort', then: (t) async {
        await t.tap(find.bySemanticsLabel('排序'));
      });
    });

    testWidgets('看图', variant: iOS, (t) async {
      allBackedUp();
      await _shot(t, 'phone_viewer', then: (t) async {
        await t.tap(find.byType(Image).at(2));
        await t.pump(const Duration(milliseconds: 400));
        await t.tapAt(const Offset(195, 420));
      });
    });

    testWidgets('图片, node offline', variant: iOS, (t) async {
      node
        ..online = false
        ..photos = [];
      HomeScreen.debugBackupServiceFactory = (url, {deviceId}) => _StillBackup(
            url,
            deviceId: deviceId,
            running: false,
            backedUp: const {},
          );
      await _shot(t, 'phone_offline');
    });

    testWidgets('音频', variant: iOS, (t) async {
      allBackedUp();
      SharedPreferences.setMockInitialValues({
        ..._basePrefs,
        'recordings_meta': jsonEncode(_recordings()),
      });
      await _shot(t, 'phone_audio', then: (t) async {
        await t.tap(find.text('音频').last);
      });
    });

    Future<void> me(WidgetTester t, String name, {required bool online}) async {
      allBackedUp();
      node.registryNodes = _registryNodes(macOnline: online);
      SharedPreferences.setMockInitialValues({..._basePrefs, ..._mePrefs});
      _mockAppVersion();
      addTearDown(_unmockAppVersion);
      await _shot(t, name, then: (t) async {
        await t.tap(find.text('我的').last);
      });
    }

    testWidgets('我的', variant: iOS, (t) => me(t, 'phone_me', online: true));

    testWidgets('我的, scrolled', variant: iOS, (t) async {
      allBackedUp();
      node.registryNodes = _registryNodes(macOnline: true);
      SharedPreferences.setMockInitialValues({..._basePrefs, ..._mePrefs});
      await _shot(t, 'phone_me_scrolled', then: (t) async {
        await t.tap(find.text('我的').last);
        await _settle(t, turns: 40);
        await t.drag(
            find.byType(CustomScrollView).first, const Offset(0, -900));
      });
    });

    testWidgets(
        '我的, node offline',
        variant: iOS,
        (t) => me(t, 'phone_me_offline', online: false));

    testWidgets('登录', variant: iOS, (t) async {
      await _shot(t, 'phone_login', home: LoginScreen(onLoginSuccess: () {}));
    });

    testWidgets('登录, with an error', variant: iOS, (t) async {
      await _shot(t, 'phone_login_error',
          home: LoginScreen(onLoginSuccess: () {}), then: (t) async {
        await t.tap(find.text('登录').last);
      });
    });
    testWidgets('运行日志', variant: iOS, (t) async {
      allBackedUp();
      node.registryNodes = _registryNodes(macOnline: true);
      SharedPreferences.setMockInitialValues({..._basePrefs, ..._mePrefs});
      // The log keeps lines only once it has a directory.
      final dir = Directory.systemTemp.createTempSync('phone_logs');
      addTearDown(() => dir.deleteSync(recursive: true));
      await t.runAsync(() => AppLogger.instance.init(directory: dir));
      appLog('app', '启动 platform=ios');
      appLog('backup', '开始备份 8 项，节点 https://registry.example.com');
      appLog('upload', 'IMG_4803.HEIC 已上传 2.4 MB');
      appLog('upload', 'IMG_4804.MOV upload failed: connection reset, 稍后重试');
      appLog('backup', '本轮完成：7 项成功，1 项稍后重试');
      await _shot(t, 'phone_logs', then: (t) async {
        await t.tap(find.text('我的').last);
        await _settle(t, turns: 40);
        await t.tap(find.text('运行日志'));
      });
    });
  });
}
