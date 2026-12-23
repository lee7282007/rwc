import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/models/timeline_photo.dart';
import 'package:rwc_app/services/remote_bursts.dart';

Photo _photo(String id, {String rep = '', int count = 0, int sec = 0}) => Photo(
      id: id,
      filename: '$id.jpg',
      mimeType: 'image/jpeg',
      size: 1,
      width: 1,
      height: 1,
      takenAt: DateTime(2026, 9, 1, 12, 0, sec),
      createdAt: DateTime(2026, 9, 1),
      checksum: id,
      hasThumb: true,
      burstRepId: rep,
      burstCount: count,
    );

TimelinePhoto _remote(Photo p) =>
    TimelinePhoto(serverPhoto: p, source: PhotoSource.remoteOnly);

void main() {
  test('extras of a stored burst hide behind their representative', () {
    final rep = _photo('b', rep: 'b', count: 3);
    final timeline = [
      _remote(_photo('a', rep: 'b')),
      _remote(rep),
      _remote(_photo('c', rep: 'b')),
      _remote(_photo('solo')),
    ];
    final shown = collapseRemoteBursts(timeline);
    expect(shown.map((p) => p.serverPhoto!.id), ['b', 'solo']);
  });

  test('an extra whose representative is not listed stays visible', () {
    // Filtered views, or a representative deleted since the page loaded.
    final shown = collapseRemoteBursts([_remote(_photo('a', rep: 'gone'))]);
    expect(shown.length, 1);
  });

  test('photos still on the phone are left to the local index', () {
    final rep = _remote(_photo('b', rep: 'b', count: 2));
    final synced = TimelinePhoto(
      serverPhoto: _photo('a', rep: 'b'),
      source: PhotoSource.synced,
    );
    expect(collapseRemoteBursts([rep, synced]).length, 2);
  });

  test('members come back in capture order', () {
    final rep = _photo('b', rep: 'b', count: 3, sec: 1);
    final all = [
      _photo('c', rep: 'b', sec: 2),
      rep,
      _photo('a', rep: 'b', sec: 0),
      _photo('x', rep: 'y', sec: 0),
    ];
    expect(remoteBurstMembers(rep, all).map((p) => p.id), ['a', 'b', 'c']);
    expect(remoteBurstMembers(_photo('a', rep: 'b'), all), isEmpty);
  });

  test('burst fields parse from the node and default to none', () {
    final p = Photo.fromJson({
      'id': 'p',
      'filename': 'p.jpg',
      'mime_type': 'image/jpeg',
      'size': 1,
      'created_at': '2026-09-01T12:00:00Z',
      'checksum': 'c',
      'burst_rep_id': 'p',
      'burst_count': 4,
    });
    expect(p.isBurstRepresentative, isTrue);
    expect(p.burstCount, 4);
    final plain = Photo.fromJson({
      'id': 'q',
      'filename': 'q.jpg',
      'mime_type': 'image/jpeg',
      'size': 1,
      'created_at': '2026-09-01T12:00:00Z',
      'checksum': 'c',
    });
    expect(plain.isBurstExtra, isFalse);
    expect(plain.isBurstRepresentative, isFalse);
  });
}
