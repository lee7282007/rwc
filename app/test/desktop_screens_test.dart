// Screenshots of the desktop app, to check its look without touching the
// running node. Skipped unless PB_SHOTS names a directory:
//
//   PB_SHOTS=/some/dir flutter test test/desktop_screens_test.dart
//
// Each shot is <dir>/<name>.png at 1440×900. To add a page, pump it inside
// [desktopShell] with the fakes its own tests use, and call [shot].
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/desktop_app.dart';
import 'package:rwc_app/desktop/login_launcher.dart';
import 'package:rwc_app/desktop/pages/albums_page.dart';
import 'package:rwc_app/desktop/pages/map_page.dart';
import 'package:rwc_app/desktop/pages/materials_page.dart';
import 'package:rwc_app/desktop/pages/people_page.dart';
import 'package:rwc_app/desktop/pages/photos_page.dart';
import 'package:rwc_app/desktop/pages/recordings_page.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/desktop/wechat_key_refresh.dart';
import 'package:rwc_app/desktop/wechat_plugin.dart';
import 'package:rwc_app/theme/pb_theme.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/materials/material_models.dart';
import 'package:rwc_app/models/node_recording.dart';
import 'package:rwc_app/models/person.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/models/shared_album.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';
// Already resolved as webview_flutter's own dependency; only the fake web
// view below needs it.
// ignore: depend_on_referenced_packages
import 'package:webview_flutter_platform_interface/webview_flutter_platform_interface.dart';

import 'home_zone_fixture.dart';

final String? _shotsDir = Platform.environment['PB_SHOTS'];
final bool _enabled = _shotsDir != null && Directory(_shotsDir!).existsSync();

const Size _window = Size(1440, 900);

/// Real system fonts under the families the theme asks for, so text is not
/// drawn as boxes. The first file that exists wins.
const Map<String, List<String>> _fonts = {
  // Chinese: the theme's fallback family.
  'PingFang SC': [
    '/System/Library/Fonts/Supplemental/Songti.ttc',
    '/System/Library/Fonts/STHeiti Medium.ttc',
    '/System/Library/Fonts/Hiragino Sans GB.ttc',
  ],
  // The macOS system font, the family Material's macOS typography uses.
  '.AppleSystemUIFont': [
    '/System/Library/Fonts/SFNS.ttf',
    '/System/Library/Fonts/Helvetica.ttc',
  ],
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

/// The desktop window around [page]: the real shell and sidebar, with the
/// sidebar's inputs given here.
Widget desktopShell({
  SidebarPage selected = SidebarPage.photos,
  Widget page = const SizedBox.expand(),
  bool serverRunning = true,
  String? userEmail = '138****8000',
  String? relayCertWarning,
  String? storageWarning,
  String? storageLabel,
  bool wechatKeysWarning = false,
}) {
  return DesktopShell(
    sidebar: (_, __) => Sidebar(
      selected: selected,
      onSelect: (_) {},
      serverRunning: serverRunning,
      userEmail: userEmail,
      onLoginTap: () {},
      hostName: 'Mac-mini.local',
      relayCertWarning: relayCertWarning,
      storageWarning: storageWarning,
      storageLabel: storageLabel,
      wechatKeysWarning: wechatKeysWarning,
    ),
    content: page,
  );
}

/// Pumps [child] at 1440×900 in the desktop theme, runs [then] (taps, waits
/// for images), and writes the window to `<PB_SHOTS>/<name>.png`.
Future<void> shot(WidgetTester t, String name, Widget child,
    {Future<void> Function(WidgetTester t)? then}) async {
  t.view.physicalSize = _window;
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);

  final boundary = GlobalKey();
  await t.pumpWidget(RepaintBoundary(
    key: boundary,
    child: MaterialApp(
      debugShowCheckedModeBanner: false,
      theme: pbDesktopTheme(),
      home: child,
    ),
  ));
  // Let images, futures and entrance animations land.
  await t
      .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
  await t.pump(const Duration(milliseconds: 500));
  await t.pump(const Duration(milliseconds: 500));
  if (then != null) await then(t);

  await t.runAsync(() async {
    final render =
        boundary.currentContext!.findRenderObject()! as RenderRepaintBoundary;
    final image = await render.toImage(pixelRatio: 1);
    final png = await image.toByteData(format: ui.ImageByteFormat.png);
    image.dispose();
    await File('$_shotsDir/$name.png').writeAsBytes(png!.buffer.asUint8List());
  });
}

/// Lets real network and image decoding run until the images are in.
Future<void> settleImages(WidgetTester t) async {
  for (var i = 0; i < 20; i++) {
    await t
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 40)));
    await t.pump(const Duration(milliseconds: 50));
  }
}

/// A made-up landscape, [seed] picking its colors, as a PNG.
Future<Uint8List> _landscapePng(int seed, int width, int height) async {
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
  final w = width.toDouble(), h = height.toDouble();
  final sky = skies[seed % skies.length];
  final ground = grounds[(seed * 7) % grounds.length];
  final recorder = ui.PictureRecorder();
  final canvas = Canvas(recorder);
  canvas.drawRect(
    Rect.fromLTWH(0, 0, w, h),
    Paint()..shader = ui.Gradient.linear(Offset.zero, Offset(0, h), sky),
  );
  canvas.drawCircle(
    Offset(w * (0.2 + (seed * 37 % 60) / 100), h * 0.38),
    w * 0.09,
    Paint()
      ..color = const Color(0xFFFFE8B0).withValues(alpha: 0.85)
      ..maskFilter = const MaskFilter.blur(BlurStyle.normal, 4),
  );
  for (var layer = 0; layer < 2; layer++) {
    final base = h * (0.6 + layer * 0.12);
    final path = Path()..moveTo(0, base);
    for (var x = 0.0; x <= w; x += w / 8) {
      final bump = ((seed + layer * 3 + x / w * 9).floor() % 4) * h * 0.035;
      path.lineTo(x, base - bump);
    }
    path
      ..lineTo(w, h)
      ..lineTo(0, h)
      ..close();
    canvas.drawPath(
      path,
      Paint()..color = Color.lerp(sky.last, ground, layer == 0 ? 0.55 : 1)!,
    );
  }
  final image = await recorder.endRecording().toImage(width, height);
  final png = await image.toByteData(format: ui.ImageByteFormat.png);
  image.dispose();
  return png!.buffer.asUint8List();
}

/// A made-up face for the 人物 page, [seed] picking its colors, as a PNG:
/// a head and shoulders on a soft background.
Future<Uint8List> _facePng(int seed, int size) async {
  const backgrounds = [
    Color(0xFF8AB6D6),
    Color(0xFFE8C1A0),
    Color(0xFFB5D99C),
    Color(0xFFC3A6FF),
    Color(0xFFF8B195),
    Color(0xFF9DA3A8),
  ];
  const skins = [
    Color(0xFFF1C27D),
    Color(0xFFE0AC69),
    Color(0xFFFFDBAC),
    Color(0xFFC68642),
  ];
  const hairs = [
    Color(0xFF2B1B10),
    Color(0xFF3B3B3B),
    Color(0xFF5A3825),
    Color(0xFFBFBFBF),
  ];
  const shirts = [
    Color(0xFF355C7D),
    Color(0xFF6C5B7B),
    Color(0xFF2E7D6B),
    Color(0xFFB0413E),
    Color(0xFF3A3F58),
  ];
  final s = size.toDouble();
  final recorder = ui.PictureRecorder();
  final canvas = Canvas(recorder);
  canvas.drawRect(Rect.fromLTWH(0, 0, s, s),
      Paint()..color = backgrounds[seed % backgrounds.length]);
  canvas.drawOval(
    Rect.fromCenter(
        center: Offset(s / 2, s * 1.02), width: s * 0.9, height: s * 0.62),
    Paint()..color = shirts[(seed * 3) % shirts.length],
  );
  final skin = skins[(seed * 5) % skins.length];
  canvas.drawRect(
      Rect.fromCenter(
          center: Offset(s / 2, s * 0.68), width: s * 0.16, height: s * 0.16),
      Paint()..color = skin);
  canvas.drawOval(
    Rect.fromCenter(
        center: Offset(s / 2, s * 0.44), width: s * 0.40, height: s * 0.48),
    Paint()..color = skin,
  );
  canvas.drawArc(
    Rect.fromCenter(
        center: Offset(s / 2, s * 0.40), width: s * 0.44, height: s * 0.46),
    3.3,
    2.8,
    true,
    Paint()..color = hairs[(seed * 7) % hairs.length],
  );
  final image = await recorder.endRecording().toImage(size, size);
  final png = await image.toByteData(format: ui.ImageByteFormat.png);
  image.dispose();
  return png!.buffer.asUint8List();
}

/// A local stand-in for the node's media endpoints: every photo's thumb and
/// original is a made-up landscape.
class _MediaServer {
  late final HttpServer _server;
  final Map<String, Uint8List> _cache = {};

  String get url => 'http://127.0.0.1:${_server.port}';

  Future<void> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    _server.listen((req) async {
      // /api/photos/<id>/thumb/<size>, /api/photos/<id>/original, or a
      // face crop at /api/photos/f<face id>/face (see [_PeopleApi]).
      final parts = req.uri.pathSegments;
      final id = parts.length > 2 ? parts[2] : '';
      final original = parts.last == 'original';
      final seed = int.tryParse(id.replaceAll(RegExp(r'\D'), '')) ?? 0;
      final bytes = _cache[req.uri.path] ??= parts.last == 'face'
          ? await _facePng(seed, 240)
          : original
              ? await _landscapePng(seed, 1600, 1066)
              : await _landscapePng(seed, 360, 360);
      // No keep-alive: an idle client connection holds a timer, and the
      // test fails on timers left pending.
      req.response.persistentConnection = false;
      req.response.headers.contentType = ContentType('image', 'png');
      req.response.add(bytes);
      await req.response.close();
    });
  }

  Future<void> stop() => _server.close(force: true);
}

/// A node with a few days of photos, for the 图片 page.
class _PhotosApi extends ApiService {
  _PhotosApi(super.baseUrl, this.photos);

  final List<Photo> photos;

  @override
  Future<PhotoPage> getPhotoPage(
          {DateTime? before,
          String? beforeId,
          int limit = 50,
          String? scope,
          String? deviceId,
          bool viewAll = false,
          bool includeShared = false}) async =>
      PhotoPage(photos: before == null ? photos : const [], total: 2507);

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [
        {'id': 'd1', 'name': 'iPhone 15 Pro'},
        {'id': 'd2', 'name': 'iPad Air'},
      ];

  @override
  Future<Map<String, dynamic>> getConfig() async => {...shanghaiConfig};
}

/// Today, yesterday and three days ago, newest first: stills, videos, a
/// Live Photo and two bursts.
List<Photo> _fakePhotos() {
  final shanghai = DateTime.now().toUtc().add(const Duration(hours: 8));
  final photos = <Photo>[];
  var n = 0;
  void day(int daysAgo, int count,
      {Set<int> videos = const {},
      Set<int> live = const {},
      Map<int, int> bursts = const {}}) {
    for (var i = 0; i < count; i++) {
      final id = 'p${(n++).toString().padLeft(2, '0')}';
      final video = videos.contains(i);
      final takenAt =
          DateTime.utc(shanghai.year, shanghai.month, shanghai.day - daysAgo, 6)
              .subtract(Duration(minutes: i * 11));
      photos.add(Photo(
        id: id,
        filename: 'IMG_${4800 + n}.${video ? 'MOV' : 'HEIC'}',
        mimeType: video ? 'video/quicktime' : 'image/heic',
        size: video ? 48 * 1024 * 1024 : 2400 * 1024 + n * 7919,
        width: 4032,
        height: 3024,
        takenAt: takenAt,
        createdAt: takenAt.add(const Duration(minutes: 3)),
        checksum: id,
        hasThumb: true,
        deviceId: 'd1',
        livePhotoId: live.contains(i) ? '${id}m' : '',
        burstRepId: bursts.containsKey(i) ? id : '',
        burstCount: bursts[i] ?? 0,
      ));
    }
  }

  day(0, 8, videos: {4}, live: {6}, bursts: {3: 3});
  day(1, 8, videos: {2, 3}, bursts: {7: 4});
  day(3, 12, videos: {9}, live: {1});
  return photos;
}

/// A node with a few folders of materials, for the 素材 page.
class _MaterialsApi extends ApiService {
  _MaterialsApi(super.baseUrl);

  @override
  Future<({List<MaterialFolder> folders, bool scanning})>
      materialFolders() async => (
            folders: const [
              MaterialFolder('惯导', 0),
              MaterialFolder('惯导/参考视频/国内视频', 312, 41),
              MaterialFolder('惯导/参考视频/国外视频', 187),
              MaterialFolder('惯导/实拍/实训中心20260707', 64),
              MaterialFolder('惯导/掘进实验', 16988),
              MaterialFolder('片头音乐', 9),
            ],
            scanning: false,
          );

  @override
  Future<({List<MaterialItem> items, String root})> listMaterials({
    String folder = '',
    bool recursive = true,
    String kind = '',
    String query = '',
    bool trash = false,
    int limit = 200,
    int offset = 0,
  }) async =>
      (
        items: [
          for (var i = 1; i <= 30; i++)
            MaterialItem(
              id: i,
              folder: '惯导/参考视频/国内视频',
              name: i % 7 == 0 ? '解说声音 $i.weba' : '井下定向钻机现场施工全过程 $i.webm',
              kind: i % 7 == 0
                  ? materialAudio
                  : i % 3 == 0
                      ? materialImage
                      : materialVideo,
              size: 48 << 20,
              width: 1920,
              height: 1080,
              durationMs: i % 3 == 0 && i % 7 != 0 ? 0 : i * 47000,
              thumbStatus: i % 7 == 0 ? 'none' : 'ready',
            )
        ],
        root: '/nowhere',
      );
}

/// A node with a few albums, for the 相册 page; every album holds
/// [photos].
class _AlbumsApi extends ApiService {
  _AlbumsApi(super.baseUrl, this.photos);

  final List<Photo> photos;

  @override
  Future<List<SharedAlbum>> getAlbums() async {
    final at = DateTime.utc(2026, 9, 1);
    SharedAlbum album(String id, String name, String cover, int count) =>
        SharedAlbum(
          id: id,
          name: name,
          coverPhotoId: cover,
          createdBy: '',
          createdByName: '',
          createdAt: at,
          updatedAt: at,
          photoCount: count,
        );
    return [
      album('a1', '家人', 'p03', 312),
      album('a2', '旅行', 'p11', 186),
      album('a3', '宠物', 'p17', 94),
      album('a4', '毕业照', 'p22', 41),
      album('a5', '工作', '', 0),
    ];
  }

  @override
  Future<Map<String, dynamic>> getAlbumDetail(String id,
          {DateTime? before, String? beforeId, int limit = 50}) async =>
      {
        'photos': [
          for (final p in photos)
            {
              'id': p.id,
              'filename': p.filename,
              'mime_type': p.mimeType,
              'size': p.size,
              'width': p.width,
              'height': p.height,
              'taken_at': p.takenAt?.toIso8601String(),
              'created_at': p.createdAt.toIso8601String(),
              'checksum': p.checksum,
              'has_thumb': true,
            },
        ],
      };
}

Map<String, dynamic> _faceJson(int id) => {
      'face_id': id,
      'photo_id': 'p${id % 28}',
      'box': [0.4, 0.2, 0.12, 0.16],
    };

Map<String, dynamic> _personJson(String key, String name, int photos, int face,
        {bool me = false, bool named = true}) =>
    {
      'key': key,
      'name': name,
      'is_me': me,
      'named': named,
      'photo_count': photos,
      'face_count': photos + 12,
      'cover': _faceJson(face),
      'last_at': '2026-10-09T03:00:00Z',
    };

const _momKey = 'p-mom';

/// A node that has recognized a family, for the 人物 page. Face crops come
/// from the local media server, never from a node on this machine.
class _PeopleApi extends ApiService {
  _PeopleApi(super.baseUrl, this.media, this.photos);

  final String media;
  final List<Photo> photos;

  @override
  String faceCropUrl(FaceRef face, {int size = 160}) =>
      '$media/api/photos/f${face.faceId}/face';

  @override
  Future<Map<String, dynamic>> getConfig() async => {...shanghaiConfig};

  @override
  Future<PeopleOverview> peopleOverview() async => PeopleOverview.fromJson({
        'enabled': true,
        'ready': true,
        'progress': {'done': 19237, 'total': 19237},
        'unnamed_frequent': 2,
        'wechat_suggestion_people': 3,
        'wechat_suggestion_first': _momKey,
        'people': [
          _personJson('p-me', '', 4210, 1, me: true),
          _personJson(_momKey, '妈妈', 1284, 2),
          _personJson('p-dad', '爸爸', 976, 3),
          _personJson('p-gran', '奶奶', 402, 4),
          _personJson('p-sis', '姐姐', 388, 5),
          _personJson('p-friend', '小周', 157, 6),
          _personJson('g-12', '', 64, 7, named: false),
          _personJson('g-31', '', 37, 8, named: false),
          _personJson('p-colleague', '同事', 29, 9),
          _personJson('g-44', '', 18, 10, named: false),
        ],
        'others': [
          {'key': 'g-90', 'photo_count': 2, 'face_count': 2},
        ],
        'others_total': 233,
        'hidden': [
          {'key': 'p-h', 'name': '路人', 'hidden': true, 'named': true},
        ],
        'undo': {'summary': '起名：小周'},
      });

  @override
  Future<PersonDetail> personDetail(String key) async => PersonDetail.fromJson({
        ..._personJson(_momKey, '妈妈', 1284, 2),
        'aliases': ['老妈'],
        'faces': [for (var i = 0; i < 9; i++) _faceJson(2 + i * 7)],
        'face_total': 1391,
        'first_at': '2019-05-01T15:30:00Z',
        'links': [],
        'suggestions': [
          {'kind': 'phone_contact', 'ref': '31', 'name': '妈妈（手机）'},
        ],
        'wechat_suggestions': [
          {
            'kind': 'wechat',
            'ref': 'wxid_a',
            'name': '老妈',
            'name_kind': 'remark',
            'subtitle': '昵称：春天',
            'reasons': ['备注"老妈"和称呼"老妈"是同一个称呼', '有 3 张她的照片在你们的私聊里发过'],
          },
          {
            'kind': 'wechat',
            'ref': 'wxid_b',
            'name': '春天',
            'name_kind': 'nick',
            'reasons': ['她出现在照片里的 52 天中，有 31 天前后你们私聊过（平常只有 24% 的天）'],
          },
          {
            'kind': 'wechat',
            'ref': 'wxid_c',
            'name': '妈妈的小号',
            'name_kind': 'remark',
            'reasons': ['备注里有称呼"妈妈"'],
          },
        ],
        'wechat_same_name_more': 2,
      });

  @override
  Future<PhotoPage> personPhotos(String key,
          {DateTime? before, String? beforeId, int limit = 100}) async =>
      PhotoPage(photos: before == null ? photos : const [], total: 1284);
}

/// A node with a handful of places, for the 地图 page.
class _MapApi extends ApiService {
  _MapApi(super.baseUrl, this.photos);

  final List<Photo> photos;

  static Place _place(double lat, double lon, int count) => Place(
        latitude: lat,
        longitude: lon,
        count: count,
        coverPhotoId: '',
        minLatitude: lat - 0.2,
        maxLatitude: lat + 0.2,
        minLongitude: lon - 0.2,
        maxLongitude: lon + 0.2,
      );

  @override
  Future<PlacesResult> getPlaces({double cell = 0.05}) async => PlacesResult(
        places: [
          _place(31.2304, 121.4737, 4210),
          _place(30.2741, 120.1551, 1280),
          _place(39.9042, 116.4074, 812),
          _place(18.2528, 109.5119, 388),
          _place(22.5431, 114.0579, 236),
          _place(25.0389, 102.7183, 64),
        ],
        locatedTotal: 7010,
      );

  @override
  Future<List<Photo>> getPhotosInBounds({
    required double minLat,
    required double maxLat,
    required double minLon,
    required double maxLon,
    int limit = 200,
  }) async =>
      photos;
}

/// A web view that draws nothing: the test environment has no WKWebView.
/// It hands the page's JavaScript channel and navigation callbacks to the
/// test, so a shot can tap a place or fail the page load.
class _FakeWebViews extends WebViewPlatform {
  _FakeWebViewController? controller;
  _FakeNavigationDelegate? delegate;

  /// Whether `runJavaScript` fails, as before the page has loaded.
  bool failJs = false;

  @override
  PlatformWebViewController createPlatformWebViewController(
          PlatformWebViewControllerCreationParams params) =>
      controller = _FakeWebViewController(params, this);

  @override
  PlatformNavigationDelegate createPlatformNavigationDelegate(
          PlatformNavigationDelegateCreationParams params) =>
      delegate = _FakeNavigationDelegate(params);

  @override
  PlatformWebViewWidget createPlatformWebViewWidget(
          PlatformWebViewWidgetCreationParams params) =>
      _FakeWebViewWidget(params);
}

class _FakeWebViewController extends PlatformWebViewController {
  _FakeWebViewController(super.params, this.views) : super.implementation();

  final _FakeWebViews views;
  JavaScriptChannelParams? channel;

  @override
  Future<void> setJavaScriptMode(JavaScriptMode javaScriptMode) async {}

  @override
  Future<void> addJavaScriptChannel(
      JavaScriptChannelParams javaScriptChannelParams) async {
    channel = javaScriptChannelParams;
  }

  @override
  Future<void> setPlatformNavigationDelegate(
      PlatformNavigationDelegate handler) async {}

  @override
  Future<void> loadHtmlString(String html, {String? baseUrl}) async {}

  @override
  Future<void> runJavaScript(String javaScript) async {
    if (views.failJs) throw StateError('page not loaded');
  }
}

class _FakeNavigationDelegate extends PlatformNavigationDelegate {
  _FakeNavigationDelegate(super.params) : super.implementation();

  WebResourceErrorCallback? onError;

  @override
  Future<void> setOnPageFinished(PageEventCallback onPageFinished) async {}

  @override
  Future<void> setOnWebResourceError(
      WebResourceErrorCallback onWebResourceError) async {
    onError = onWebResourceError;
  }
}

class _FakeWebViewWidget extends PlatformWebViewWidget {
  _FakeWebViewWidget(super.params) : super.implementation();

  @override
  Widget build(BuildContext context) => const SizedBox.expand();
}

/// A node with a few recordings, for the 录音 page. Titles are made up.
class _RecordingsApi extends ApiService {
  _RecordingsApi(super.baseUrl);

  static const folder = '/Users/me/任我存/录音';

  @override
  Future<RecordingList> listRecordings() async {
    NodeRecording rec(String id, String title, DateTime at, int minutes,
            {int seconds = 0}) =>
        NodeRecording(
          id: id,
          title: title,
          relPath: '2026/$id.m4a',
          size: (minutes * 60 + seconds) * 16000,
          durationMs: (minutes * 60 + seconds) * 1000,
          recordedAt: at,
          tzOffsetMin: 480,
          deviceId: 'd1',
          path: '$folder/2026/$id.m4a',
        );
    return RecordingList(folder: folder, items: [
      rec('r1', '周一例会', DateTime.utc(2026, 10, 10, 1, 30), 42, seconds: 18),
      rec('r2', '项目讨论', DateTime.utc(2026, 10, 9, 6, 5), 27, seconds: 4),
      rec('r3', '读书分享', DateTime.utc(2026, 10, 7, 12, 40), 58, seconds: 51),
      rec('r4', '电话备忘', DateTime.utc(2026, 10, 5, 3, 12), 3, seconds: 9),
      rec('r5', '采访练习', DateTime.utc(2026, 9, 30, 8, 0), 15, seconds: 37),
      rec('r6', '语音笔记', DateTime.utc(2026, 9, 28, 14, 22), 1, seconds: 45),
    ]);
  }
}

/// A node with everything turned on, for the 设置 page. Paths, addresses
/// and counts are made up.
class _SettingsApi extends ApiService {
  _SettingsApi(super.baseUrl, {this.warn = false, this.badKeys = false});

  /// Whether the drive runs low and the relay certificate is about to
  /// expire.
  final bool warn;

  /// Whether WeChat was reinstalled and its keys need fetching again.
  final bool badKeys;

  static int _ago(Duration d) =>
      DateTime.now().subtract(d).millisecondsSinceEpoch ~/ 1000;

  static const _relay = {
    'running': true,
    'public_address': 'relay.example.com',
    'public_port': 4431,
  };

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        ...shanghaiConfig,
        'data_dir': '/Volumes/My Passport/rwc',
        'port': 18081,
        'mobile_backup_enabled': true,
        'remote_backup': _relay,
        'secondary_backup_dir': '/Volumes/Backup/rwc-mirror',
        'secondary_backup_enabled': true,
        'secondary_backup_mode': 'idle',
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': true,
        'face_recognition_enabled': true,
        'instance_id': 'a1b2c3d4e5f60718',
      };

  @override
  Future<Map<String, dynamic>> getStatus() async => {
        'disk_total': 4500 * 1024 * 1024 * 1024,
        'disk_used': 3200 * 1024 * 1024 * 1024,
        'disk_free': 1300 * 1024 * 1024 * 1024,
        'photo_count': 21834,
        'video_count': 1922,
        'thumb_queue': 0,
        'relay_cert': warn
            ? {'level': 'soon', 'days_left': 10}
            : {'level': 'ok', 'days_left': 86},
        if (warn) 'storage': {'state': 'low_space', 'free_bytes': 19864223744},
      };

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [
        {
          'id': 'd1',
          'name': 'iPhone 15 Pro',
          'platform': 'ios',
          'node_address': '192.168.1.20',
          'last_sync': DateTime.now()
              .subtract(const Duration(minutes: 3))
              .toIso8601String(),
        },
        {
          'id': 'd2',
          'name': 'iPad Air',
          'platform': 'ios',
          'last_sync': DateTime.now()
              .subtract(const Duration(days: 2))
              .toIso8601String(),
        },
      ];

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async => {
        'node_address': '192.168.1.20:18081',
        'connection_state': 'connected',
        'paired_devices': ['d1', 'd2'],
        'remote_backup': _relay,
      };

  @override
  Future<Map<String, dynamic>> importStatus() async => {
        'running': false,
        'total': 1240,
        'imported': 1196,
        'skipped': 44,
        'failed': 0,
      };

  @override
  Future<Map<String, dynamic>> libraryStatus() async => {
        'ready': true,
        'ocr': {'done': 21834, 'failed': 0, 'total': 21834},
        'places': {'done': 7010, 'failed': 0, 'total': 7010},
        'transcripts': {'done': 1840, 'failed': 0, 'total': 1922},
        'faces': {
          'enabled': true,
          'done': 21834,
          'failed': 0,
          'total': 21834,
          'faces': 30412,
          'people': 48,
        },
        'timeline': {
          'state': 'ready',
          'days': 4342,
          'trips': 27,
          'updated_at': _ago(const Duration(hours: 2)),
        },
        'snapshot_at': _ago(const Duration(hours: 5)),
        'waiting': const [],
      };

  @override
  Future<Map<String, dynamic>> wechatStatus() async => {
        'enabled': true,
        'last_run_at': _ago(const Duration(minutes: 12)),
        'errors': badKeys
            ? const [
                'contact/contact.db: wechat: bad key',
                'session/session.db: wechat: bad key',
                'message/message_0.db: wechat: bad key',
              ]
            : const [],
        'keys': badKeys
            ? {
                'state': 'bad',
                'since': _ago(const Duration(hours: 20)),
                'dbs_failing': 3
              }
            : {
                'state': 'ok',
                'since': _ago(const Duration(days: 20)),
                'dbs_failing': 0
              },
        'media': {'failed': 0},
        'link': {
          'image': {'total': 6656, 'original': 5900, 'thumb_only': 756},
          'video': {'total': 1119, 'original': 900, 'thumb_only': 219},
          'file': {'linked': 759, 'total': 788},
          'voice': {'linked': 444, 'total': 444},
        },
        'snapshot_at': _ago(const Duration(hours: 1)),
        'ocr': {'ready': true, 'done': 6957, 'total': 6957},
        'asr': {'ready': true, 'done': 682, 'total': 682},
      };
}

/// The key helper's process in the 重新获取密钥 shot: it has said one
/// progress line and works until 取消, which makes it report cancelled.
class _HelperProcess implements Process {
  _HelperProcess() {
    scheduleMicrotask(() => _say(
        '{"event":"progress","step":"read","message":"正在读取微信，可能会弹出系统授权窗口，请点允许…"}'));
  }

  final _exit = Completer<int>();
  final _out = StreamController<List<int>>();

  void _say(String line) => _out.add(utf8.encode('$line\n'));

  @override
  int get pid => 4242;
  @override
  Stream<List<int>> get stdout => _out.stream;
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  Future<int> get exitCode => _exit.future;

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    if (_exit.isCompleted) return false;
    _say('{"event":"error","code":"cancelled","message":"已取消"}');
    _out.close();
    _exit.complete(4);
    return true;
  }
}

/// Answers just_audio's platform channels so a row can be shown playing:
/// every call succeeds, and a load reports the player ready.
void _fakeAudioPlayer() {
  final messenger =
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  messenger.setMockMethodCallHandler(
      const MethodChannel('com.ryanheise.just_audio.methods'), (call) async {
    if (call.method == 'init') {
      final id = (call.arguments as Map)['id'] as String;
      messenger.setMockMethodCallHandler(
          MethodChannel('com.ryanheise.just_audio.methods.$id'), (call) async {
        if (call.method == 'load') {
          // The player waits for the loading state to pass.
          scheduleMicrotask(() => messenger.handlePlatformMessage(
                'com.ryanheise.just_audio.events.$id',
                const StandardMethodCodec().encodeSuccessEnvelope({
                  'processingState': 3, // ready
                  'updateTime': 0,
                  'updatePosition': 0,
                  'bufferedPosition': 0,
                  'duration': 1627000000,
                }),
                (_) {},
              ));
        }
        return <String, Object?>{};
      });
      for (final events in ['events', 'data']) {
        messenger.setMockMethodCallHandler(
            MethodChannel('com.ryanheise.just_audio.$events.$id'),
            (_) async => null);
      }
    }
    return <String, Object?>{};
  });
}

void main() {
  final media = _MediaServer();

  setUpAll(() async {
    if (!_enabled) return;
    await _loadFonts();
    // Real HTTP for Image.network, against the local media server only.
    HttpOverrides.global = null;
    await media.start();
  });

  tearDownAll(() async {
    if (_enabled) await media.stop();
  });

  final macOS = TargetPlatformVariant.only(TargetPlatform.macOS);
  final skip = _enabled ? false : 'set PB_SHOTS to a directory to take shots';

  group('desktop screenshots', skip: skip, () {
    testWidgets('sidebar, all well', variant: macOS, (t) async {
      await shot(t, 'sidebar_ok', desktopShell());
    });

    testWidgets('sidebar, a drive warning and a relay warning', variant: macOS,
        (t) async {
      await shot(
        t,
        'sidebar_warning',
        desktopShell(
          storageWarning: '移动硬盘未连接，备份已暂停。接上后会自动继续。',
          storageLabel: '移动硬盘未连接',
          relayCertWarning: '中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。',
        ),
      );
    });

    testWidgets('sidebar, not signed in, on 设置', variant: macOS, (t) async {
      await shot(
        t,
        'sidebar_signed_out',
        desktopShell(selected: SidebarPage.settings, userEmail: null),
      );
    });

    testWidgets('图片', variant: macOS, (t) async {
      final api = _PhotosApi(media.url, _fakePhotos());
      await shot(t, 'photos', desktopShell(page: PhotosPage(api: api)),
          then: settleImages);
    });

    testWidgets('看图', variant: macOS, (t) async {
      final api = _PhotosApi(media.url, _fakePhotos());
      await shot(t, 'viewer', desktopShell(page: PhotosPage(api: api)),
          then: (t) async {
        await settleImages(t);
        // The second photo, so both arrows show.
        await t.tap(find.byWidgetPredicate((w) =>
            w is Image &&
            w.image is NetworkImage &&
            (w.image as NetworkImage).url.contains('/p01/')));
        await t.pump();
        await t.pump(const Duration(milliseconds: 600));
        await settleImages(t);
      });
    });

    testWidgets('相册', variant: macOS, (t) async {
      final api = _AlbumsApi(media.url, _fakePhotos());
      await shot(
          t,
          'albums',
          desktopShell(
              selected: SidebarPage.albums, page: AlbumsDesktopPage(api: api)),
          then: settleImages);
    });

    testWidgets('相册, one album open', variant: macOS, (t) async {
      final api = _AlbumsApi(media.url, _fakePhotos());
      await shot(
          t,
          'album_detail',
          desktopShell(
              selected: SidebarPage.albums,
              page: AlbumsDesktopPage(api: api)), then: (t) async {
        await t.tap(find.text('家人'));
        await t.pump();
        await settleImages(t);
      });
    });

    testWidgets('素材', variant: macOS, (t) async {
      await shot(
          t,
          'materials',
          desktopShell(
              selected: SidebarPage.materials,
              page: MaterialsDesktopPage(api: _MaterialsApi(media.url))),
          then: (t) async {
        await t.tap(find.text('惯导'));
        await t.pump();
        await t.tap(find.bySemanticsLabel('展开 参考视频'));
        await settleImages(t);
      });
    });

    testWidgets('素材, one open', variant: macOS, (t) async {
      await shot(
          t,
          'material_viewer',
          desktopShell(
              selected: SidebarPage.materials,
              page: MaterialsDesktopPage(api: _MaterialsApi(media.url))),
          then: (t) async {
        await t.tap(find.textContaining('施工全过程 2.webm'));
        await t.pump();
        await t.pump(const Duration(milliseconds: 600));
        await settleImages(t);
      });
    });

    testWidgets('人物', variant: macOS, (t) async {
      final api = _PeopleApi(media.url, media.url, _fakePhotos());
      await shot(
          t,
          'people',
          desktopShell(
              selected: SidebarPage.people, page: PeoplePage(api: api)),
          then: settleImages);
    });

    testWidgets('人物, one person with WeChat suggestions', variant: macOS,
        (t) async {
      final api = _PeopleApi(media.url, media.url, _fakePhotos());
      await shot(
          t,
          'people_detail',
          desktopShell(
              selected: SidebarPage.people,
              page: PeoplePage(api: api)), then: (t) async {
        await settleImages(t);
        await t.tap(find.byKey(const ValueKey('wechat-suggestion-people')));
        await t.pump();
        await settleImages(t);
      });
    });

    testWidgets('人物, the 合并到… dialog', variant: macOS, (t) async {
      final api = _PeopleApi(media.url, media.url, _fakePhotos());
      await shot(
          t,
          'people_dialog',
          desktopShell(
              selected: SidebarPage.people,
              page: PeoplePage(api: api)), then: (t) async {
        await settleImages(t);
        await t.tap(find.byKey(const ValueKey('wechat-suggestion-people')));
        await t.pump();
        await settleImages(t);
        await t.tap(find.text('合并到…'));
        await t.pump();
        await t.pump(const Duration(milliseconds: 400));
        await settleImages(t);
      });
    });
    testWidgets('地图, one place open', variant: macOS, (t) async {
      final views = _FakeWebViews();
      WebViewPlatform.instance = views;
      final api = _MapApi(media.url, _fakePhotos().take(14).toList());
      await shot(t, 'map',
          desktopShell(selected: SidebarPage.map, page: MapPage(api: api)),
          then: (t) async {
        views.controller!.channel!.onMessageReceived(const JavaScriptMessage(
            message: '{"type":"placeTapped","index":0}'));
        await t.pump();
        await settleImages(t);
      });
    });

    testWidgets('地图, offline', variant: macOS, (t) async {
      final views = _FakeWebViews()..failJs = true;
      WebViewPlatform.instance = views;
      final api = _MapApi(media.url, const []);
      await shot(t, 'map_offline',
          desktopShell(selected: SidebarPage.map, page: MapPage(api: api)),
          then: (t) async {
        views.delegate!.onError!(const WebResourceError(
            errorCode: -1009,
            description: 'The Internet connection is offline.'));
        await t.pump();
      });
    });

    testWidgets('录音, one playing', variant: macOS, (t) async {
      _fakeAudioPlayer();
      await shot(
          t,
          'recordings',
          desktopShell(
              selected: SidebarPage.recordings,
              page: RecordingsDesktopPage(api: _RecordingsApi(media.url))),
          then: (t) async {
        await t.tap(find.byIcon(Icons.play_arrow_rounded).at(1));
        for (var i = 0; i < 10; i++) {
          await t.runAsync(
              () => Future<void>.delayed(const Duration(milliseconds: 20)));
          await t.pump(const Duration(milliseconds: 50));
        }
      });
    });

    /// The 设置 page against [_SettingsApi], signed in, with a login item
    /// in a throwaway home, scrolled down by [scroll] of the way.
    Future<void> settings(WidgetTester t, String name,
        {double scroll = 0,
        bool warn = false,
        bool badKeys = false,
        WechatPlugin? plugin,
        WechatKeyRefresher Function(WechatPlugin)? keyRefresher,
        String? reveal,
        Future<void> Function(WidgetTester t)? then}) async {
      SharedPreferences.setMockInitialValues({'auth_phone': '138****8000'});
      final home = (await t
          .runAsync(() => Directory.systemTemp.createTemp('pb_shots_login')))!;
      addTearDown(() => home.deleteSync(recursive: true));
      final launcher = LoginLauncher(
        home: home.path,
        executable: '/Applications/RWC.app/Contents/MacOS/rwc_app',
        launchctl: (_) async {},
      );
      await t.runAsync(launcher.enable);
      await shot(
          t,
          name,
          desktopShell(
              selected: SidebarPage.settings,
              wechatKeysWarning: badKeys,
              page: SettingsPage(
                  api: _SettingsApi(media.url, warn: warn, badKeys: badKeys),
                  loginLauncher: launcher,
                  detectWechatPlugin: () async => plugin,
                  keyRefresher: keyRefresher)), then: (t) async {
        for (var i = 0; i < 6; i++) {
          await t.runAsync(
              () => Future<void>.delayed(const Duration(milliseconds: 30)));
          await t.pump(const Duration(milliseconds: 50));
        }
        if (scroll > 0) {
          final scrollable = t.state<ScrollableState>(find
              .descendant(
                  of: find.byType(SettingsPage),
                  matching: find.byType(Scrollable))
              .first);
          scrollable.position
              .jumpTo(scrollable.position.maxScrollExtent * scroll);
          await t.pump();
        }
        if (reveal != null) {
          await Scrollable.ensureVisible(t.element(find.text(reveal)),
              alignment: 0.04);
          await t.pump();
        }
        if (then != null) await then(t);
      });
    }

    const plugin = WechatPlugin(
        root: '/plugins/wechat', keysHelper: '/plugins/wechat/bin/rwc-wxkey');

    testWidgets('设置, WeChat keys to fetch again, plugin installed',
        variant: macOS, (t) async {
      await settings(t, 'settings_wechat_keys',
          badKeys: true, plugin: plugin, reveal: '微信聊天记录');
    });

    testWidgets('设置, WeChat keys to fetch again, no plugin', variant: macOS,
        (t) async {
      await settings(t, 'settings_wechat_keys_noplugin',
          badKeys: true, reveal: '微信聊天记录');
    });

    testWidgets('设置, 重新获取密钥 in progress', variant: macOS, (t) async {
      final helper = _HelperProcess();
      await settings(t, 'wechat_keys_progress',
          badKeys: true,
          plugin: plugin,
          reveal: '微信聊天记录',
          keyRefresher: (p) => WechatKeyRefresher(
                helper: p.keysHelper,
                runProcess: (_, __) async => ProcessResult(1, 0, '', ''),
                startProcess: (_, __) async => helper,
              ),
          then: (t) async {
            await t.tap(find.text('重新获取密钥'));
            for (var i = 0; i < 6; i++) {
              await t.pump(const Duration(milliseconds: 100));
            }
          });
      // Let the flow end, so no timer outlives the test.
      await t.tap(find.text('取消'));

      for (var i = 0; i < 10; i++) {
        await t.pump(const Duration(milliseconds: 100));
      }
      expect(find.text('已取消'), findsOneWidget);
    });

    testWidgets('设置', variant: macOS, (t) async {
      await settings(t, 'settings');
    });

    testWidgets('设置, a drive and a relay warning', variant: macOS, (t) async {
      await settings(t, 'settings_warning', warn: true);
    });

    testWidgets('设置, scrolled halfway', variant: macOS, (t) async {
      await settings(t, 'settings_middle', scroll: 0.5);
    });

    testWidgets('设置, scrolled to the end', variant: macOS, (t) async {
      await settings(t, 'settings_scrolled', scroll: 1);
    });
  });
}
