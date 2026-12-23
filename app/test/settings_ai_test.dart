import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _AiFakeApi extends ApiService {
  _AiFakeApi({this.waiting = const []}) : super('http://127.0.0.1');

  final List<String> waiting;

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': '/tmp/pb',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'wechat_sync_enabled': false,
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
  Future<Map<String, dynamic>> libraryStatus() async => {
        'ready': true,
        'ocr': {'done': 12000, 'failed': 3, 'total': 22058},
        'places': {'done': 1129, 'failed': 0, 'total': 1129},
        'transcripts': {'done': 900, 'failed': 0, 'total': 4473},
        'snapshot_at': 0,
        'waiting': waiting,
      };
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('AI section shows index progress and the MCP button',
      (tester) async {
    await tester.pumpWidget(
        MaterialApp(home: Scaffold(body: SettingsPage(api: _AiFakeApi()))));
    await tester.pumpAndSettle();

    expect(find.text('AI 助手'), findsOneWidget);
    expect(find.text('照片文字识别：已识别 12,000/22,058，失败 3'), findsOneWidget);
    expect(find.text('地名：已查 1,129/1,129'), findsOneWidget);
    expect(find.text('视频转写：已转写 900/4,473'), findsOneWidget);
    expect(find.text('移动硬盘上的索引快照：尚未生成'), findsOneWidget);
    expect(find.text('复制 MCP 配置'), findsOneWidget);
  });

  testWidgets('AI section lists what the index waits on', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: SettingsPage(api: _AiFakeApi(waiting: ['移动硬盘未连接'])))));
    await tester.pumpAndSettle();

    expect(find.text('移动硬盘未连接'), findsOneWidget);
  });
}
