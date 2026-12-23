import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:device_calendar_plus/device_calendar_plus.dart' as dcp;
import 'package:dio/dio.dart';
import 'package:flutter/services.dart'
    show MissingPluginException, PlatformException;
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/phone_sync_client.dart';
import 'package:rwc_app/services/phone_sync_fingerprint.dart';
import 'package:rwc_app/services/phone_sync_models.dart';
import 'package:rwc_app/services/phone_sync_service.dart';
import 'package:rwc_app/services/phone_sync_settings.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// The iPhone's identifierForVendor, as the app sends it in X-Device-ID.
const _deviceId = '6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C';

/// The three kinds of URL HomeScreen hands the service.
const _lan = 'http://192.168.1.20:18081';
const _p2p = 'http://127.0.0.1:53117';
const _relay = 'https://registry.example.com';

/// What a hotel Wi-Fi's captive portal answers to any request before login.
const _portalPage = '<html><head><meta http-equiv="refresh" '
    'content="0; url=http://10.0.0.1/portal/login"></head>'
    '<body>正在跳转到上网认证页面…</body></html>';

/// A storage node in a box that speaks the sync protocol. It keeps key → fp
/// per kind, answers a manifest with the keys it lacks or holds with another
/// fp (sorted, like the node) and its live row count, and stores each items
/// batch.
class _SyncNode implements HttpClientAdapter {
  final Map<String, Map<String, String>> stored = {
    'calendar': {},
    'contacts': {},
  };

  /// Every request path, in order.
  final List<String> paths = [];

  /// The keys of every items batch the node stored, in order.
  final List<List<String>> itemBatches = [];

  /// Refuse connections, like a P2P loopback whose proxy has died.
  bool refuse = false;

  /// Answer everything with this status and an empty body (relay 502 etc.).
  int? down;

  /// Answer like a node from before this feature: 404 text.
  bool old = false;

  /// Answer everything with this 200 text/html page, like a captive portal.
  String? portal;

  /// Answer a manifest with `need` as objects, the shape of another protocol
  /// version.
  bool needAsObjects = false;

  /// Drop the items call with this index (0-based, over the node's life)
  /// with a 502, as the relay does when the tunnel breaks mid-run.
  int? dropItemsCall;
  int _itemsCalls = 0;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    paths.add(options.path);
    if (refuse) throw const SocketException('Connection refused');
    final status = down;
    if (status != null) return ResponseBody.fromString('', status);
    if (old) {
      return ResponseBody.fromString('404 page not found', 404, headers: {
        Headers.contentTypeHeader: ['text/plain']
      });
    }
    final page = portal;
    if (page != null) {
      return ResponseBody.fromString(page, 200, headers: {
        Headers.contentTypeHeader: ['text/html; charset=utf-8']
      });
    }
    final body = jsonDecode(utf8.decode(gzip.decode(options.data as List<int>)))
        as Map<String, dynamic>;
    // '/api/calendar/manifest' → 'calendar'
    final kind = stored[options.path.split('/')[2]]!;
    final items = (body['items'] as List).cast<Map<String, dynamic>>();
    if (options.path.endsWith('/manifest')) {
      final need = [
        for (final i in items)
          if (kind[i['key']] != i['fp']) i['key'] as String
      ]..sort();
      // Live rows after the manifest (D15): the listed keys the node already
      // holds. Keys still to upload aren't rows yet, and this fake has no
      // deletion horizon, so every unlisted row counts as deleted.
      final total = items.where((i) => kind.containsKey(i['key'])).length;
      return _json({
        'need': needAsObjects ? need.map((k) => {'key': k}).toList() : need,
        'total': total,
        'deleted': 0,
      });
    }
    if (_itemsCalls++ == dropItemsCall) {
      return ResponseBody.fromString('', 502);
    }
    itemBatches.add([for (final i in items) i['key'] as String]);
    for (final i in items) {
      kind[i['key'] as String] = i['fp'] as String;
    }
    return _json({'saved': items.length, 'rejected': <String>[]});
  }

  ResponseBody _json(Object body) =>
      ResponseBody.fromString(jsonEncode(body), 200, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      });

  @override
  void close({bool force = false}) {}
}

/// Prefs whose calendar status can't be written: the platform channel to
/// NSUserDefaults failed, as shared_preferences_foundation reports it.
class _CalendarPrefsDown extends PhoneSyncSettings {
  const _CalendarPrefsDown();

  @override
  Future<void> saveStatus(PhoneDataKind kind, PhoneSyncStatus status) async {
    if (kind == PhoneDataKind.calendar) {
      throw PlatformException(
          code: 'channel-error',
          message: 'Unable to establish connection on channel: '
              '"dev.flutter.pigeon.shared_preferences_foundation.'
              'LegacyUserDefaultsApi.setValue".');
    }
    return super.saveStatus(kind, status);
  }
}

/// A calendar or contacts reader over fixed records.
class _Reader implements PhoneDataReader {
  _Reader(this.records);

  List<Map<String, Object?>> records;
  PhoneDataAccess answer = PhoneDataAccess.granted;
  Object? accessError;
  Object? readError;
  int reads = 0;
  int opened = 0;
  final List<bool> prompts = [];

  @override
  Future<PhoneDataAccess> access({required bool prompt}) async {
    prompts.add(prompt);
    final err = accessError;
    if (err != null) throw err;
    return answer;
  }

  @override
  Future<List<Map<String, Object?>>> readAll() async {
    reads++;
    final err = readError;
    if (err != null) throw err;
    return records;
  }

  @override
  Future<void> openSettings() async => opened++;
}

Map<String, Object?> _event(String key, String title, String start, String end,
        {String location = ''}) =>
    {
      'key': key,
      'calendar_id': key.split('|').first,
      'calendar_name': '工作',
      'account_name': 'iCloud',
      'title': title,
      'all_day': false,
      'start': start,
      'end': end,
      'time_zone': 'Asia/Shanghai',
      'start_date': '',
      'end_date': '',
      'location': location,
      'notes': '',
      'attendees': <Object?>[],
      'recurring': false,
      'recurrence_rule': '',
      'url': '',
    };

final _meeting = _event('CAL-1|EV-9|2026-09-30T01:20:00Z', '项目评审',
    '2026-09-30T01:20:00Z', '2026-09-30T02:00:00Z',
    location: '会议室 3');
final _standup = _event('CAL-1|EV-12|2026-10-08T01:30:00Z', '周会',
    '2026-10-08T01:30:00Z', '2026-10-08T02:00:00Z');
final Map<String, Object?> _holiday = {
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
  'attendees': <Object?>[],
  'recurring': false,
  'recurrence_rule': '',
  'url': '',
};

/// Contact [i] as ContactsReader returns it on iOS. Every contact has the
/// same size, so size-capped batches split at a predictable count.
Map<String, Object?> _contact(int i, {String avatar = ''}) {
  final n = i.toString().padLeft(4, '0');
  return {
    'key': '410FE041-5C4E-48DA-B4DE-00000000$n:ABPerson',
    'display_name': '联系人$n',
    'name': {
      'given': n,
      'middle': '',
      'family': '联系人',
      'prefix': '',
      'suffix': '',
      'nickname': '',
      'phonetic_given': '',
      'phonetic_middle': '',
      'phonetic_family': 'lianxiren',
    },
    'phones': [
      {'value': '+86 139-0000-$n', 'label': 'mobile', 'custom_label': ''},
    ],
    'emails': <Object?>[],
    'addresses': <Object?>[],
    'organizations': <Object?>[],
    'dates': <Object?>[],
    'websites': <Object?>[],
    'social': <Object?>[],
    'relations': <Object?>[],
    'groups': <Object?>[],
    'avatar': avatar,
  };
}

/// A 12 KiB JPEG thumbnail, base64 as ContactsReader sends it (16 KiB).
final _avatar =
    base64Encode(Uint8List(12 << 10)..setAll(0, [0xFF, 0xD8, 0xFF, 0xE0]));

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('phoneSyncDue', () {
    final t0 = DateTime(2026, 9, 30, 9, 20);
    PhoneSyncStatus tried(String? error) =>
        PhoneSyncStatus(lastAttemptAt: t0, error: error);
    bool due(PhoneSyncStatus s, Duration later, {String url = _lan}) =>
        phoneSyncDue(s, t0.add(later), baseUrl: url);

    test('never tried → due', () {
      expect(phoneSyncDue(PhoneSyncStatus.empty, t0, baseUrl: _lan), isTrue);
    });

    test('the clock went back → due', () {
      expect(due(tried(null), const Duration(minutes: -5)), isTrue);
    });

    test('denied → due at once (the user may just have granted it)', () {
      expect(due(tried(PhoneSyncError.denied), Duration.zero), isTrue);
    });

    test('network → after 1 min', () {
      expect(due(tried(PhoneSyncError.network), const Duration(seconds: 30)),
          isFalse);
      expect(due(tried(PhoneSyncError.network), const Duration(seconds: 70)),
          isTrue);
    });

    test('old_node and backup_disabled → after 6 h', () {
      for (final e in [PhoneSyncError.oldNode, PhoneSyncError.backupDisabled]) {
        expect(due(tried(e), const Duration(hours: 5)), isFalse, reason: e);
        expect(due(tried(e), const Duration(hours: 7)), isTrue, reason: e);
      }
    });

    test('relay_not_ready waits 6 h on the relay, not on LAN or 直连', () {
      final s = tried(PhoneSyncError.relayNotReady);
      expect(due(s, const Duration(hours: 5), url: _relay), isFalse);
      expect(due(s, const Duration(hours: 7), url: _relay), isTrue);
      expect(due(s, const Duration(seconds: 1), url: _lan), isTrue);
      expect(due(s, const Duration(seconds: 1), url: _p2p), isTrue);
    });

    test('success and every other error → after 10 min', () {
      for (final e in [
        null,
        PhoneSyncError.server,
        PhoneSyncError.readFailed,
        PhoneSyncError.unauthorized,
        PhoneSyncError.tooLarge,
      ]) {
        expect(due(tried(e), const Duration(minutes: 9)), isFalse,
            reason: '$e');
        expect(due(tried(e), const Duration(minutes: 11)), isTrue,
            reason: '$e');
      }
    });
  });

  group('phoneSyncBatches', () {
    PhoneSyncItem sized(int i, int bytes) =>
        PhoneSyncItem(key: 'k$i', fp: 'f$i', fields: const {}, bytes: bytes);

    test('at most 500 items per batch, order kept', () {
      final items = [for (var i = 0; i < 1201; i++) sized(i, 600)];

      final batches = phoneSyncBatches(items);

      expect(batches.map((b) => b.length).toList(), [500, 500, 201]);
      expect([for (final b in batches) ...b.map((i) => i.key)],
          [for (final i in items) i.key]);
    });

    test('at most ≈ 4 MiB per batch', () {
      final items = [for (var i = 0; i < 5; i++) sized(i, 1536 << 10)];

      expect(phoneSyncBatches(items).map((b) => b.length).toList(), [2, 2, 1]);
    });

    test('exactly 4 MiB still fits in one batch', () {
      final items = [sized(0, 2 << 20), sized(1, 2 << 20)];

      expect(phoneSyncBatches(items).map((b) => b.length).toList(), [2]);
    });

    test('an item over the cap goes alone', () {
      final items = [sized(0, 1000), sized(1, 5 << 20), sized(2, 1000)];

      expect(
          phoneSyncBatches(items)
              .map((b) => [for (final i in b) i.key])
              .toList(),
          [
            ['k0'],
            ['k1'],
            ['k2'],
          ]);
    });

    test('nothing to send → no batches', () {
      expect(phoneSyncBatches(const []), isEmpty);
    });
  });

  group('PhoneSyncSettings', () {
    setUp(() => SharedPreferences.setMockInitialValues({}));

    test('toggles default off and live under phone_sync_*_enabled', () async {
      const s = PhoneSyncSettings();
      expect(await s.isEnabled(PhoneDataKind.calendar), isFalse);

      await s.setEnabled(PhoneDataKind.contacts, true);

      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getBool('phone_sync_contacts_enabled'), isTrue);
      expect(prefs.getBool('phone_sync_calendar_enabled'), isNull);
      expect(await s.isEnabled(PhoneDataKind.contacts), isTrue);
    });

    test('status is JSON under phone_sync_status_* and reads back', () async {
      const s = PhoneSyncSettings();
      final ok = DateTime(2026, 9, 30, 9, 20);
      final tried = DateTime(2026, 9, 30, 9, 40);

      await s.saveStatus(
          PhoneDataKind.calendar,
          PhoneSyncStatus(
              lastSuccessAt: ok,
              lastAttemptAt: tried,
              count: 8342,
              error: PhoneSyncError.network));

      final prefs = await SharedPreferences.getInstance();
      expect(jsonDecode(prefs.getString('phone_sync_status_calendar')!), {
        'last_success_at': ok.millisecondsSinceEpoch,
        'last_attempt_at': tried.millisecondsSinceEpoch,
        'count': 8342,
        'error': 'network',
      });
      final back = await s.status(PhoneDataKind.calendar);
      expect(back.lastSuccessAt, ok);
      expect(back.lastAttemptAt, tried);
      expect(back.count, 8342);
      expect(back.error, PhoneSyncError.network);
      expect((await s.status(PhoneDataKind.contacts)).lastAttemptAt, isNull);
    });

    test('a corrupt status reads as empty', () async {
      SharedPreferences.setMockInitialValues(
          {'phone_sync_status_contacts': '{"last_success_at":'});

      final st = await const PhoneSyncSettings().status(PhoneDataKind.contacts);

      expect(st.lastSuccessAt, isNull);
      expect(st.count, 0);
      expect(st.error, isNull);
    });

    test('copyWith keeps what it is not given; clearError drops the error', () {
      final st = PhoneSyncStatus(
          lastSuccessAt: DateTime(2026, 9, 30),
          count: 612,
          error: PhoneSyncError.denied);

      final tried = st.copyWith(lastAttemptAt: DateTime(2026, 9, 30, 8));
      expect(tried.lastSuccessAt, DateTime(2026, 9, 30));
      expect(tried.count, 612);
      expect(tried.error, PhoneSyncError.denied);
      expect(st.copyWith(clearError: true).error, isNull);
    });

    test('every error code has its own text', () {
      expect(phoneSyncErrorText(PhoneSyncError.denied), '未授权，请到系统设置里打开');
      expect(phoneSyncErrorText(PhoneSyncError.readFailed), '读取失败，详情见运行日志');
      expect(phoneSyncErrorText(PhoneSyncError.oldNode), '请更新桌面端，更新后点“立即同步”');
      expect(phoneSyncErrorText(PhoneSyncError.relayNotReady),
          '中转暂不支持，连上家里的 Wi-Fi 后会自动同步');
      expect(phoneSyncErrorText(PhoneSyncError.unauthorized), '登录已过期，请重新登录');
      expect(phoneSyncErrorText(PhoneSyncError.backupDisabled),
          '电脑上关闭了手机备份，打开后点“立即同步”');
      expect(phoneSyncErrorText(PhoneSyncError.tooLarge), '数据太大，存储节点拒收');
      expect(phoneSyncErrorText(PhoneSyncError.network), '连不上存储节点，稍后自动重试');
      expect(phoneSyncErrorText(PhoneSyncError.server), '存储节点出错，稍后自动重试');
      expect(phoneSyncErrorText('teapot'), '同步失败');
    });
  });

  group('PhoneSyncService', () {
    late DateTime clock;
    late _SyncNode node;
    late _Reader calendar;
    late _Reader contacts;
    const settings = PhoneSyncSettings();

    PhoneSyncService service(
            {Map<String, _SyncNode> byUrl = const {},
            PhoneSyncSettings prefs = settings}) =>
        PhoneSyncService(
          calendar: calendar,
          contacts: contacts,
          settings: prefs,
          now: () => clock,
          offload: phoneSyncInline,
          clientFor: (url, id) {
            final dio = Dio(BaseOptions(baseUrl: url))
              ..httpClientAdapter = byUrl[url] ?? node;
            return PhoneSyncClient.withDio(dio,
                deviceId: id, offload: phoneSyncInline);
          },
        );

    setUp(() {
      SharedPreferences.setMockInitialValues({
        'phone_sync_calendar_enabled': true,
        'phone_sync_contacts_enabled': true,
      });
      clock = DateTime(2026, 9, 30, 9, 20);
      node = _SyncNode();
      calendar = _Reader([_meeting, _holiday]);
      contacts = _Reader([_contact(1)]);
    });

    test('first sync: manifest, then the records the node asks for', () async {
      final svc = service();
      var bumps = 0;
      svc.revision.addListener(() => bumps++);

      await svc.syncIfDue(_lan, deviceId: _deviceId);

      expect(node.paths, [
        '/api/calendar/manifest',
        '/api/calendar/items',
        '/api/contacts/manifest',
        '/api/contacts/items',
      ]);
      expect(node.stored['calendar'], {
        _meeting['key']: fingerprintOf(_meeting),
        _holiday['key']: fingerprintOf(_holiday),
      });
      final st = await settings.status(PhoneDataKind.calendar);
      expect(st.error, isNull);
      expect(st.count, 2);
      expect(st.lastSuccessAt, clock);
      expect(st.lastAttemptAt, clock);
      expect((await settings.status(PhoneDataKind.contacts)).count, 1);
      expect(calendar.prompts, [false], reason: 'launch sync never prompts');
      expect(bumps, 4, reason: 'start and end of each kind');
      expect(svc.isRunning(PhoneDataKind.calendar), isFalse);
    });

    test('uploads only new and changed records, in read order', () async {
      await settings.setEnabled(PhoneDataKind.contacts, false);
      // The node has the holiday as it is, and an older copy of the meeting
      // (another room). The stand-up is new.
      node.stored['calendar']!
        ..[_holiday['key'] as String] = fingerprintOf(_holiday)
        ..[_meeting['key'] as String] =
            fingerprintOf({..._meeting, 'location': '会议室 2'});
      calendar.records = [_meeting, _standup, _holiday];

      await service().syncIfDue(_lan, deviceId: _deviceId);

      // The node's need is sorted (EV-12 before EV-9); the upload keeps the
      // phone's order.
      expect(node.itemBatches, [
        [_meeting['key'], _standup['key']],
      ]);
      // The phone's own count. The manifest's total is 2 here: the node held
      // two of the three rows when it answered.
      expect((await settings.status(PhoneDataKind.calendar)).count, 3);
    });

    test('splits uploads at 500 items', () async {
      await settings.setEnabled(PhoneDataKind.calendar, false);
      contacts.records = [for (var i = 0; i < 1201; i++) _contact(i)];

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(node.itemBatches.map((b) => b.length).toList(), [500, 500, 201]);
      expect(node.stored['contacts'], hasLength(1201));
    });

    test('splits avatar-heavy uploads at ≈ 4 MiB', () async {
      await settings.setEnabled(PhoneDataKind.calendar, false);
      contacts.records = [
        for (var i = 0; i < 300; i++) _contact(i, avatar: _avatar)
      ];
      final fit =
          phoneSyncBatchMaxBytes ~/ PhoneSyncItem.of(contacts.records[0]).bytes;
      expect(fit, lessThan(300), reason: 'the size cap, not the count, binds');

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(node.itemBatches.map((b) => b.length).toList(), [fit, 300 - fit]);
    });

    test('a run cut off mid-upload resumes with only the rest', () async {
      await settings.setEnabled(PhoneDataKind.calendar, false);
      contacts.records = [for (var i = 0; i < 1201; i++) _contact(i)];
      node.dropItemsCall = 1; // the tunnel breaks during the second batch
      final svc = service();

      await svc.syncIfDue(_relay, deviceId: _deviceId);

      var st = await settings.status(PhoneDataKind.contacts);
      expect(st.error, PhoneSyncError.network);
      expect(st.lastSuccessAt, isNull);
      expect(node.stored['contacts'], hasLength(500));

      clock = clock.add(const Duration(minutes: 2));
      node.itemBatches.clear();
      await svc.syncIfDue(_relay, deviceId: _deviceId);

      expect(node.itemBatches.map((b) => b.length).toList(), [500, 201]);
      expect(node.itemBatches.first.first, _contact(500)['key']);
      expect(node.stored['contacts'], hasLength(1201));
      st = await settings.status(PhoneDataKind.contacts);
      expect(st.error, isNull);
      expect(st.count, 1201);
    });

    test('no access: no read, no manifest, denied saved; contacts still sync',
        () async {
      calendar.answer = PhoneDataAccess.denied;

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(calendar.reads, 0);
      expect(node.paths, ['/api/contacts/manifest', '/api/contacts/items']);
      expect((await settings.status(PhoneDataKind.calendar)).error,
          PhoneSyncError.denied);
    });

    test('a read error: no manifest, read_failed saved; contacts still sync',
        () async {
      // Android's calendar provider failed mid-query; the plugin turns its
      // UNKNOWN_ERROR into this.
      calendar.readError = const dcp.DeviceCalendarException(
          errorCode: dcp.DeviceCalendarError.unknown,
          message: 'Failed to query events: database disk image is malformed '
              '(code 11 SQLITE_CORRUPT[11])');

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(node.paths, ['/api/contacts/manifest', '/api/contacts/items']);
      expect((await settings.status(PhoneDataKind.calendar)).error,
          PhoneSyncError.readFailed);
      expect((await settings.status(PhoneDataKind.contacts)).error, isNull);
    });

    test('an access check that throws is a read error too', () async {
      // A plugin missing from the engine: neither reader catches this.
      calendar.accessError = MissingPluginException(
          'No implementation found for method hasPermissions on channel '
          'device_calendar_plus_ios');

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(calendar.reads, 0);
      expect(node.paths, ['/api/contacts/manifest', '/api/contacts/items']);
      expect((await settings.status(PhoneDataKind.calendar)).error,
          PhoneSyncError.readFailed);
    });

    test('a kind that fails outright does not stop the other', () async {
      final svc = service(prefs: const _CalendarPrefsDown());

      await svc.syncIfDue(_lan, deviceId: _deviceId);

      expect(calendar.reads, 0);
      expect(svc.isRunning(PhoneDataKind.calendar), isFalse);
      expect(node.paths, ['/api/contacts/manifest', '/api/contacts/items']);
      expect((await settings.status(PhoneDataKind.contacts)).count, 1);
    });

    test('a network failure on a stale URL retries after 1 min on the new one',
        () async {
      final deadP2p = _SyncNode()..refuse = true;
      final svc = service(byUrl: {_p2p: deadP2p});

      await svc.syncIfDue(_p2p, deviceId: _deviceId);
      expect((await settings.status(PhoneDataKind.calendar)).error,
          PhoneSyncError.network);

      clock = clock.add(const Duration(seconds: 30));
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      expect(node.paths, isEmpty, reason: 'still inside the 1-min floor');

      clock = clock.add(const Duration(seconds: 90));
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      expect(node.paths, contains('/api/calendar/manifest'));
      expect(node.paths, contains('/api/contacts/manifest'));
      expect((await settings.status(PhoneDataKind.calendar)).error, isNull);
    });

    test('after a success the next launch sync waits 10 min', () async {
      final svc = service();
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      node.paths.clear();

      clock = clock.add(const Duration(minutes: 9));
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      expect(node.paths, isEmpty);

      clock = clock.add(const Duration(minutes: 2));
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      // Nothing changed on the phone, so no items go up.
      expect(node.paths, ['/api/calendar/manifest', '/api/contacts/manifest']);
    });

    test('a failed attempt keeps the last success and count', () async {
      final svc = service();
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      final ok = await settings.status(PhoneDataKind.calendar);

      clock = clock.add(const Duration(minutes: 30));
      node.down = 503;
      await svc.syncIfDue(_lan, deviceId: _deviceId);

      final st = await settings.status(PhoneDataKind.calendar);
      expect(st.error, PhoneSyncError.network);
      expect(st.lastAttemptAt, clock);
      expect(st.lastSuccessAt, ok.lastSuccessAt);
      expect(st.count, 2);
    });

    test('a captive portal page is a server error, not a success', () async {
      final svc = service();
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      final ok = await settings.status(PhoneDataKind.contacts);

      clock = clock.add(const Duration(minutes: 30));
      node.portal = _portalPage; // on a hotel's Wi-Fi now
      await svc.syncIfDue(_lan, deviceId: _deviceId);

      final st = await settings.status(PhoneDataKind.contacts);
      expect(st.error, PhoneSyncError.server);
      expect(st.lastAttemptAt, clock);
      expect(st.lastSuccessAt, ok.lastSuccessAt);
      expect(st.count, 1);
    });

    test('a reply the phone cannot parse is saved as server', () async {
      await settings.setEnabled(PhoneDataKind.contacts, false);
      node.needAsObjects = true;

      await service().syncIfDue(_lan, deviceId: _deviceId);

      expect(node.itemBatches, isEmpty);
      final st = await settings.status(PhoneDataKind.calendar);
      expect(st.error, PhoneSyncError.server);
      expect(st.lastAttemptAt, clock);
    });

    test('an old node holds launch sync for 6 h; 立即同步 goes through', () async {
      node.old = true;
      final svc = service();
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      expect((await settings.status(PhoneDataKind.contacts)).error,
          PhoneSyncError.oldNode);
      node.paths.clear();

      clock = clock.add(const Duration(hours: 5));
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      expect(node.paths, isEmpty);

      node.old = false; // the desktop app was updated
      await svc.syncNow(_lan, deviceId: _deviceId);
      expect(node.paths, contains('/api/calendar/manifest'));
      expect((await settings.status(PhoneDataKind.calendar)).error, isNull);
      expect((await settings.status(PhoneDataKind.contacts)).error, isNull);
    });

    test('立即同步 ignores the 10-min wait', () async {
      final svc = service();
      await svc.syncIfDue(_lan, deviceId: _deviceId);
      node.paths.clear();

      clock = clock.add(const Duration(seconds: 5));
      await svc.syncNow(_lan, deviceId: _deviceId);

      expect(node.paths, ['/api/calendar/manifest', '/api/contacts/manifest']);
    });

    test('a disabled kind or a missing device id sends nothing', () async {
      await settings.setEnabled(PhoneDataKind.contacts, false);
      final svc = service();

      await svc.syncNow(_lan, deviceId: null);
      await svc.syncNow(_lan, deviceId: '');
      expect(node.paths, isEmpty);
      expect(calendar.reads, 0);

      await svc.syncNow(_lan, deviceId: _deviceId);
      expect(node.paths, ['/api/calendar/manifest', '/api/calendar/items']);
      expect(contacts.reads, 0);
    });

    test('two triggers at once run one sync per kind', () async {
      final svc = service();

      await Future.wait([
        svc.syncIfDue(_lan, deviceId: _deviceId),
        svc.syncIfDue(_lan, deviceId: _deviceId),
      ]);

      expect(calendar.reads, 1);
      expect(contacts.reads, 1);
      expect(node.paths.where((p) => p.endsWith('/manifest')).toList()..sort(),
          ['/api/calendar/manifest', '/api/contacts/manifest']);
    });

    test('toggle on prompts; a refusal keeps it on and records denied',
        () async {
      SharedPreferences.setMockInitialValues({});
      calendar.answer = PhoneDataAccess.denied;
      final svc = service();
      var bumps = 0;
      svc.revision.addListener(() => bumps++);

      expect(await svc.enable(PhoneDataKind.calendar), PhoneDataAccess.denied);
      expect(calendar.prompts, [true]);
      expect(await settings.isEnabled(PhoneDataKind.calendar), isTrue);
      expect((await settings.status(PhoneDataKind.calendar)).error,
          PhoneSyncError.denied);
      expect(bumps, 1);

      calendar.answer = PhoneDataAccess.granted; // allowed in 设置 → 隐私
      expect(await svc.enable(PhoneDataKind.calendar), PhoneDataAccess.granted);
      expect((await settings.status(PhoneDataKind.calendar)).error, isNull);

      await svc.disable(PhoneDataKind.calendar);
      expect(await settings.isEnabled(PhoneDataKind.calendar), isFalse);
      expect(bumps, 3);

      await svc.openSettings(PhoneDataKind.calendar);
      expect(calendar.opened, 1);
      expect(svc.readerFor(PhoneDataKind.contacts), same(contacts));
    });

    test('toggle on leaves an error that access does not fix', () async {
      await settings.setEnabled(PhoneDataKind.contacts, false);
      await settings.saveStatus(PhoneDataKind.contacts,
          PhoneSyncStatus(lastAttemptAt: clock, error: PhoneSyncError.oldNode));

      expect(await service().enable(PhoneDataKind.contacts),
          PhoneDataAccess.granted);

      expect(await settings.isEnabled(PhoneDataKind.contacts), isTrue);
      expect((await settings.status(PhoneDataKind.contacts)).error,
          PhoneSyncError.oldNode);
    });

    test('works with the default Isolate.run offload', () async {
      // The records cross to another isolate for fingerprints, and the
      // bodies for gzip; both must be sendable.
      final svc = PhoneSyncService(
        calendar: calendar,
        contacts: contacts,
        now: () => clock,
        clientFor: (url, id) => PhoneSyncClient.withDio(
            Dio(BaseOptions(baseUrl: url))..httpClientAdapter = node,
            deviceId: id),
      );

      await svc.syncNow(_lan, deviceId: _deviceId);

      expect(node.stored['calendar'], {
        _meeting['key']: fingerprintOf(_meeting),
        _holiday['key']: fingerprintOf(_holiday),
      });
      expect((await settings.status(PhoneDataKind.contacts)).count, 1);
    });
  });
}
