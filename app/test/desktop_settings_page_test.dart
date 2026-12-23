import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/login_launcher.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

class FakeApiService extends ApiService {
  FakeApiService() : super('http://127.0.0.1');

  @override
  Future<Map<String, dynamic>> getConfig() async {
    return {
      'data_dir': '/Volumes/My Passport/rwc',
      'port': 18081,
      'secondary_backup_dir': '',
      'secondary_backup_enabled': false,
      'secondary_backup_syncing': false,
    };
  }

  @override
  Future<Map<String, dynamic>> getStatus() async {
    return {
      'disk_total': 100,
      'disk_used': 40,
      'disk_free': 60,
      'photo_count': 0,
      'video_count': 0,
      'thumb_queue': 0,
    };
  }

  @override
  Future<Map<String, dynamic>> getNetworkStatus() async {
    return {};
  }

  @override
  Future<List<Map<String, dynamic>>> getDevices() async {
    return [];
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('更改 opens an editable backup location dialog', (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SettingsPage(
          api: FakeApiService(),
        ),
      ),
    ));

    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '更改'));
    await tester.pumpAndSettle();

    expect(find.text('更改存储位置'), findsOneWidget);
    expect(find.byType(TextField), findsOneWidget);
    expect(find.text('保存'), findsOneWidget);
  });

  testWidgets('开机自动启动 reflects and controls the login item', (tester) async {
    final home = Directory.systemTemp.createTempSync('settings_login_item');
    addTearDown(() => home.deleteSync(recursive: true));
    final launcher = LoginLauncher(
      home: home.path,
      executable: '/Applications/RWC.app/Contents/MacOS/rwc_app',
      launchctl: (_) async {},
    );
    await tester.runAsync(launcher.enable);

    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SettingsPage(api: FakeApiService(), loginLauncher: launcher),
      ),
    ));
    await tester
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
    await tester.pumpAndSettle();

    final row = find
        .ancestor(of: find.text('开机自动启动'), matching: find.byType(Row))
        .first;
    final toggle = find.descendant(of: row, matching: find.byType(Switch));
    expect(tester.widget<Switch>(toggle).value, isTrue,
        reason: 'the switch must show the login item that is installed');

    await tester.ensureVisible(toggle);
    await tester.tap(toggle);
    await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 100)));
    await tester.pumpAndSettle();

    expect(launcher.plistFile.existsSync(), isFalse,
        reason: 'turning it off must remove the login item');
    expect(tester.widget<Switch>(toggle).value, isFalse);
  });
}
