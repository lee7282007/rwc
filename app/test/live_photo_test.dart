import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/photo.dart';

Map<String, dynamic> _json({String? live}) => {
      'id': 'p1',
      'filename': 'photo.heic',
      'mime_type': 'image/heic',
      'size': 100,
      'created_at': '2024-06-01T12:00:00Z',
      'checksum': 'sum',
      if (live != null) 'live_photo_id': live,
    };

void main() {
  test('a still with a motion clip is a Live Photo', () {
    final p = Photo.fromJson(_json(live: 'motion-1'));
    expect(p.livePhotoId, 'motion-1');
    expect(p.isLivePhoto, isTrue);
  });

  test('a plain photo is not', () {
    final p = Photo.fromJson(_json());
    expect(p.livePhotoId, '');
    expect(p.isLivePhoto, isFalse);
  });

  // An older node doesn't send the field at all; the app must not treat every
  // photo as animatable and try to fetch a clip that isn't there.
  test('an empty live_photo_id is not a Live Photo', () {
    final p = Photo.fromJson(_json(live: ''));
    expect(p.isLivePhoto, isFalse);
  });
}
