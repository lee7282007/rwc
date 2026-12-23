import 'package:device_calendar_plus/device_calendar_plus.dart' as dcp;

import 'app_logger.dart';
import 'phone_sync_models.dart';

/// First year read (spec: 2000 年至今 + 未来一年).
const phoneCalendarStartYear = 2000;

/// The calendar plugin calls the reader makes; faked in tests.
abstract class CalendarSource {
  Future<dcp.CalendarPermissionStatus> hasPermissions();
  Future<dcp.CalendarPermissionStatus> requestPermissions();
  Future<void> openAppSettings();
  Future<List<dcp.Calendar>> listCalendars();
  Future<List<dcp.Event>> listEvents(
      DateTime start, DateTime end, List<String> calendarIds);
}

/// Plugin-backed source: every method delegates to dcp.DeviceCalendar.instance
/// (listEvents passes calendarIds: calendarIds).
class DeviceCalendarSource implements CalendarSource {
  const DeviceCalendarSource();

  dcp.DeviceCalendar get _plugin => dcp.DeviceCalendar.instance;

  @override
  Future<dcp.CalendarPermissionStatus> hasPermissions() =>
      _plugin.hasPermissions();

  @override
  Future<dcp.CalendarPermissionStatus> requestPermissions() =>
      _plugin.requestPermissions();

  @override
  Future<void> openAppSettings() => _plugin.openAppSettings();

  @override
  Future<List<dcp.Calendar>> listCalendars() => _plugin.listCalendars();

  @override
  Future<List<dcp.Event>> listEvents(
          DateTime start, DateTime end, List<String> calendarIds) =>
      _plugin.listEvents(start, end, calendarIds: calendarIds);
}

/// Only full access may read; iOS's add-events-only access (writeOnly) may
/// not.
PhoneDataAccess calendarAccessOf(dcp.CalendarPermissionStatus s) => switch (s) {
      dcp.CalendarPermissionStatus.granted => PhoneDataAccess.granted,
      dcp.CalendarPermissionStatus.notDetermined =>
        PhoneDataAccess.notDetermined,
      dcp.CalendarPermissionStatus.denied ||
      dcp.CalendarPermissionStatus.restricted ||
      dcp.CalendarPermissionStatus.writeOnly =>
        PhoneDataAccess.denied,
    };

/// One occurrence: calendar | event (the series id for a recurring event) |
/// this occurrence's start, as a UTC instant or, all-day, the local date.
String eventKey(dcp.Event e) =>
    '${e.calendarId}|${e.eventId}|${e.isAllDay ? ymd(e.startDate) : utcStamp(e.startDate)}';

bool _isMidnight(DateTime d) =>
    d.hour == 0 &&
    d.minute == 0 &&
    d.second == 0 &&
    d.millisecond == 0 &&
    d.microsecond == 0;

int _byAttendee(Map<String, Object?> a, Map<String, Object?> b) {
  for (final k in const ['email', 'name', 'status', 'role']) {
    final c = (a[k] as String).compareTo(b[k] as String);
    if (c != 0) return c;
  }
  return 0;
}

/// The /api/calendar/items fields of one occurrence, without 'fp'.
///
/// The plugin gives an all-day event as local midnight of its first day to
/// local midnight of the day after its last; the node wants the last day
/// itself. Attendees are sorted because EventKit's order is not stable.
Map<String, Object?> eventFields(dcp.Event e, dcp.Calendar cal) {
  var start = '', end = '', timeZone = '', startDate = '', endDate = '';
  if (e.isAllDay) {
    final s = e.startDate.toLocal();
    final x = e.endDate.toLocal();
    final startDay = DateTime(s.year, s.month, s.day);
    var lastDay = _isMidnight(x)
        ? DateTime(x.year, x.month, x.day - 1)
        : DateTime(x.year, x.month, x.day);
    if (lastDay.isBefore(startDay)) lastDay = startDay;
    startDate = ymd(startDay);
    endDate = ymd(lastDay);
  } else {
    start = utcStamp(e.startDate);
    end = utcStamp(e.endDate);
    timeZone = e.timeZone ?? '';
  }
  final attendees = <Map<String, Object?>>[
    for (final a in e.attendees ?? const <dcp.Attendee>[])
      {
        'name': a.name ?? '',
        'email': a.emailAddress ?? '',
        'status': a.status.name,
        'role': a.role.name,
      },
  ]..sort(_byAttendee);
  return {
    'key': eventKey(e),
    'calendar_id': e.calendarId,
    'calendar_name': cal.name,
    'account_name': cal.accountName ?? '',
    'title': e.title,
    'all_day': e.isAllDay,
    'start': start,
    'end': end,
    'time_zone': timeZone,
    'start_date': startDate,
    'end_date': endDate,
    'location': e.location ?? '',
    'notes': e.description ?? '',
    'attendees': attendees,
    'recurring': e.isRecurring,
    'recurrence_rule': e.recurrenceRule?.rruleString ?? '',
    'url': e.url ?? '',
  };
}

/// Reads every calendar on the phone (the iOS Birthdays calendar aside) from
/// 2000 to a year ahead, one calendar year per plugin call.
class CalendarReader implements PhoneDataReader {
  CalendarReader({
    CalendarSource source = const DeviceCalendarSource(),
    DateTime Function()? now,
  })  : _source = source,
        _now = now ?? DateTime.now;

  final CalendarSource _source;
  final DateTime Function() _now;

  @override
  Future<PhoneDataAccess> access({required bool prompt}) async {
    try {
      var st = await _source.hasPermissions();
      if (st == dcp.CalendarPermissionStatus.notDetermined && prompt) {
        st = await _source.requestPermissions();
      }
      return calendarAccessOf(st);
    } on dcp.DeviceCalendarException catch (e) {
      appLog('calendar', '日历权限检查失败: $e');
      return PhoneDataAccess.denied;
    }
  }

  @override
  Future<List<Map<String, Object?>>> readAll() async {
    // Birthdays duplicates the address book's birthdays, about 27 rows per
    // contact across the whole range.
    final cals = (await _source.listCalendars())
        .where((c) => c.accountType != 'birthdays')
        .toList();
    // Never call listEvents with no ids: the plugin reads that as "all".
    if (cals.isEmpty) return [];
    final byId = {for (final c in cals) c.id: c};
    final ids = byId.keys.toList();
    final end = _now().add(const Duration(days: 365));
    // Events that cross a year boundary come back from both segments.
    final records = <String, Map<String, Object?>>{};
    for (var y = phoneCalendarStartYear; y <= end.year; y++) {
      final segStart = DateTime(y);
      var segEnd = DateTime(y + 1);
      if (segEnd.isAfter(end)) segEnd = end;
      if (!segEnd.isAfter(segStart)) continue;
      for (final e in await _source.listEvents(segStart, segEnd, ids)) {
        final cal = byId[e.calendarId];
        if (cal == null) continue;
        records.putIfAbsent(eventKey(e), () => eventFields(e, cal));
      }
    }
    appLog('calendar', '读取日历 ${cals.length} 个，日程 ${records.length} 条');
    return records.values.toList();
  }

  @override
  Future<void> openSettings() => _source.openAppSettings();
}
