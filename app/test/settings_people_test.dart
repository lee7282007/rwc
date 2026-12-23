import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/models/person.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _faceLine = '人物识别：已处理 1,200/19,237 张，找到 950 张脸，归成 12 个人，失败 3';

/// /library/status's "faces" object as the node sends it.
Map<String, dynamic> _faces({
  bool enabled = true,
  int done = 1200,
  int failed = 3,
  int total = 19237,
}) =>
    {
      'enabled': enabled,
      'clustered': true,
      'done': done,
      'failed': failed,
      'total': total,
      'faces': 950,
      'people': 12,
      'named': 3,
    };

/// A node whose config and library status the test sets, recording config
/// updates, face-index deletes and restarts in [events], in order.
class _FacesFakeApi extends ApiService {
  _FacesFakeApi({
    this.faceKey = true,
    this.faceOn = true,
    Map<String, dynamic>? library,
    this.driveCopiesRemoved = true,
    this.deleteFails = false,
    this.updateFails = false,
  })  : library = library ??
            {
              'ready': true,
              'ocr': {'done': 12000, 'failed': 3, 'total': 22058},
              'places': {'done': 1129, 'failed': 0, 'total': 1129},
              'transcripts': {'done': 900, 'failed': 0, 'total': 4473},
              'faces': _faces(),
              'snapshot_at': 0,
              'waiting': const [],
            },
        super('http://127.0.0.1');

  /// Whether the node knows the switch (older nodes don't send it).
  final bool faceKey;
  bool faceOn;
  final Map<String, dynamic> library;
  final bool driveCopiesRemoved;
  final bool deleteFails;

  /// The config save fails the way Dio does when the node is down.
  final bool updateFails;

  /// When set, a config save waits for it.
  Completer<void>? holdUpdate;
  final List<String> events = [];

  Map<String, dynamic> _config() => {
        'data_dir': '/Volumes/My Passport/rwc',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': false,
        if (faceKey) 'face_recognition_enabled': faceOn,
      };

  @override
  Future<Map<String, dynamic>> getConfig() async => _config();

  @override
  Future<Map<String, dynamic>> updateConfig(
      Map<String, dynamic> updates) async {
    events.add('update $updates');
    await holdUpdate?.future;
    if (updateFails) {
      throw DioException.connectionError(
          requestOptions: RequestOptions(path: '/api/config'),
          reason: 'Connection refused');
    }
    if (updates['face_recognition_enabled'] is bool) {
      faceOn = updates['face_recognition_enabled'] as bool;
    }
    return _config();
  }

  @override
  Future<bool> deleteFaceIndex() async {
    events.add('delete');
    if (deleteFails) {
      throw const PeopleApiException('network', '连不上本机节点');
    }
    return driveCopiesRemoved;
  }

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

Future<void> _pump(WidgetTester tester, _FacesFakeApi api) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: SettingsPage(
        api: api,
        onNeedsServerRestart: () => api.events.add('restart'),
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

final _switch = find.byKey(const ValueKey('face-recognition-switch'));

Future<void> _tapSwitch(WidgetTester tester) async {
  await tester.ensureVisible(_switch);
  await tester.tap(_switch);
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('the AI card: new text, one 复制 MCP 配置, the 人物识别 row',
      (tester) async {
    await _pump(tester, _FacesFakeApi());

    expect(find.text('AI 助手'), findsOneWidget);
    expect(find.text('复制 MCP 配置'), findsOneWidget);
    expect(
        find.text(
            '让 Claude 通过 MCP 查你的照片、视频、录音和微信：按时间、地点、图中文字和照片里的人找照片，替你整理相册。仅本机可访问。'),
        findsOneWidget);
    expect(find.text('人物识别'), findsOneWidget);
    expect(find.text('认出照片里的人，归成一个个人物（只在本机处理）'), findsOneWidget);
    expect(tester.widget<Switch>(_switch).value, isTrue);
  });

  testWidgets('an older node without the key shows no switch', (tester) async {
    await _pump(tester, _FacesFakeApi(faceKey: false));

    expect(_switch, findsNothing);
    expect(find.text('人物识别'), findsNothing);
    expect(find.text('复制 MCP 配置'), findsOneWidget);
  });

  testWidgets('turning it on saves, says so and restarts the node',
      (tester) async {
    final api = _FacesFakeApi(faceOn: false);
    await _pump(tester, api);
    expect(tester.widget<Switch>(_switch).value, isFalse);

    await _tapSwitch(tester);

    expect(api.events, ['update {face_recognition_enabled: true}', 'restart']);
    expect(find.text('人物识别已开启，正在重启服务…'), findsOneWidget);
    expect(tester.widget<Switch>(_switch).value, isTrue);
  });

  testWidgets('while it saves, a spinner stands in for the switch',
      (tester) async {
    final api = _FacesFakeApi(faceOn: false)..holdUpdate = Completer<void>();
    await _pump(tester, api);
    await tester.ensureVisible(_switch);
    // The 人物识别 row, which holds the switch or, while saving, a spinner.
    final row =
        find.ancestor(of: find.text('人物识别'), matching: find.byType(Row)).first;
    final spinner = find.descendant(
        of: row, matching: find.byType(CircularProgressIndicator));
    expect(spinner, findsNothing);

    await tester.tap(_switch);
    // Not pumpAndSettle: the spinner keeps spinning while the save waits.
    await tester.pump();
    expect(_switch, findsNothing);
    expect(spinner, findsOneWidget);
    expect(api.events, ['update {face_recognition_enabled: true}']);

    api.holdUpdate!.complete();
    await tester.pumpAndSettle();
    expect(spinner, findsNothing);
    expect(tester.widget<Switch>(_switch).value, isTrue);
    expect(api.events, ['update {face_recognition_enabled: true}', 'restart']);
  });

  testWidgets('turning it on, a failed save says so and restarts nothing',
      (tester) async {
    final api = _FacesFakeApi(faceOn: false, updateFails: true);
    await _pump(tester, api);

    await _tapSwitch(tester);

    expect(api.events, ['update {face_recognition_enabled: true}']);
    expect(find.textContaining('操作失败: DioException [connection error]'),
        findsOneWidget);
    expect(find.text('人物识别已开启，正在重启服务…'), findsNothing);
    expect(tester.widget<Switch>(_switch).value, isFalse);
  });

  testWidgets('turning it off, a failed save deletes and restarts nothing',
      (tester) async {
    final api = _FacesFakeApi(updateFails: true);
    await _pump(tester, api);

    await _tapSwitch(tester);
    await tester.tap(find.text('同时删除人脸索引'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '关闭'));
    await tester.pumpAndSettle();

    expect(api.events, ['update {face_recognition_enabled: false}']);
    expect(find.textContaining('操作失败: DioException [connection error]'),
        findsOneWidget);
    expect(find.textContaining('正在重启服务'), findsNothing);
    expect(tester.widget<Switch>(_switch).value, isTrue);
  });

  testWidgets('turning it off asks first; 取消 changes nothing', (tester) async {
    final api = _FacesFakeApi();
    await _pump(tester, api);

    await _tapSwitch(tester);

    expect(find.text('关闭人物识别'), findsOneWidget);
    expect(
        find.text('关闭后不再识别新照片里的人。已起的名字、称呼等信息会保留，重新打开后自动对回。'), findsOneWidget);
    final box = find.widgetWithText(CheckboxListTile, '同时删除人脸索引');
    expect(tester.widget<CheckboxListTile>(box).value, isFalse);

    await tester.tap(find.widgetWithText(TextButton, '取消'));
    await tester.pumpAndSettle();

    expect(api.events, isEmpty);
    expect(tester.widget<Switch>(_switch).value, isTrue);
  });

  testWidgets('off without the checkbox keeps the face index', (tester) async {
    final api = _FacesFakeApi();
    await _pump(tester, api);

    await _tapSwitch(tester);
    await tester.tap(find.widgetWithText(FilledButton, '关闭'));
    await tester.pumpAndSettle();

    expect(api.events, ['update {face_recognition_enabled: false}', 'restart']);
    expect(find.text('人物识别已关闭，正在重启服务…'), findsOneWidget);
    expect(tester.widget<Switch>(_switch).value, isFalse);
  });

  testWidgets('off with the checkbox deletes the index before the restart',
      (tester) async {
    final api = _FacesFakeApi();
    await _pump(tester, api);

    await _tapSwitch(tester);
    await tester.tap(find.text('同时删除人脸索引'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '关闭'));
    await tester.pumpAndSettle();

    expect(api.events,
        ['update {face_recognition_enabled: false}', 'delete', 'restart']);
    expect(find.text('人脸索引已删除，人物识别已关闭，正在重启服务…'), findsOneWidget);
  });

  testWidgets('a drive copy that could not be removed is mentioned',
      (tester) async {
    final api = _FacesFakeApi(driveCopiesRemoved: false);
    await _pump(tester, api);

    await _tapSwitch(tester);
    await tester.tap(find.text('同时删除人脸索引'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '关闭'));
    await tester.pumpAndSettle();

    expect(find.text('人脸索引已删除，人物识别已关闭，正在重启服务…（移动硬盘未连接，硬盘上的副本会在接上后被清空）'),
        findsOneWidget);
  });

  testWidgets('a failed delete says so and still restarts into the off state',
      (tester) async {
    final api = _FacesFakeApi(deleteFails: true);
    await _pump(tester, api);

    await _tapSwitch(tester);
    await tester.tap(find.text('同时删除人脸索引'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '关闭'));
    await tester.pumpAndSettle();

    expect(api.events,
        ['update {face_recognition_enabled: false}', 'delete', 'restart']);
    expect(find.text('操作失败: 连不上本机节点'), findsOneWidget);
    expect(find.textContaining('人脸索引已删除'), findsNothing);
  });

  testWidgets('the face line follows 视频转写 when the index is ready',
      (tester) async {
    await _pump(tester, _FacesFakeApi());

    expect(find.text(_faceLine), findsOneWidget);
    double y(String text) => tester.getTopLeft(find.text(text)).dy;
    expect(y('视频转写：已转写 900/4,473') < y(_faceLine), isTrue);
    expect(y(_faceLine) < y('移动硬盘上的索引快照：尚未生成'), isTrue);
  });

  testWidgets('the face line leads what the not-ready index waits on',
      (tester) async {
    await _pump(
        tester,
        _FacesFakeApi(library: {
          'ready': false,
          'faces': _faces(failed: 0),
          'waiting': ['照片索引未启动，详见节点日志', '移动硬盘未连接'],
        }));

    const line = '人物识别：已处理 1,200/19,237 张，找到 950 张脸，归成 12 个人';
    expect(find.text(line), findsOneWidget);
    expect(find.textContaining('失败'), findsNothing);
    expect(find.text('移动硬盘未连接'), findsOneWidget);
    expect(
        tester.getTopLeft(find.text(line)).dy <
            tester.getTopLeft(find.text('照片索引未启动，详见节点日志')).dy,
        isTrue);
  });

  testWidgets('switched off, the line says 人物识别：已关闭', (tester) async {
    await _pump(
        tester,
        _FacesFakeApi(faceOn: false, library: {
          'ready': true,
          'faces': _faces(enabled: false),
          'snapshot_at': 0,
          'waiting': const [],
        }));
    expect(find.text('人物识别：已关闭'), findsOneWidget);
    expect(find.textContaining('人物识别：已处理'), findsNothing);
  });

  testWidgets('an empty library has no face line', (tester) async {
    await _pump(
        tester,
        _FacesFakeApi(library: {
          'ready': true,
          'faces': _faces(done: 0, failed: 0, total: 0),
          'snapshot_at': 0,
          'waiting': const [],
        }));
    expect(find.textContaining('人物识别：'), findsNothing);
  });
}
