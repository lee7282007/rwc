import 'dart:convert';
import 'dart:isolate';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/phone_sync_fingerprint.dart';
import 'package:rwc_app/services/phone_sync_models.dart';

/// A timed meeting as CalendarReader builds it (no 'fp').
Map<String, Object?> meetingRecord() => {
      'key':
          'B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11|B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11:6F3C1A2B-4D5E-4F60-8172-93A4B5C6D7E8|2026-09-30T01:20:00Z',
      'calendar_id': 'B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11',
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
    };

/// A contact as ContactsReader builds it (no 'fp').
Map<String, Object?> heWeiRecord() => {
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
      'emails': [],
      'addresses': [],
      'organizations': [],
      'dates': [
        {
          'year': 1990,
          'month': 2,
          'day': 29,
          'label': 'birthday',
          'custom_label': '',
        },
      ],
      'websites': [],
      'social': [],
      'relations': [],
      'groups': ['同事'],
      'avatar': '/9j/4AAQSkZJRg==',
    };

/// Counts runs of work handed to an offload, per isolate.
var offloadRuns = 0;

void main() {
  group('canonicalJson', () {
    test('sorts keys, keeps list order, no whitespace, CJK as UTF-8', () {
      final canon = canonicalJson({
        'b': 1,
        'a': [true, null, '中'],
      });
      expect(canon, '{"a":[true,null,"中"],"b":1}');
      expect(
          fingerprintOf({
            'b': 1,
            'a': [true, null, '中'],
          }),
          '1a9069ffc43cdce7bcfc870d0d0da23c77af96dedb4adf639460a3553cf12022');
    });

    test('doubles and non-string keys are refused', () {
      expect(() => canonicalJson({'lat': 39.9}), throwsArgumentError);
      expect(() => canonicalJson({1: 'a'}), throwsArgumentError);
    });
  });

  group('fingerprintOf', () {
    test('matches the contract vector', () {
      expect(
          fingerprintOf({
            'title': '项目评审',
            'key': 'cal-1|ev-1|2026-09-30T01:20:00Z',
            'all_day': false,
          }),
          '8305570d53557519f8d93956f01c2ab195d51106919783cedd415af1ddbbdcf9');
    });

    test('does not depend on key order, at any depth', () {
      final a = meetingRecord();
      final reversed = <String, Object?>{
        for (final k in a.keys.toList().reversed) k: a[k],
      };
      reversed['attendees'] = [
        {
          'role': 'required',
          'status': 'accepted',
          'email': 'hewei@example.com',
          'name': '何伟',
        },
      ];
      expect(fingerprintOf(reversed), fingerprintOf(a));
    });

    test('ignores fp but sees every other field', () {
      final a = meetingRecord();
      expect(fingerprintOf({...a, 'fp': 'stale'}), fingerprintOf(a));
      expect(fingerprintOf({...a, 'notes': '带上周报。'}), isNot(fingerprintOf(a)));
      expect(fingerprintOf({...a, 'key': '${a['key']}x'}),
          isNot(fingerprintOf(a)));
    });
  });

  group('PhoneSyncItem', () {
    test('of: fp is fingerprintOf and bytes is the canonical length + 80', () {
      for (final f in [meetingRecord(), heWeiRecord()]) {
        final item = PhoneSyncItem.of(f);
        expect(item.key, f['key']);
        expect(item.fp, fingerprintOf(f));
        expect(item.fp, matches(RegExp(r'^[0-9a-f]{64}$')));
        expect(item.bytes, utf8.encode(canonicalJson(f)).length + 80);
        expect(item.manifestEntry(), {'key': f['key'], 'fp': item.fp});
        expect(item.toJson(), {...f, 'fp': item.fp});
      }
    });

    test('bytes counts UTF-8, not characters', () {
      final item = PhoneSyncItem.of({'key': 'k', 'title': '国庆节'});
      // {"key":"k","title":"国庆节"} is 22 ASCII bytes + 3 × 3 bytes.
      expect(item.bytes, 31 + 80);
    });

    test('buildSyncItems keeps order', () {
      final items = buildSyncItems([heWeiRecord(), meetingRecord()]);
      expect(items.map((i) => i.key), [
        heWeiRecord()['key'],
        meetingRecord()['key'],
      ]);
    });

    test('records survive Isolate.run and come back as the same items',
        () async {
      // The service's default offload is this tear-off.
      final PhoneSyncOffload offload = Isolate.run;
      final records = [meetingRecord(), heWeiRecord()];
      final inline = buildSyncItems(records);
      final off = await buildSyncItemsOff(records, offload);
      expect(off.map((i) => [i.key, i.fp, i.bytes]),
          inline.map((i) => [i.key, i.fp, i.bytes]));
      expect(off.map((i) => i.fields), records);
    });

    test('phoneSyncInline runs the work on the calling isolate', () async {
      final before = offloadRuns;
      await phoneSyncInline(() => offloadRuns++);
      expect(offloadRuns, before + 1);
      // Another isolate increments its own copy of the global.
      await Isolate.run(() => offloadRuns++);
      expect(offloadRuns, before + 1);

      final items = await buildSyncItemsOff([heWeiRecord()], phoneSyncInline);
      expect(items.single.fp, fingerprintOf(heWeiRecord()));
    });
  });

  group('stamps', () {
    test('utcStamp: UTC, seconds, no millis', () {
      expect(utcStamp(DateTime.utc(2026, 9, 30, 1, 20, 5, 999)),
          '2026-09-30T01:20:05Z');
      // The plugin hands out local DateTimes.
      expect(utcStamp(DateTime.utc(2026, 9, 30, 1, 20).toLocal()),
          '2026-09-30T01:20:00Z');
    });

    test('ymd: the local calendar date', () {
      // Under TZ=Asia/Shanghai this local midnight is 2026-09-30T16:00Z, so
      // a ymd that reads the UTC date fails here.
      expect(ymd(DateTime(2026, 10, 1)), '2026-10-01');
      expect(ymd(DateTime(2026, 3, 7, 23, 59, 59)), '2026-03-07');
    });
  });

  test('kinds name their URL segment', () {
    expect(PhoneDataKind.calendar.pathSegment, 'calendar');
    expect(PhoneDataKind.contacts.pathSegment, 'contacts');
  });
}
