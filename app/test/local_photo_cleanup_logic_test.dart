import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/local_photo_cleanup_service.dart';

void main() {
  test('clears the backed-up photos even when a few are not confirmed yet', () {
    // A handful of stragglers must not block freeing space for everything that
    // IS safely on the server — they simply stay on the phone.
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: {'local-1', 'local-2', 'local-3'},
      serverClientAssetIds: {'local-1', 'local-2'},
    );

    expect(result.canClear, isTrue);
    expect(result.backedUpCount, 2);
    expect(result.missingCount, 1);
    // Only the confirmed ones may be deleted.
    expect(result.deletableAssetIds, {'local-1', 'local-2'});
  });

  test('never offers to delete an asset the server does not have', () {
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: {'local-1', 'local-2'},
      serverClientAssetIds: {'local-1', 'some-other-device-asset'},
    );

    expect(result.deletableAssetIds, {'local-1'});
    expect(result.deletableAssetIds, isNot(contains('local-2')));
  });

  test('cannot clear when nothing is backed up', () {
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: {'local-1', 'local-2'},
      serverClientAssetIds: <String>{},
    );

    expect(result.canClear, isFalse);
    expect(result.backedUpCount, 0);
    expect(result.missingCount, 2);
    expect(result.deletableAssetIds, isEmpty);
  });

  test('cannot clear an empty local library', () {
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: <String>{},
      serverClientAssetIds: {'local-1'},
    );

    expect(result.canClear, isFalse);
  });

  test('ignores server photos without a client asset id', () {
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: {'local-1'},
      serverClientAssetIds: {'', 'local-1'},
    );

    expect(result.canClear, isTrue);
    expect(result.deletableAssetIds, {'local-1'});
  });

  test('Live Photo motion ids never count as deletable local assets', () {
    // The server stores a motion clip as "<assetId>#live"; that id must not be
    // mistaken for the still, which would delete an unbacked-up photo.
    final result = evaluateLocalPhotoCleanup(
      localAssetIds: {'local-1'},
      serverClientAssetIds: {'local-1#live'},
    );

    expect(result.deletableAssetIds, isEmpty);
    expect(result.canClear, isFalse);
  });
}
