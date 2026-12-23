import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/backup_service.dart';

AssetEntity _asset(String id, AssetType type, int createSecond) => AssetEntity(
      id: id,
      typeInt: type.index,
      width: 100,
      height: 100,
      createDateSecond: createSecond,
    );

void main() {
  test('uploads strictly newest-first, photos and videos interleaved', () {
    final ordered = orderAssetsForBackup([
      _asset('old_photo', AssetType.image, 100),
      _asset('new_video', AssetType.video, 500),
      _asset('mid_photo', AssetType.image, 300),
      _asset('new_photo', AssetType.image, 500),
      _asset('old_video', AssetType.video, 100),
    ]);

    // Newest timestamp first; equal timestamps keep input order (stable).
    expect(ordered.map((a) => a.id).toList(),
        ['new_video', 'new_photo', 'mid_photo', 'old_photo', 'old_video']);
  });

  test('equal timestamps keep their original order', () {
    final ordered = orderAssetsForBackup([
      _asset('a', AssetType.image, 200),
      _asset('b', AssetType.video, 200),
      _asset('c', AssetType.image, 200),
    ]);
    expect(ordered.map((a) => a.id).toList(), ['a', 'b', 'c']);
  });
}
