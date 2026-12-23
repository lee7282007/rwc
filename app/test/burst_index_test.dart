import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/burst_detector.dart';
import 'package:rwc_app/services/burst_index.dart';

Uint8List scene({int shift = 0, bool blurred = false, int seed = 0}) {
  const w = 64, h = 64;
  final px = Uint8List(w * h * 4);
  final rnd = Random(seed);
  for (var y = 0; y < h; y++) {
    for (var x = 0; x < w; x++) {
      var v = (x * 2 + y).clamp(0, 255);
      if (x >= 20 + shift && x < 40 + shift && y >= 20 && y < 40) v = 240;
      if (!blurred && ((x + y) % 7 == 0)) v = (v - 40).clamp(0, 255);
      v += rnd.nextInt(3);
      final i = (y * w + x) * 4;
      px[i] = px[i + 1] = px[i + 2] = v.clamp(0, 255);
      px[i + 3] = 255;
    }
  }
  return px;
}

Uint8List noise(int seed) {
  final rnd = Random(seed);
  final px = Uint8List(64 * 64 * 4);
  for (var i = 0; i < px.length; i += 4) {
    px[i] = px[i + 1] = px[i + 2] = rnd.nextInt(256);
    px[i + 3] = 255;
  }
  return px;
}

AssetEntity asset(String id, int second, {AssetType type = AssetType.image}) =>
    AssetEntity(
      id: id,
      typeInt: type.index,
      width: 100,
      height: 100,
      createDateSecond:
          DateTime(2026, 9, 20, 12, 0, second).millisecondsSinceEpoch ~/ 1000,
    );

void main() {
  late Directory dir;
  late Map<String, Uint8List> pixels;
  late int calls;

  setUp(() {
    dir = Directory.systemTemp.createTempSync('burst_index');
    pixels = {
      'a': scene(),
      'b': scene(shift: 1, seed: 1),
      'c': scene(shift: 2, seed: 2, blurred: true),
      'other': noise(3),
      'new': noise(7),
    };
    calls = 0;
  });
  tearDown(() => dir.deleteSync(recursive: true));

  BurstIndex index() => BurstIndex(
        signatureOf: (a) async {
          calls++;
          final px = pixels[a.id];
          return px == null ? null : signatureFromRgba(64, 64, px);
        },
        store: File('${dir.path}/burst.json'),
      );

  final library = [
    asset('a', 0),
    asset('b', 2),
    asset('c', 3),
    asset('other', 4)
  ];

  test('groups a burst and hides everything but the representative', () async {
    final ix = index();
    await ix.update(library);

    expect(ix.groupCount, 1);
    expect(ix.membersOf(ix.isRepresentative('a') ? 'a' : 'b'), ['a', 'b', 'c']);
    // The blurred one is never the representative.
    expect(ix.isExtra('c'), isTrue);
    expect(ix.isExtra('other'), isFalse,
        reason: 'unrelated photo is not a burst');
    expect([ix.isExtra('a'), ix.isExtra('b')].where((x) => x).length, 1);
  });

  test('videos are left alone', () async {
    final ix = index();
    await ix.update([asset('v', 0, type: AssetType.video), asset('a', 1)]);
    expect(calls, 1, reason: 'the video must not be sent for hashing');
    expect(ix.isExtra('v'), isFalse);
  });

  // Hashing twenty thousand thumbnails is a one-off; the next launch must not
  // do it again.
  test('remembers hashes across a restart and only hashes what is new',
      () async {
    await index().update(library);
    expect(calls, 4);

    calls = 0;
    final again = index();
    await again.load();
    await again.update([...library, asset('new', 30)]);
    expect(calls, 1, reason: 'only the new photo needs hashing');
    expect(again.groupCount, 1,
        reason: 'groups are rebuilt from stored hashes');
  });

  test('forgets photos deleted from the library', () async {
    final ix = index();
    await ix.update(library);
    await ix.update([asset('other', 4)]);
    expect(ix.indexedCount, 1);
    expect(ix.groupCount, 0);
  });

  test('a forced extra leaves the covered set but stays in the group',
      () async {
    final ix = index();
    await ix.update(library);
    final rep = ix.isRepresentative('a') ? 'a' : 'b';
    final extra = ix.membersOf(rep).firstWhere((m) => m != rep);

    await ix.forceBackup(extra);
    expect(ix.isExtra(extra), isFalse);
    expect(ix.isForced(extra), isTrue);
    expect(ix.membersOf(rep), contains(extra));

    // And the choice survives a restart.
    final again = index();
    await again.load();
    await again.update(library);
    expect(again.isExtra(extra), isFalse);
  });

  test('a call during a run queues one more pass with the newest list',
      () async {
    final ix = index();
    final first = ix.update(library);
    await ix.update([...library, asset('new', 30)]); // returns at once
    await first;
    // The queued pass ran after the first, so the new photo is indexed.
    expect(ix.indexedCount, 5);
    expect(ix.isUpdating, isFalse);
  });

  test('a corrupt store is rebuilt rather than fatal', () async {
    File('${dir.path}/burst.json').writeAsStringSync('{not json');
    final ix = index();
    await ix.update(library);
    expect(ix.groupCount, 1);
  });
}
