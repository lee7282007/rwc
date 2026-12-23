import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/models/timeline_photo.dart';
import 'package:rwc_app/services/photo_selection.dart';

Photo _server({int size = 0}) => Photo(
      id: 'srv',
      filename: 'photo.heic',
      mimeType: 'image/heic',
      size: size,
      width: 0,
      height: 0,
      createdAt: DateTime(2024, 6, 1),
      checksum: 'c',
      hasThumb: true,
    );

// The real AssetEntity needs a platform channel, so selection is exercised
// through the server-only and no-local paths plus an id-bearing stub.
TimelinePhoto _remoteOnly({int size = 0}) => TimelinePhoto(
      serverPhoto: _server(size: size),
      source: PhotoSource.remoteOnly,
    );

TimelinePhoto _local(String id, {Photo? server}) => TimelinePhoto(
      localAsset: AssetEntity(id: id, typeInt: 1, width: 1, height: 1),
      serverPhoto: server,
      source: server == null ? PhotoSource.localOnly : PhotoSource.synced,
    );

void main() {
  // Personal documents are backed up but never freed from the phone — the
  // whole point of keeping an ID card photo is to show it on demand.
  test('a protected document is never deletable', () {
    final card = _local('card', server: _server(size: 100));
    final cat = _local('cat', server: _server(size: 50));

    final s = summarizeSelection([card, cat],
        backedUpAssetIds: {'card', 'cat'}, protectedIds: {'card'});

    expect(s.deletable.map((p) => p.localAsset!.id), ['cat']);
    expect(s.protectedDocs.map((p) => p.localAsset!.id), ['card']);
    expect(s.notBackedUp, isEmpty);
    expect(s.freedBytes, 50);
  });

  test('a protected representative keeps its burst extras too', () {
    final rep = _local('rep', server: _server(size: 100));
    final extras = [_local('x1'), _local('x2')];

    final s = summarizeSelection([rep],
        backedUpAssetIds: {'rep'},
        burstExtras: {'rep': extras},
        protectedIds: {'rep'});

    expect(s.deletable, isEmpty);
    expect(s.burstExtraCount, 0);
    expect(s.protectedDocs.length, 1);
  });

  test('a protected extra stays even when its representative goes', () {
    final rep = _local('rep', server: _server(size: 100));
    final extras = [_local('x1'), _local('x2')];

    final s = summarizeSelection([rep],
        backedUpAssetIds: {'rep'},
        burstExtras: {'rep': extras},
        protectedIds: {'x2'});

    expect(s.deletable.map((p) => p.localAsset!.id), ['rep', 'x1']);
    expect(s.burstExtraCount, 1);
  });

  // Burst extras are hidden behind their representative; deleting a stored
  // representative frees them too, and the summary says how many.
  test('a stored representative takes its burst extras with it', () {
    final rep = _local('rep', server: _server(size: 100));
    final extras = [_local('x1'), _local('x2')];

    final s = summarizeSelection([rep],
        backedUpAssetIds: {'rep'}, burstExtras: {'rep': extras});

    expect(s.deletable.map((p) => p.localAsset!.id), ['rep', 'x1', 'x2']);
    expect(s.burstExtraCount, 2);
  });

  test('extras stay when the representative is not backed up yet', () {
    final rep = _local('rep');
    final s = summarizeSelection([
      rep
    ], backedUpAssetIds: {}, burstExtras: {
      'rep': [_local('x1')]
    });

    expect(s.deletable, isEmpty);
    expect(s.notBackedUp, hasLength(1));
    expect(s.burstExtraCount, 0);
  });

  // A photo already freed from the phone is backed up and has nothing left to
  // delete. Reporting it as "not backed up, kept on your phone" — as an earlier
  // build did — was wrong on both counts.
  test('a photo already freed from the phone is not a warning', () {
    final s = summarizeSelection([_remoteOnly(size: 999)],
        backedUpAssetIds: {'anything'});

    expect(s.deletable, isEmpty);
    expect(s.notOnPhone, hasLength(1));
    expect(s.notBackedUp, isEmpty,
        reason: 'it is backed up; warning about it would be false');
    expect(s.freedBytes, 0);
    expect(s.hasDeletable, isFalse);
  });

  test('an empty selection summarises to nothing', () {
    final s = summarizeSelection([], backedUpAssetIds: {'a'});
    expect(s.deletable, isEmpty);
    expect(s.notBackedUp, isEmpty);
    expect(s.notOnPhone, isEmpty);
    expect(s.freedBytes, 0);
  });

  group('formatBytes', () {
    test('scales to a readable unit', () {
      expect(formatBytes(0), '0 B');
      expect(formatBytes(512), '512 B');
      expect(formatBytes(1024), '1.0 KB');
      expect(formatBytes(5 * 1024 * 1024), '5.0 MB');
      expect(formatBytes(3 * 1024 * 1024 * 1024), '3.0 GB');
    });

    test('drops decimals once the number is large', () {
      expect(formatBytes(150 * 1024 * 1024), '150 MB');
    });

    test('never reports negative space', () {
      expect(formatBytes(-5), '0 B');
    });
  });
}
