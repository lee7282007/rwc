import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/current_node.dart';
import 'package:rwc_app/services/phone_sync_client.dart';
import 'package:rwc_app/services/phone_sync_models.dart';
import 'package:rwc_app/services/phone_sync_service.dart';
import 'package:rwc_app/services/phone_sync_settings.dart';
import 'package:rwc_app/widgets/phone_data_sync_section.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// The phone's LAN URL for the node and its device id (the iPhone's
/// identifierForVendor), as HomeScreen and photo backup use them.
const _nodeUrl = 'http://192.168.1.20:18081';
const _deviceId = '6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C';

/// Two CalendarReader records in the §7.2 shape: a timed device_calendar_plus
/// meeting in UTC with its IANA zone, and an all-day holiday whose end_date is
/// the inclusive last day.
const _events = <Map<String, Object?>>[
  {
    'key': 'CAL-1|EV-9|2026-09-30T01:20:00Z',
    'calendar_id': 'CAL-1',
    'calendar_name': '工作',
    'account_name': 'iCloud',
    'title': '项目评审',
    'all_day': false,
    'start': '2026-09-30T01:20:00Z',
    'end': '2026-09-30T02:00:00Z',
    'time_zone': 'Asia/Shanghai',
    'start_date': '',
    'end_date': '',
    'location': '会议室 3',
    'notes': '带上周报',
    'attendees': [
      {
        'name': '何伟',
        'email': 'hewei@example.com',
        'status': 'accepted',
        'role': 'required',
      },
    ],
    'recurring': false,
    'recurrence_rule': '',
    'url': '',
  },
  {
    'key': 'CAL-2|EV-7|2026-10-01',
    'calendar_id': 'CAL-2',
    'calendar_name': '中国节假日',
    'account_name': '订阅日历',
    'title': '国庆节',
    'all_day': true,
    'start': '',
    'end': '',
    'time_zone': '',
    'start_date': '2026-10-01',
    'end_date': '2026-10-07',
    'location': '',
    'notes': '',
    'attendees': [],
    'recurring': false,
    'recurrence_rule': '',
    'url': '',
  },
];

/// One ContactsReader record in the §7.3 shape (flutter_contacts labels, a
/// +86 mobile number, a year-less anniversary).
const _contacts = <Map<String, Object?>>[
  {
    'key': '410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson',
    'display_name': '何伟',
    'name': {
      'given': '伟',
      'middle': '',
      'family': '何',
      'prefix': '',
      'suffix': '',
      'nickname': '',
      'phonetic_given': 'wei',
      'phonetic_middle': '',
      'phonetic_family': 'he',
    },
    'phones': [
      {'value': '+86 138-0013-8000', 'label': 'mobile', 'custom_label': ''},
    ],
    'emails': [
      {'value': 'hewei@example.com', 'label': 'work', 'custom_label': ''},
    ],
    'addresses': [],
    'organizations': [
      {'company': '某某科技', 'department': '产品部', 'job_title': '产品经理'},
    ],
    'dates': [
      {
        'year': 0,
        'month': 5,
        'day': 20,
        'label': 'anniversary',
        'custom_label': '',
      },
    ],
    'websites': [],
    'social': [],
    'relations': [],
    'groups': ['同事'],
    'avatar': '',
  },
];

/// A PhoneDataReader that answers with a fixed access and fixed records.
/// [accessGate], when set, holds every access check until it completes, the
/// way the system permission prompt holds `access(prompt: true)` until the
/// user answers it.
class _SectionReader implements PhoneDataReader {
  _SectionReader(this.result, this.records);

  final PhoneDataAccess result;
  final List<Map<String, Object?>> records;
  final List<bool> prompts = [];
  int reads = 0;
  int settingsOpened = 0;
  Completer<void>? accessGate;

  @override
  Future<PhoneDataAccess> access({required bool prompt}) async {
    prompts.add(prompt);
    await accessGate?.future;
    return result;
  }

  @override
  Future<List<Map<String, Object?>>> readAll() async {
    reads++;
    return records;
  }

  @override
  Future<void> openSettings() async => settingsOpened++;
}

/// A node that keeps what it was sent: a manifest gets back the keys whose
/// fingerprint it doesn't hold yet. [gate], when set, holds every manifest
/// until it completes.
class _SectionNode {
  final List<String> urls = [];
  final List<String> deviceIds = [];
  final List<PhoneDataKind> manifestKinds = [];
  final List<List<String>> manifests = [];
  final List<PhoneDataKind> uploadKinds = [];
  final List<List<String>> uploads = [];
  final Map<PhoneDataKind, Map<String, String>> stored = {};
  Completer<void>? gate;

  PhoneSyncClient client(String baseUrl, String deviceId) {
    urls.add(baseUrl);
    deviceIds.add(deviceId);
    return _SectionClient(this, deviceId);
  }
}

class _SectionClient extends PhoneSyncClient {
  _SectionClient(this.node, String deviceId)
      : super.withDio(Dio(), deviceId: deviceId, offload: phoneSyncInline);

  final _SectionNode node;

  @override
  Future<ManifestReply> postManifest(
      PhoneDataKind kind, List<PhoneSyncItem> items) async {
    node.manifestKinds.add(kind);
    node.manifests.add([for (final i in items) i.key]);
    await node.gate?.future;
    final have = node.stored.putIfAbsent(kind, () => {});
    final need = [
      for (final i in items)
        if (have[i.key] != i.fp) i.key,
    ]..sort();
    final total = items.where((i) => have.containsKey(i.key)).length;
    return ManifestReply(need: need, total: total, deleted: 0);
  }

  @override
  Future<ItemsReply> postItems(
      PhoneDataKind kind, List<PhoneSyncItem> batch) async {
    node.uploadKinds.add(kind);
    node.uploads.add([for (final i in batch) i.key]);
    final have = node.stored.putIfAbsent(kind, () => {});
    for (final i in batch) {
      have[i.key] = i.fp;
    }
    return ItemsReply(saved: batch.length, rejected: const []);
  }
}

/// Status JSON as PhoneSyncSettings stores it.
String _statusJson(DateTime at, int count) => jsonEncode({
      'last_success_at': at.millisecondsSinceEpoch,
      'last_attempt_at': at.millisecondsSinceEpoch,
      'count': count,
      'error': null,
    });

Future<PhoneSyncService> _pumpSection(
  WidgetTester tester, {
  required _SectionReader calendar,
  required _SectionReader contacts,
  required _SectionNode node,
  String? url = _nodeUrl,
  bool defaultUrl = false,
}) async {
  final service = PhoneSyncService(
    calendar: calendar,
    contacts: contacts,
    clientFor: node.client,
    offload: phoneSyncInline,
  );
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: PhoneDataSyncSection(
        service: service,
        nodeUrl: defaultUrl ? null : () async => url,
        deviceId: () async => _deviceId,
      ),
    ),
  ));
  await tester.pumpAndSettle();
  return service;
}

Switch _switchAt(WidgetTester tester, int index) =>
    tester.widget<Switch>(find.byType(Switch).at(index));

InkWell _rowOf(WidgetTester tester, String title) => tester.widget<InkWell>(
    find.ancestor(of: find.text(title), matching: find.byType(InkWell)).first);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('phoneSyncCount', () {
    test('groups thousands with commas', () {
      expect(phoneSyncCount(0), '0');
      expect(phoneSyncCount(612), '612');
      expect(phoneSyncCount(8342), '8,342');
      expect(phoneSyncCount(40000), '40,000');
      expect(phoneSyncCount(1234567), '1,234,567');
    });
  });

  group('phoneSyncAgo', () {
    final now = DateTime(2026, 9, 30, 10, 0);

    test('under a minute, or in the future, is 刚刚', () {
      expect(
          phoneSyncAgo(now.subtract(const Duration(seconds: 59)), now), '刚刚');
      expect(phoneSyncAgo(now.add(const Duration(minutes: 5)), now), '刚刚');
    });

    test('minutes, then hours', () {
      expect(
          phoneSyncAgo(now.subtract(const Duration(minutes: 1)), now), '1 分钟前');
      expect(phoneSyncAgo(now.subtract(const Duration(minutes: 10)), now),
          '10 分钟前');
      expect(phoneSyncAgo(now.subtract(const Duration(minutes: 59)), now),
          '59 分钟前');
      expect(
          phoneSyncAgo(now.subtract(const Duration(hours: 1)), now), '1 小时前');
      expect(
          phoneSyncAgo(
              now.subtract(const Duration(hours: 23, minutes: 59)), now),
          '23 小时前');
    });

    test('a day or more shows the date', () {
      expect(phoneSyncAgo(now.subtract(const Duration(days: 1)), now), '9月29日');
      expect(phoneSyncAgo(DateTime(2026, 1, 5, 21, 30), now), '1月5日');
    });
  });

  group('phoneSyncToggleSubtitle', () {
    final synced = PhoneSyncStatus(
        lastSuccessAt: DateTime(2026, 9, 30, 9, 50),
        lastAttemptAt: DateTime(2026, 9, 30, 9, 50),
        count: 8342);

    test('off, waiting, on', () {
      expect(phoneSyncToggleSubtitle(enabled: false, status: synced), '关闭');
      expect(
          phoneSyncToggleSubtitle(enabled: true, status: PhoneSyncStatus.empty),
          '已开启，等待同步');
      expect(phoneSyncToggleSubtitle(enabled: true, status: synced), '已开启');
    });

    test('the last error wins over the last success', () {
      expect(
          phoneSyncToggleSubtitle(
              enabled: true,
              status: synced.copyWith(error: PhoneSyncError.denied)),
          '未授权，请到系统设置里打开');
      expect(
          phoneSyncToggleSubtitle(
              enabled: true,
              status: synced.copyWith(error: PhoneSyncError.oldNode)),
          '请更新桌面端，更新后点“立即同步”');
      expect(
          phoneSyncToggleSubtitle(
              enabled: true,
              status: synced.copyWith(error: PhoneSyncError.network)),
          '连不上存储节点，稍后自动重试');
    });

    test('an error is not shown while the switch is off', () {
      expect(
          phoneSyncToggleSubtitle(
              enabled: false,
              status: const PhoneSyncStatus(error: PhoneSyncError.denied)),
          '关闭');
    });
  });

  group('phoneSyncStatusLine', () {
    final now = DateTime(2026, 9, 30, 10, 0);
    final calendar = PhoneSyncStatus(
        lastSuccessAt: DateTime(2026, 9, 30, 9, 40),
        lastAttemptAt: DateTime(2026, 9, 30, 9, 40),
        count: 8342);
    final contacts = PhoneSyncStatus(
        lastSuccessAt: DateTime(2026, 9, 30, 9, 50),
        lastAttemptAt: DateTime(2026, 9, 30, 9, 50),
        count: 612);

    test('the spec example: both counts and the newest sync', () {
      expect(
          phoneSyncStatusLine(
              calendarOn: true,
              calendar: calendar,
              contactsOn: true,
              contacts: contacts,
              now: now),
          '日程 8,342 条 · 联系人 612 个 · 10 分钟前');
    });

    test('a switched-off kind is left out', () {
      expect(
          phoneSyncStatusLine(
              calendarOn: true,
              calendar: calendar,
              contactsOn: false,
              contacts: contacts,
              now: now),
          '日程 8,342 条 · 20 分钟前');
    });

    test('a kind that never synced is left out', () {
      expect(
          phoneSyncStatusLine(
              calendarOn: true,
              calendar: PhoneSyncStatus.empty,
              contactsOn: true,
              contacts: contacts,
              now: now),
          '联系人 612 个 · 10 分钟前');
    });

    test('未开启 when both are off, 尚未同步 before the first sync', () {
      expect(
          phoneSyncStatusLine(
              calendarOn: false,
              calendar: calendar,
              contactsOn: false,
              contacts: contacts,
              now: now),
          '未开启');
      expect(
          phoneSyncStatusLine(
              calendarOn: true,
              calendar: const PhoneSyncStatus(error: PhoneSyncError.denied),
              contactsOn: false,
              contacts: PhoneSyncStatus.empty,
              now: now),
          '尚未同步');
    });
  });

  group('phoneDataSyncFootnote', () {
    test('iPhone: explains the calendar sync window', () {
      expect(
          phoneDataSyncFootnote(ios: true),
          '备份到你自己的存储节点，手机上删掉的也会保留。'
          'iPhone 默认只保留最近一个月的旧日程，要备份更早的，'
          '请在系统设置的“日历”里把“同步”改为“所有事件”。');
    });

    test('Android: no iPhone hint', () {
      expect(phoneDataSyncFootnote(ios: false), '备份到你自己的存储节点，手机上删掉的也会保留。');
    });
  });

  group('PhoneDataSyncSection', () {
    testWidgets('switches and the status line reflect saved settings',
        (tester) async {
      final tenMinutesAgo =
          DateTime.now().subtract(const Duration(minutes: 10));
      SharedPreferences.setMockInitialValues({
        'phone_sync_calendar_enabled': true,
        'phone_sync_contacts_enabled': true,
        'phone_sync_status_calendar': _statusJson(tenMinutesAgo, 8342),
        'phone_sync_status_contacts': _statusJson(tenMinutesAgo, 612),
      });
      await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: _SectionNode());

      expect(_switchAt(tester, 0).value, isTrue);
      expect(_switchAt(tester, 1).value, isTrue);
      expect(find.text('已开启'), findsNWidgets(2));
      expect(find.text('日程 8,342 条 · 联系人 612 个 · 10 分钟前'), findsOneWidget);

      // Turning contacts off saves it and drops it from the status line.
      await tester.tap(find.byType(Switch).at(1));
      await tester.pumpAndSettle();

      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getBool('phone_sync_contacts_enabled'), isFalse);
      expect(_switchAt(tester, 1).value, isFalse);
      expect(find.text('关闭'), findsOneWidget);
      expect(find.text('日程 8,342 条 · 10 分钟前'), findsOneWidget);
    });

    testWidgets('turning a switch on asks for access and syncs at once',
        (tester) async {
      final calendar = _SectionReader(PhoneDataAccess.granted, _events);
      final contacts = _SectionReader(PhoneDataAccess.granted, _contacts);
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: calendar, contacts: contacts, node: node);

      expect(_switchAt(tester, 0).value, isFalse);
      expect(find.text('关闭'), findsNWidgets(2));
      expect(find.text('未开启'), findsOneWidget);

      await tester.tap(find.byType(Switch).at(0));
      await tester.pumpAndSettle();

      expect(calendar.prompts.first, isTrue);
      expect(node.urls, [_nodeUrl]);
      expect(node.deviceIds, [_deviceId]);
      expect(node.manifestKinds, [PhoneDataKind.calendar]);
      expect(node.manifests, [
        ['CAL-1|EV-9|2026-09-30T01:20:00Z', 'CAL-2|EV-7|2026-10-01'],
      ]);
      expect(node.uploadKinds, [PhoneDataKind.calendar]);
      expect(node.uploads, [
        ['CAL-1|EV-9|2026-09-30T01:20:00Z', 'CAL-2|EV-7|2026-10-01'],
      ]);
      expect(contacts.prompts, isEmpty);
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getBool('phone_sync_calendar_enabled'), isTrue);
      expect(_switchAt(tester, 0).value, isTrue);
      expect(find.text('已开启'), findsOneWidget);
      expect(find.text('日程 2 条 · 刚刚'), findsOneWidget);
      // Access is granted, so the row itself does nothing.
      expect(_rowOf(tester, '备份日历').onTap, isNull);
    });

    testWidgets('turning a switch back on syncs inside the 10-minute wait',
        (tester) async {
      // Synced a minute ago, then switched off.
      SharedPreferences.setMockInitialValues({
        'phone_sync_status_calendar':
            _statusJson(DateTime.now().subtract(const Duration(minutes: 1)), 2),
      });
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);
      expect(_switchAt(tester, 0).value, isFalse);
      expect(find.text('未开启'), findsOneWidget);

      await tester.tap(find.byType(Switch).at(0));
      await tester.pumpAndSettle();

      expect(node.manifestKinds, [PhoneDataKind.calendar]);
      expect(find.text('日程 2 条 · 刚刚'), findsOneWidget);
    });

    testWidgets('a switch waits for the permission prompt, not for the sync',
        (tester) async {
      final calendar = _SectionReader(PhoneDataAccess.granted, _events)
        ..accessGate = Completer<void>();
      final node = _SectionNode()..gate = Completer<void>();
      await _pumpSection(tester,
          calendar: calendar,
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);

      await tester.tap(find.byType(Switch).at(0));
      await tester.pump();
      // The system prompt is up: the switch shows the user's choice and takes
      // no second tap.
      expect(calendar.prompts, [true]);
      expect(_switchAt(tester, 0).value, isTrue);
      expect(_switchAt(tester, 0).onChanged, isNull);

      // Allowed. The sync that follows is held on the node, and the switch
      // works again while it runs.
      calendar.accessGate!.complete();
      await tester.pump();
      await tester.pump();
      expect(node.manifestKinds, [PhoneDataKind.calendar]);
      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      expect(_switchAt(tester, 0).onChanged, isNotNull);

      node.gate!.complete();
      await tester.pumpAndSettle();
      expect(_switchAt(tester, 0).onChanged, isNotNull);
      expect(find.text('日程 2 条 · 刚刚'), findsOneWidget);
    });

    testWidgets(
        'a sync ending while the permission prompt is up keeps the switch on',
        (tester) async {
      final calendar = _SectionReader(PhoneDataAccess.granted, _events)
        ..accessGate = Completer<void>();
      final node = _SectionNode()..gate = Completer<void>();
      await _pumpSection(tester,
          calendar: calendar,
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);

      // 备份通讯录 is on and its first sync is still running …
      await tester.tap(find.byType(Switch).at(1));
      await tester.pump();
      expect(node.manifestKinds, [PhoneDataKind.contacts]);
      // … when 备份日历 is turned on and the system prompt comes up.
      await tester.tap(find.byType(Switch).at(0));
      await tester.pump();
      expect(calendar.prompts, [true]);
      expect(_switchAt(tester, 0).value, isTrue);

      // The contacts sync ends, and its revision bump reloads the card while
      // calendar's saved setting is still off.
      node.gate!.complete();
      await tester.pump();
      await tester.pump();
      expect(node.uploadKinds, [PhoneDataKind.contacts]);
      expect(_switchAt(tester, 0).value, isTrue);

      // The user allows access: saved on, and calendar syncs.
      calendar.accessGate!.complete();
      await tester.pumpAndSettle();
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getBool('phone_sync_calendar_enabled'), isTrue);
      expect(_switchAt(tester, 0).value, isTrue);
      expect(
          node.manifestKinds, [PhoneDataKind.contacts, PhoneDataKind.calendar]);
    });

    testWidgets('a refused permission keeps the switch on and opens settings',
        (tester) async {
      final calendar = _SectionReader(PhoneDataAccess.denied, _events);
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: calendar,
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);

      await tester.tap(find.byType(Switch).at(0));
      await tester.pumpAndSettle();

      expect(_switchAt(tester, 0).value, isTrue);
      expect(find.text('未授权，请到系统设置里打开'), findsOneWidget);
      expect(calendar.reads, 0);
      expect(node.manifests, isEmpty);
      expect(find.text('尚未同步'), findsOneWidget);
      // Only the denied row opens system settings.
      expect(_rowOf(tester, '备份通讯录').onTap, isNull);

      await tester.tap(find.text('备份日历'));
      await tester.pumpAndSettle();
      expect(calendar.settingsOpened, 1);
    });

    testWidgets('立即同步 is off until a switch is on, then syncs again',
        (tester) async {
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);

      expect(_rowOf(tester, '立即同步').onTap, isNull);

      await tester.tap(find.byType(Switch).at(1));
      await tester.pumpAndSettle();
      expect(node.manifests, hasLength(1));
      expect(node.uploads, hasLength(1));
      expect(_rowOf(tester, '立即同步').onTap, isNotNull);

      // Within the 10-minute wait: only 立即同步 sends a new manifest, and
      // the node needs nothing new.
      await tester.tap(find.text('立即同步'));
      await tester.pumpAndSettle();
      expect(
          node.manifestKinds, [PhoneDataKind.contacts, PhoneDataKind.contacts]);
      expect(node.uploads, hasLength(1));
      expect(find.text('联系人 1 个 · 刚刚'), findsOneWidget);
    });

    testWidgets('立即同步 shows a spinner while it runs', (tester) async {
      SharedPreferences.setMockInitialValues(
          {'phone_sync_calendar_enabled': true});
      final node = _SectionNode()..gate = Completer<void>();
      await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);
      expect(find.text('尚未同步'), findsOneWidget);

      await tester.tap(find.text('立即同步'));
      await tester.pump();
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      expect(_rowOf(tester, '立即同步').onTap, isNull);

      node.gate!.complete();
      await tester.pumpAndSettle();
      expect(find.byType(CircularProgressIndicator), findsNothing);
      expect(find.byIcon(Icons.chevron_right_rounded), findsOneWidget);
      expect(find.text('日程 2 条 · 刚刚'), findsOneWidget);
    });

    testWidgets('a sync started by HomeScreen updates the card',
        (tester) async {
      SharedPreferences.setMockInitialValues(
          {'phone_sync_calendar_enabled': true});
      final node = _SectionNode()..gate = Completer<void>();
      final service = await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node);
      expect(find.text('已开启，等待同步'), findsOneWidget);
      expect(find.text('尚未同步'), findsOneWidget);

      // The launch/resume hook, not this card, runs the sync. While it is
      // held on the node the card shows the spinner and 立即同步 is off.
      final sync = service.syncIfDue(_nodeUrl, deviceId: _deviceId);
      await tester.pump();
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      expect(_rowOf(tester, '立即同步').onTap, isNull);

      node.gate!.complete();
      await sync;
      await tester.pumpAndSettle();

      expect(node.manifestKinds, [PhoneDataKind.calendar]);
      expect(find.byType(CircularProgressIndicator), findsNothing);
      expect(find.text('已开启'), findsOneWidget);
      expect(find.text('日程 2 条 · 刚刚'), findsOneWidget);
    });

    testWidgets('by default it syncs over the connection HomeScreen uses',
        (tester) async {
      SharedPreferences.setMockInitialValues(
          {'phone_sync_calendar_enabled': true});
      // HomeScreen is on 直连: the P2P loopback proxy, which is never saved.
      CurrentNode.url.value = 'http://127.0.0.1:53817';
      addTearDown(() => CurrentNode.url.value = null);
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: _SectionReader(PhoneDataAccess.granted, _events),
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node,
          defaultUrl: true);

      await tester.tap(find.text('立即同步'));
      await tester.pumpAndSettle();

      expect(node.urls, ['http://127.0.0.1:53817']);
      expect(node.manifestKinds, [PhoneDataKind.calendar]);
    });

    testWidgets('立即同步 without a node says so', (tester) async {
      SharedPreferences.setMockInitialValues(
          {'phone_sync_calendar_enabled': true});
      final calendar = _SectionReader(PhoneDataAccess.granted, _events);
      final node = _SectionNode();
      await _pumpSection(tester,
          calendar: calendar,
          contacts: _SectionReader(PhoneDataAccess.granted, _contacts),
          node: node,
          url: null);

      await tester.tap(find.text('立即同步'));
      await tester.pumpAndSettle();

      expect(find.text('还没有连上存储节点'), findsOneWidget);
      expect(calendar.reads, 0);
      expect(node.manifests, isEmpty);
    });
  });
}
