import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/photo_time.dart';
import 'package:rwc_app/models/home_zone.dart';
import 'package:rwc_app/models/photo.dart';

import 'home_zone_fixture.dart';

DateTime utc(String s) => DateTime.parse(s);

Photo photoAt(String id, String takenAt) => Photo(
      id: id,
      filename: '$id.jpg',
      mimeType: 'image/jpeg',
      size: 1,
      width: 1,
      height: 1,
      takenAt: DateTime.parse(takenAt),
      createdAt: DateTime.parse('2026-10-01T00:00:00Z'),
      checksum: id,
      hasThumb: true,
    );

void main() {
  final shanghai = HomeZone.fromConfig(shanghaiConfig)!;
  final newYork = HomeZone.fromConfig({
    'home_time_zone': 'America/New_York',
    'home_time_zone_offsets': [
      [-2208988800, -18000],
      [1772953200, -14400], // 2026-03-08 07:00Z
      [1793512800, -18000], // 2026-11-01 06:00Z
    ],
  })!;

  group('HomeZone', () {
    test('reads the node table', () {
      expect(shanghai.name, 'Asia/Shanghai');
      expect(shanghai.offsetAt(utc('2026-07-30T06:26:42Z')),
          const Duration(hours: 8));
      expect(shanghai.offsetAt(utc('1986-07-01T00:00:00Z')),
          const Duration(hours: 9));
      expect(shanghai.offsetAt(utc('1880-01-01T00:00:00Z')),
          const Duration(hours: 8),
          reason: 'before the table: its first offset');
      expect(newYork.offsetAt(utc('2026-07-01T00:00:00Z')),
          const Duration(hours: -4));
      expect(newYork.offsetAt(utc('2026-12-01T00:00:00Z')),
          const Duration(hours: -5));
    });

    test('wall clock is the home zone reading of an instant', () {
      final wall = shanghai.wallClock(utc('2026-07-30T06:26:42Z'));
      expect([wall.year, wall.month, wall.day, wall.hour, wall.minute],
          [2026, 7, 30, 14, 26]);
      // An instant given in any zone reads the same.
      final viaOffset = shanghai.wallClock(utc('2026-07-30T02:26:42-04:00'));
      expect(viaOffset.hour, 14);
    });

    test('a config without the table gives no zone', () {
      expect(HomeZone.fromConfig({'home_time_zone': 'Asia/Shanghai'}), isNull);
      expect(HomeZone.fromConfig({'home_time_zone_offsets': 'x'}), isNull);
      expect(HomeZone.fromConfig({}), isNull);
    });

    test('the fallback is the default home zone, not the Mac\'s', () {
      expect(HomeZone.fallback.name, 'Asia/Shanghai');
      expect(HomeZone.fallback.offsetAt(utc('2026-07-30T06:26:42Z')),
          const Duration(hours: 8));
    });
  });

  group('desktop photo times', () {
    test('a capture time shows in the home zone', () {
      expect(photoTimeText(utc('2026-07-30T06:26:42Z'), shanghai),
          '2026-07-30 14:26');
      expect(photoTimeText(utc('2026-07-30T06:26:42Z'), newYork),
          '2026-07-30 02:26');
      // No zone from the node: the default home zone, never the Mac's.
      expect(
          photoTimeText(utc('2026-07-30T06:26:42Z'), null), '2026-07-30 14:26');
    });

    test('photos group by their day in the home zone', () {
      final groups = groupPhotosByDay([
        photoAt('late', '2026-07-29T17:30:00Z'), // 07-30 01:30 in Beijing
        photoAt('evening', '2026-07-29T15:00:00Z'), // 07-29 23:00 in Beijing
        photoAt('morning', '2026-07-29T01:00:00Z'), // 07-29 09:00
      ], shanghai);
      expect(groups.map((g) => g.day.toIso8601String().substring(0, 10)),
          ['2026-07-30', '2026-07-29']);
      expect(groups[0].photos.map((p) => p.id), ['late']);
      expect(groups[1].photos.map((p) => p.id), ['evening', 'morning']);
    });

    test('今天 and 昨天 are counted in the home zone', () {
      // 03:00Z is 11:00 on 07-30 in Beijing, still 07-29 in New York.
      final now = utc('2026-07-30T03:00:00Z');
      final today = photoDay(utc('2026-07-29T17:30:00Z'), shanghai);
      final yesterday = photoDay(utc('2026-07-29T15:00:00Z'), shanghai);
      expect(dayHeading(today, now, shanghai), '今天');
      expect(dayHeading(yesterday, now, shanghai), '昨天');
      expect(dayHeading(DateTime(2026, 5, 1), now, shanghai), '5月1日');
      expect(dayHeading(DateTime(2019, 5, 1), now, shanghai), '2019年5月1日');
    });
  });
}
