import 'dart:isolate';

import 'package:device_calendar_plus/device_calendar_plus.dart' as dcp;
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/calendar_reader.dart';
import 'package:rwc_app/services/phone_sync_models.dart';

// EventKit identifiers look like this: calendars are UUIDs, events are
// "<calendar item uuid>:<uuid>".
const workCalId = 'B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11';
const holidayCalId = 'C2F8B5E3-7D20-4A8C-8F2B-4E6D3C9A1B22';
const birthdaysCalId = 'D3A9C6F4-8E31-4B9D-9A3C-5F7E4DAB2C33';
const reviewId =
    'B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11:6F3C1A2B-4D5E-4F60-8172-93A4B5C6D7E8';
const weeklyId =
    'B1E7A4D2-6C1F-4F7B-9E1A-3D5C2B8F0A11:0A1B2C3D-4E5F-4607-8293-A4B5C6D7E8F9';
const nationalDayId =
    'C2F8B5E3-7D20-4A8C-8F2B-4E6D3C9A1B22:7E8F9A0B-1C2D-4E3F-9061-728394A5B6C7';

const work = dcp.Calendar(
    id: workCalId,
    name: '工作',
    colorHex: '#1BADF8',
    readOnly: false,
    accountName: 'iCloud',
    accountType: 'caldav');
const holidays = dcp.Calendar(
    id: holidayCalId,
    name: '中国节假日',
    readOnly: true,
    accountName: '订阅日历',
    accountType: 'subscribed');
const birthdays = dcp.Calendar(
    id: birthdaysCalId,
    name: '生日',
    readOnly: true,
    accountName: '其他',
    accountType: 'birthdays');

const eventWireKeys = {
  'key',
  'calendar_id',
  'calendar_name',
  'account_name',
  'title',
  'all_day',
  'start',
  'end',
  'time_zone',
  'start_date',
  'end_date',
  'location',
  'notes',
  'attendees',
  'recurring',
  'recurrence_rule',
  'url',
};

/// An event as device_calendar_plus hands it out: local DateTimes; an all-day
/// event runs from local midnight of its first day to local midnight of the
/// day after its last; a recurring occurrence's instanceId is
/// `<eventId>@<start millis>`.
dcp.Event calEvent({
  required String calendarId,
  required String eventId,
  required String title,
  required DateTime start,
  required DateTime end,
  bool allDay = false,
  String? timeZone,
  String? location,
  String? notes,
  List<dcp.Attendee>? attendees,
  String? rrule,
  bool? recurring,
  String? url,
}) {
  final isRecurring = recurring ?? rrule != null;
  return dcp.Event(
    eventId: eventId,
    instanceId:
        isRecurring ? '$eventId@${start.millisecondsSinceEpoch}' : eventId,
    calendarId: calendarId,
    title: title,
    description: notes,
    location: location,
    startDate: start,
    endDate: end,
    isAllDay: allDay,
    availability:
        allDay ? dcp.EventAvailability.free : dcp.EventAvailability.busy,
    status: dcp.EventStatus.confirmed,
    timeZone: timeZone,
    isRecurring: isRecurring,
    recurrenceRule:
        rrule == null ? null : dcp.RecurrenceRule.fromRruleString(rrule),
    attendees: attendees,
    url: url,
  );
}

/// 项目评审, 2026-09-30 09:20–10:00 in Beijing, whatever zone the test runs in.
dcp.Event reviewMeeting() => calEvent(
      calendarId: workCalId,
      eventId: reviewId,
      title: '项目评审',
      start: DateTime.utc(2026, 9, 30, 1, 20).toLocal(),
      end: DateTime.utc(2026, 9, 30, 2).toLocal(),
      timeZone: 'Asia/Shanghai',
      location: '会议室 3',
      notes: '带上周报',
      url: 'https://meeting.tencent.com/dm/8Kq2xYz3',
      attendees: const [
        // iOS keeps an attendee without a mailto: URL, with no email. Two of
        // them, in the wrong order, so the name tie-break is exercised.
        dcp.Attendee(
            name: '王芳',
            role: dcp.AttendeeRole.required,
            status: dcp.AttendeeStatus.pending),
        dcp.Attendee(
            name: '杨云鹏',
            emailAddress: 'yangyunpeng@example.com',
            role: dcp.AttendeeRole.optional,
            status: dcp.AttendeeStatus.tentative),
        dcp.Attendee(
            name: '何伟',
            emailAddress: 'hewei@example.com',
            role: dcp.AttendeeRole.required,
            status: dcp.AttendeeStatus.accepted),
        dcp.Attendee(
            name: '会议室 3',
            role: dcp.AttendeeRole.nonParticipant,
            status: dcp.AttendeeStatus.none),
      ],
    );

/// 国庆节, all day 2026-10-01 … 10-07.
dcp.Event nationalDay() => calEvent(
      calendarId: holidayCalId,
      eventId: nationalDayId,
      title: '国庆节',
      start: DateTime(2026, 10, 1),
      end: DateTime(2026, 10, 8),
      allDay: true,
    );

/// Like the plugin: events overlapping [start, end) in the given calendars
/// (all calendars when the list is empty). An event crossing a segment edge
/// comes back from both segments.
class FakeCalendarSource implements CalendarSource {
  FakeCalendarSource({
    this.status = dcp.CalendarPermissionStatus.granted,
    this.afterRequest = dcp.CalendarPermissionStatus.granted,
    this.calendars = const [work, birthdays, holidays],
    this.events = const [],
    this.permissionError,
  });

  dcp.CalendarPermissionStatus status;
  final dcp.CalendarPermissionStatus afterRequest;
  final List<dcp.Calendar> calendars;
  final List<dcp.Event> events;
  final Object? permissionError;
  final List<String> calls = [];
  final List<(DateTime, DateTime, List<String>)> segments = [];

  @override
  Future<dcp.CalendarPermissionStatus> hasPermissions() async {
    calls.add('has');
    if (permissionError != null) throw permissionError!;
    return status;
  }

  @override
  Future<dcp.CalendarPermissionStatus> requestPermissions() async {
    calls.add('request');
    return status = afterRequest;
  }

  @override
  Future<void> openAppSettings() async => calls.add('settings');

  @override
  Future<List<dcp.Calendar>> listCalendars() async {
    calls.add('calendars');
    return calendars;
  }

  @override
  Future<List<dcp.Event>> listEvents(
      DateTime start, DateTime end, List<String> calendarIds) async {
    calls.add('events');
    segments.add((start, end, calendarIds));
    return [
      for (final e in events)
        if ((calendarIds.isEmpty || calendarIds.contains(e.calendarId)) &&
            e.startDate.isBefore(end) &&
            (!e.startDate.isBefore(start) || e.endDate.isAfter(start)))
          e,
    ];
  }
}

void main() {
  group('eventFields', () {
    test('timed: UTC instants, time zone, sorted attendees, no fp', () {
      final f = eventFields(reviewMeeting(), work);
      expect(f, {
        'key': '$workCalId|$reviewId|2026-09-30T01:20:00Z',
        'calendar_id': workCalId,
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
          // No email sorts first; then by name ('会' U+4F1A < '王' U+738B).
          {
            'name': '会议室 3',
            'email': '',
            'status': 'none',
            'role': 'nonParticipant',
          },
          {
            'name': '王芳',
            'email': '',
            'status': 'pending',
            'role': 'required',
          },
          {
            'name': '何伟',
            'email': 'hewei@example.com',
            'status': 'accepted',
            'role': 'required',
          },
          {
            'name': '杨云鹏',
            'email': 'yangyunpeng@example.com',
            'status': 'tentative',
            'role': 'optional',
          },
        ],
        'recurring': false,
        'recurrence_rule': '',
        'url': 'https://meeting.tencent.com/dm/8Kq2xYz3',
      });
      expect(f.containsKey('fp'), isFalse);
    });

    test('timed without a zone (iOS floating event) sends an empty zone', () {
      final e = calEvent(
          calendarId: workCalId,
          eventId: reviewId,
          title: '晨跑',
          start: DateTime(2026, 10, 2, 6, 30),
          end: DateTime(2026, 10, 2, 7, 15));
      final f = eventFields(e, work);
      expect(f['time_zone'], '');
      expect(f['start'], utcStamp(DateTime(2026, 10, 2, 6, 30)));
      expect(f['location'], '');
      expect(f['notes'], '');
      expect(f['url'], '');
      expect(f['attendees'], isEmpty);
    });

    test('all-day: the exclusive plugin end becomes the inclusive last day',
        () {
      // Under TZ=Asia/Shanghai local midnight is 16:00Z the day before, so
      // dates read from the UTC instant would be off by one here.
      final f = eventFields(nationalDay(), holidays);
      expect(f['key'], '$holidayCalId|$nationalDayId|2026-10-01');
      expect(f['all_day'], true);
      expect(f['start_date'], '2026-10-01');
      expect(f['end_date'], '2026-10-07');
      expect(f['start'], '');
      expect(f['end'], '');
      expect(f['time_zone'], '');
      expect(f['account_name'], '订阅日历');
    });

    test('all-day: one day, zero length, and an end that is not midnight', () {
      Map<String, Object?> allDay(DateTime start, DateTime end) => eventFields(
          calEvent(
              calendarId: holidayCalId,
              eventId: nationalDayId,
              title: '中秋节',
              start: start,
              end: end,
              allDay: true),
          holidays);

      final oneDay = allDay(DateTime(2026, 9, 25), DateTime(2026, 9, 26));
      expect([oneDay['start_date'], oneDay['end_date']],
          ['2026-09-25', '2026-09-25']);

      // Android can return a zero-length all-day row.
      final zero = allDay(DateTime(2026, 9, 25), DateTime(2026, 9, 25));
      expect(
          [zero['start_date'], zero['end_date']], ['2026-09-25', '2026-09-25']);

      final lateEnd =
          allDay(DateTime(2026, 10, 1), DateTime(2026, 10, 7, 23, 59, 59));
      expect([lateEnd['start_date'], lateEnd['end_date']],
          ['2026-10-01', '2026-10-07']);
    });

    test('recurring: occurrences share the series id, not the key', () {
      dcp.Event monday(DateTime start, {String? rrule, bool? recurring}) =>
          calEvent(
            calendarId: workCalId,
            eventId: weeklyId,
            title: '周会',
            start: start,
            end: start.add(const Duration(hours: 1)),
            timeZone: 'Asia/Shanghai',
            rrule: rrule,
            recurring: recurring,
          );

      final first = eventFields(
          monday(DateTime.utc(2026, 10, 5, 1).toLocal(),
              rrule: 'FREQ=WEEKLY;BYDAY=MO'),
          work);
      final second = eventFields(
          monday(DateTime.utc(2026, 10, 12, 1).toLocal(),
              rrule: 'FREQ=WEEKLY;BYDAY=MO'),
          work);
      expect(first['key'], '$workCalId|$weeklyId|2026-10-05T01:00:00Z');
      expect(second['key'], '$workCalId|$weeklyId|2026-10-12T01:00:00Z');
      expect(first['recurring'], true);
      expect(first['recurrence_rule'], 'FREQ=WEEKLY;BYDAY=MO');

      // A rule the plugin can't parse arrives as recurring with no rule.
      final unparsed = eventFields(
          monday(DateTime.utc(2026, 10, 5, 1).toLocal(), recurring: true),
          work);
      expect(unparsed['recurring'], true);
      expect(unparsed['recurrence_rule'], '');
    });
  });

  group('calendarAccessOf', () {
    test('only full access may read', () {
      expect(calendarAccessOf(dcp.CalendarPermissionStatus.granted),
          PhoneDataAccess.granted);
      expect(calendarAccessOf(dcp.CalendarPermissionStatus.notDetermined),
          PhoneDataAccess.notDetermined);
      for (final s in [
        dcp.CalendarPermissionStatus.denied,
        dcp.CalendarPermissionStatus.restricted,
        dcp.CalendarPermissionStatus.writeOnly,
      ]) {
        expect(calendarAccessOf(s), PhoneDataAccess.denied, reason: '$s');
      }
    });
  });

  group('CalendarReader.access', () {
    test('asks the system only when not yet asked and prompt is set', () async {
      final source = FakeCalendarSource(
          status: dcp.CalendarPermissionStatus.notDetermined);
      final reader = CalendarReader(source: source);
      expect(await reader.access(prompt: false), PhoneDataAccess.notDetermined);
      expect(source.calls, ['has']);
      expect(await reader.access(prompt: true), PhoneDataAccess.granted);
      expect(source.calls, ['has', 'has', 'request']);
    });

    test('denied stays denied: no prompt and nothing read', () async {
      final source =
          FakeCalendarSource(status: dcp.CalendarPermissionStatus.denied);
      final reader = CalendarReader(source: source);
      expect(await reader.access(prompt: true), PhoneDataAccess.denied);
      expect(source.calls, ['has']);
    });

    test('add-events-only access counts as denied', () async {
      final source =
          FakeCalendarSource(status: dcp.CalendarPermissionStatus.writeOnly);
      expect(await CalendarReader(source: source).access(prompt: true),
          PhoneDataAccess.denied);
      expect(source.calls, ['has']);
    });

    test('a plugin error (usage description missing) is denied', () async {
      final source = FakeCalendarSource(
          permissionError: const dcp.DeviceCalendarException(
              errorCode: dcp.DeviceCalendarError.permissionsNotDeclared,
              message: 'NSCalendarsFullAccessUsageDescription is missing'));
      expect(await CalendarReader(source: source).access(prompt: true),
          PhoneDataAccess.denied);
    });

    test('openSettings opens the app settings', () async {
      final source = FakeCalendarSource();
      await CalendarReader(source: source).openSettings();
      expect(source.calls, ['settings']);
    });
  });

  group('CalendarReader.readAll', () {
    test('one call per calendar year, 2000 to a year from now', () async {
      final source = FakeCalendarSource();
      final now = DateTime(2026, 9, 30, 10);
      await CalendarReader(source: source, now: () => now).readAll();

      expect(source.segments, hasLength(28));
      expect(source.segments.first.$1, DateTime(2000));
      expect(source.segments.first.$2, DateTime(2001));
      expect(source.segments[26].$1, DateTime(2026));
      expect(source.segments[26].$2, DateTime(2027));
      expect(source.segments.last.$1, DateTime(2027));
      expect(source.segments.last.$2, DateTime(2027, 9, 30, 10));
      for (final s in source.segments) {
        expect(s.$3, [workCalId, holidayCalId]);
      }
    });

    test('a segment that would be empty is not requested', () async {
      final source = FakeCalendarSource();
      // now + 365 days is exactly 2027-01-01 00:00.
      await CalendarReader(source: source, now: () => DateTime(2026, 1, 1))
          .readAll();
      expect(source.segments, hasLength(27));
      expect(source.segments.last.$1, DateTime(2026));
      expect(source.segments.last.$2, DateTime(2027));
    });

    test(
        'plain records: year-edge events once, Birthdays skipped, '
        'sendable to another isolate', () async {
      final newYear = calEvent(
          calendarId: workCalId,
          eventId: '$workCalId:5D6E7F80-9A1B-4C2D-8E3F-4A5B6C7D8E9F',
          title: '跨年夜倒数',
          start: DateTime(2026, 12, 31, 22),
          end: DateTime(2027, 1, 1, 1),
          timeZone: 'Asia/Shanghai');
      final heWeiBirthday = calEvent(
          calendarId: birthdaysCalId,
          eventId: '$birthdaysCalId:410FE041-5C4E-48DA-B4DE-04C15EA3DBAC',
          title: '何伟的生日',
          start: DateTime(2026, 10, 3),
          end: DateTime(2026, 10, 4),
          allDay: true);
      final source = FakeCalendarSource(
          events: [reviewMeeting(), nationalDay(), newYear, heWeiBirthday]);
      final records = await CalendarReader(
          source: source, now: () => DateTime(2026, 9, 30, 10)).readAll();

      expect(records.map((r) => r['title']), ['项目评审', '国庆节', '跨年夜倒数']);
      for (final r in records) {
        expect(r.keys.toSet(), eventWireKeys);
      }
      final items = await buildSyncItemsOff(records, Isolate.run);
      expect(items.map((i) => i.key), records.map((r) => r['key']));
    });

    test('only the Birthdays calendar: no event read at all', () async {
      // An empty id list would mean "every calendar" to the plugin.
      final source = FakeCalendarSource(calendars: const [birthdays]);
      final records = await CalendarReader(source: source).readAll();
      expect(records, isEmpty);
      expect(source.calls, ['calendars']);
    });
  });
}
