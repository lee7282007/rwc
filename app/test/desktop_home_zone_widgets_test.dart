import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/settings_page.dart';
import 'package:rwc_app/desktop/widgets/server_photo_viewer.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'home_zone_fixture.dart';

/// A node whose home zone setting the settings page reads and changes.
class ZoneApi extends ApiService {
  ZoneApi(this.zone) : super('http://127.0.0.1');

  String zone;
  final updates = <Map<String, dynamic>>[];

  Map<String, dynamic> get _config => {
        'data_dir': '/Volumes/My Passport/rwc',
        'port': 18081,
        'secondary_backup_dir': '',
        'secondary_backup_enabled': false,
        'secondary_backup_syncing': false,
        'home_time_zone': zone,
        'home_time_zone_offsets': zone == 'Asia/Shanghai'
            ? shanghaiConfig['home_time_zone_offsets']
            : [
                [-2208988800, 32400]
              ],
      };

  @override
  Future<Map<String, dynamic>> getConfig() async => _config;

  @override
  Future<Map<String, dynamic>> updateConfig(
      Map<String, dynamic> updates) async {
    this.updates.add(updates);
    zone = updates['home_time_zone'] as String? ?? zone;
    return _config;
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
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('设置页可以选择常用时区', (tester) async {
    final api = ZoneApi('Asia/Shanghai');
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: SettingsPage(api: api)),
    ));
    await tester.pumpAndSettle();

    final dropdown = find.byKey(const ValueKey('home-time-zone'));
    await tester.ensureVisible(dropdown);
    expect(
        find.descendant(
            of: dropdown, matching: find.text('北京时间（Asia/Shanghai）')),
        findsOneWidget);

    await tester.tap(dropdown);
    await tester.pumpAndSettle();
    for (final zone in [
      'Asia/Hong_Kong',
      'Asia/Tokyo',
      'Asia/Singapore',
      'Europe/London',
      'Europe/Paris',
      'America/New_York',
      'America/Los_Angeles',
      'UTC',
    ]) {
      expect(find.textContaining(zone), findsWidgets, reason: zone);
    }
    await tester.tap(find.text('东京（Asia/Tokyo）').last);
    await tester.pumpAndSettle();

    expect(api.updates, [
      {'home_time_zone': 'Asia/Tokyo'}
    ]);
    expect(find.descendant(of: dropdown, matching: find.text('东京（Asia/Tokyo）')),
        findsOneWidget);
  });

  testWidgets('设置页显示列表外的当前时区', (tester) async {
    final api = ZoneApi('Australia/Sydney');
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: SettingsPage(api: api)),
    ));
    await tester.pumpAndSettle();
    final dropdown = find.byKey(const ValueKey('home-time-zone'));
    await tester.ensureVisible(dropdown);
    expect(
        find.descendant(of: dropdown, matching: find.text('Australia/Sydney')),
        findsOneWidget);
  });

  testWidgets('看图页按常用时区显示拍摄时间', (tester) async {
    final api = ZoneApi('Asia/Shanghai');
    final photo = Photo(
      id: 'p1',
      filename: 'IMG_0001.JPG',
      mimeType: 'image/jpeg',
      size: 2048,
      width: 4032,
      height: 3024,
      takenAt: DateTime.parse('2026-07-30T06:26:42Z'),
      createdAt: DateTime.parse('2026-07-30T13:10:00Z'),
      checksum: 'c',
      hasThumb: true,
    );
    await tester.pumpWidget(MaterialApp(
      home: ServerPhotoViewer(photos: [photo], initialIndex: 0, api: api),
    ));
    await tester.pump();
    await tester.pump();

    expect(find.text('2026-07-30 14:26'), findsOneWidget,
        reason: 'shot at 14:26 in Beijing (06:26 UTC, 02:26 in New York)');
  });

  testWidgets('看图页用节点设置的时区，而不是默认时区', (tester) async {
    final api = ZoneApi('Asia/Tokyo'); // +09:00 in ZoneApi's table
    final photo = Photo(
      id: 'p1',
      filename: 'IMG_0001.JPG',
      mimeType: 'image/jpeg',
      size: 2048,
      width: 4032,
      height: 3024,
      takenAt: DateTime.parse('2026-07-30T06:26:42Z'),
      createdAt: DateTime.parse('2026-07-30T13:10:00Z'),
      checksum: 'c',
      hasThumb: true,
    );
    await tester.pumpWidget(MaterialApp(
      home: ServerPhotoViewer(photos: [photo], initialIndex: 0, api: api),
    ));
    await tester.pump();
    await tester.pump();

    expect(find.text('2026-07-30 15:26'), findsOneWidget);
  });
}
