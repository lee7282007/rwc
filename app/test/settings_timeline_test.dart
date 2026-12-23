import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _faceLine = '人物识别：已处理 4,200/4,200 张，找到 3,100 张脸，归成 40 个人';

/// /library/status's "timeline" object as the node sends it.
Map<String, dynamic> _timeline({
  String state = 'ready',
  String doneFrom = '',
  String reason = '',
  int updatedAt = 0,
  String error = '',
}) =>
    {
      'state': state,
      'done_from': doneFrom,
      'reason': reason,
      'days': 4339,
      'trips': 27,
      'updated_at': updatedAt,
      'error': error,
    };

/// /library/status of a ready index, with [timeline] under "timeline" unless
/// it is the string 'absent'.
Map<String, dynamic> _ready(Object? timeline) => {
      'ready': true,
      'ocr': {'done': 12000, 'failed': 0, 'total': 22058},
      'places': {'done': 1129, 'failed': 0, 'total': 1129},
      'transcripts': {'done': 900, 'failed': 0, 'total': 4473},
      'faces': {
        'enabled': true,
        'clustered': true,
        'done': 4200,
        'failed': 0,
        'total': 4200,
        'faces': 3100,
        'people': 40,
        'named': 6,
      },
      'snapshot_at': 0,
      'waiting': const [],
      if (timeline != 'absent') 'timeline': timeline,
    };

/// Unix seconds of a wall-clock time on this machine, as the node sends
/// updated_at.
int _unix(DateTime local) => local.millisecondsSinceEpoch ~/ 1000;

/// A node whose library status the test sets.
class _TimelineFakeApi extends ApiService {
  _TimelineFakeApi(this.library) : super('http://127.0.0.1');

  final Map<String, dynamic> library;

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': '/Volumes/测试盘/rwc',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': false,
        'face_recognition_enabled': true,
      };

  @override
  Future<Map<String, dynamic>> getStatus() async => {
        'disk_total': 100,
        'disk_used': 40,
        'disk_free': 60,
        'photo_count': 0,
        'video_count': 0,
        'thumb_queue': 0,
      };

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async => {};

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [];

  @override
  Future<Map<String, dynamic>> libraryStatus() async => library;
}

Future<void> _pump(WidgetTester tester, Map<String, dynamic> library) async {
  final api = _TimelineFakeApi(library);
  await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: SettingsPage(key: ObjectKey(api), api: api))));
  await tester.pumpAndSettle();
}

/// The one 时间线 line shown, or null when there is none.
String? _shown(WidgetTester tester) {
  final lines = [
    for (final t in tester.widgetList<Text>(find.textContaining('时间线：')))
      t.data ?? '',
  ];
  expect(lines.length, lessThan(2), reason: 'one 时间线 line at most');
  return lines.isEmpty ? null : lines.single;
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('ready: days, trips and the last update, after the face line',
      (tester) async {
    final at = DateTime(2025, 3, 7, 10, 21);
    await _pump(tester, _ready(_timeline(updatedAt: _unix(at))));

    const line = '时间线：已整理 4,339 天、27 次旅行，最近更新 3月7日 10:21';
    expect(_shown(tester), line);
    double y(String text) => tester.getTopLeft(find.text(text)).dy;
    expect(y(_faceLine) < y(line), isTrue);
    expect(y(line) < y('移动硬盘上的索引快照：尚未生成'), isTrue);
  });

  testWidgets('ready today: 最近更新 今天', (tester) async {
    final now = DateTime.now();
    final at = DateTime(now.year, now.month, now.day, 10, 21);
    await _pump(tester, _ready(_timeline(updatedAt: _unix(at))));

    expect(_shown(tester), '时间线：已整理 4,339 天、27 次旅行，最近更新 今天 10:21');
  });

  testWidgets('ready, never refreshed: no 最近更新', (tester) async {
    await _pump(tester, _ready(_timeline()));

    expect(_shown(tester), '时间线：已整理 4,339 天、27 次旅行');
  });

  testWidgets('building: how far it has come, once it has a month',
      (tester) async {
    await _pump(
        tester,
        _ready(
            _timeline(state: 'building', doneFrom: '2019-04', reason: 'new')));
    expect(_shown(tester), '时间线：正在整理，已完成到 2019-04');

    await _pump(tester, _ready(_timeline(state: 'building', reason: 'new')));
    expect(_shown(tester), '时间线：正在整理');

    // A WeChat-only rebuild reads the same.
    await _pump(
        tester,
        _ready(
            _timeline(state: 'building', doneFrom: '2025-11', reason: 'self')));
    expect(_shown(tester), '时间线：正在整理，已完成到 2025-11');
  });

  testWidgets('a home-zone rebuild says the zone changed', (tester) async {
    await _pump(
        tester,
        _ready(
            _timeline(state: 'building', doneFrom: '2024-02', reason: 'zone')));
    expect(_shown(tester), '时间线：常用时区改了，正在重新整理，已完成到 2024-02');

    await _pump(tester, _ready(_timeline(state: 'building', reason: 'zone')));
    expect(_shown(tester), '时间线：常用时区改了，正在重新整理');
  });

  testWidgets('error: the reason and when it tries again', (tester) async {
    await _pump(
        tester,
        _ready(_timeline(
            state: 'error',
            doneFrom: '2021-07',
            reason: 'new',
            error: 'database is locked')));

    expect(_shown(tester), '时间线：出错（database is locked），1 小时后重试');
  });

  testWidgets('no timeline object, no line', (tester) async {
    // An older node, a node without the timeline runtime, and a state this
    // page does not know.
    for (final timeline in <Object?>[
      'absent',
      null,
      _timeline(state: 'paused'),
    ]) {
      await _pump(tester, _ready(timeline));
      expect(find.text(_faceLine), findsOneWidget);
      expect(_shown(tester), isNull);
    }
  });

  testWidgets('not ready: the line follows the face line, before the waits',
      (tester) async {
    await _pump(tester, {
      ..._ready(_timeline(state: 'building', doneFrom: '2019-04')),
      'ready': false,
      'waiting': ['移动硬盘未连接'],
    });

    const line = '时间线：正在整理，已完成到 2019-04';
    expect(_shown(tester), line);
    double y(String text) => tester.getTopLeft(find.text(text)).dy;
    expect(y(_faceLine) < y(line), isTrue);
    expect(y(line) < y('移动硬盘未连接'), isTrue);
  });
}
