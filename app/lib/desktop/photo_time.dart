import 'package:intl/intl.dart';

import '../models/home_zone.dart';
import '../models/photo.dart';

/// The home zone's clock reading at [instant] (the default home zone when
/// the node has not sent one; never the Mac's own zone).
DateTime homeWall(DateTime instant, HomeZone? zone) =>
    (zone ?? HomeZone.fallback).wallClock(instant);

/// A capture time as the desktop shows it: "2026-07-30 14:26".
String photoTimeText(DateTime instant, HomeZone? zone) =>
    DateFormat('yyyy-MM-dd HH:mm').format(homeWall(instant, zone));

/// The home zone calendar day [instant] falls on (a UTC-flagged midnight;
/// only its date means anything).
DateTime photoDay(DateTime instant, HomeZone? zone) {
  final w = homeWall(instant, zone);
  return DateTime.utc(w.year, w.month, w.day);
}

/// Photos taken on one home zone day.
class PhotoDayGroup {
  final DateTime day;
  final List<Photo> photos;
  PhotoDayGroup(this.day, this.photos);
}

/// [photos] (newest first) grouped by the home zone day they were taken.
List<PhotoDayGroup> groupPhotosByDay(List<Photo> photos, HomeZone? zone) {
  final groups = <DateTime, List<Photo>>{};
  for (final p in photos) {
    groups.putIfAbsent(photoDay(p.displayDate, zone), () => []).add(p);
  }
  return [for (final e in groups.entries) PhotoDayGroup(e.key, e.value)];
}

/// A day group's heading: 今天, 昨天, 5月1日, or 2019年5月1日, with today
/// counted in the home zone.
String dayHeading(DateTime day, DateTime now, HomeZone? zone) {
  final today = photoDay(now, zone);
  final d = DateTime.utc(day.year, day.month, day.day);
  if (d == today) return '今天';
  if (d == DateTime.utc(today.year, today.month, today.day - 1)) return '昨天';
  if (d.year == today.year) return DateFormat('M月d日').format(d);
  return DateFormat('yyyy年M月d日').format(d);
}
