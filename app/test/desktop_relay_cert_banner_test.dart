import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// A node whose status reports [relayCert].
class _Node extends ApiService {
  _Node(this.relayCert) : super('http://127.0.0.1');
  final Map<String, dynamic>? relayCert;

  @override
  Future<Map<String, dynamic>> getConfig() async => {
        'data_dir': '/Volumes/My Passport/rwc',
        'port': 18081,
        'mobile_backup_enabled': true,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
      };

  @override
  Future<Map<String, dynamic>> getStatus() async => {
        'disk_total': 100,
        'disk_used': 40,
        'disk_free': 60,
        'photo_count': 0,
        'video_count': 0,
        'thumb_queue': 0,
        if (relayCert != null) 'relay_cert': relayCert,
      };

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async => {};

  @override
  Future<List<Map<String, dynamic>>> getDevices() async => [];
}

Future<void> _pumpSettings(WidgetTester tester, ApiService api) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(body: SettingsPage(api: api)),
  ));
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('warns when the relay certificate is about to expire',
      (tester) async {
    await _pumpSettings(tester, _Node({'level': 'soon', 'days_left': 10}));
    expect(find.text('中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。'), findsOneWidget);
  });

  testWidgets('warns when the relay certificate is invalid', (tester) async {
    await _pumpSettings(
        tester, _Node({'level': 'bad', 'days_left': -2, 'error': 'expired'}));
    expect(find.text('中转服务器证书已失效，手机不在家时无法备份。'), findsOneWidget);
  });

  testWidgets('says nothing when the certificate is fine or unknown',
      (tester) async {
    for (final cert in [
      {'level': 'ok', 'days_left': 80},
      {'level': 'unknown', 'error': 'unreachable'},
      null,
    ]) {
      await _pumpSettings(tester, _Node(cert));
      expect(find.textContaining('中转服务器证书'), findsNothing,
          reason: 'relay_cert $cert');
    }
  });
}
