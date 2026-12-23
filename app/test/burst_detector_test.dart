import 'dart:math';
import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/burst_detector.dart';
import 'package:rwc_app/services/image_signature.dart';

/// A synthetic 64×64 photo: a smooth gradient plus a bright "subject" square,
/// with optional shift and blur so tests can make near and far variants.
Uint8List scene({int shift = 0, bool blurred = false, int seed = 0}) {
  const w = 64, h = 64;
  final px = Uint8List(w * h * 4);
  final rnd = Random(seed);
  for (var y = 0; y < h; y++) {
    for (var x = 0; x < w; x++) {
      var v = (x * 2 + y).clamp(0, 255);
      final inSubject = x >= 20 + shift && x < 40 + shift && y >= 20 && y < 40;
      if (inSubject) v = 240;
      if (!blurred && ((x + y) % 7 == 0)) v = (v - 40).clamp(0, 255); // texture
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

BurstCandidate cand(String id, int second, Uint8List rgba) => BurstCandidate(
    id: id,
    takenAt: DateTime(2026, 9, 20, 12, 0, second),
    signature: signatureFromRgba(64, 64, rgba));

void main() {
  test('hamming distance counts differing bits', () {
    expect(hammingDistance(0, 0), 0);
    expect(hammingDistance(0xFF, 0x0F), 4);
    expect(hammingDistance(-1, 0), 64);
  });

  test('the same scene shifted a little is close; noise is far', () {
    final a = signatureFromRgba(64, 64, scene());
    final b = signatureFromRgba(64, 64, scene(shift: 2, seed: 1));
    final c = signatureFromRgba(64, 64, noise(3));
    expect(hammingDistance(a.hash, b.hash), lessThanOrEqualTo(8));
    expect(hammingDistance(a.hash, c.hash), greaterThan(16));
  });

  test('a blurred copy scores lower sharpness', () {
    final sharp = signatureFromRgba(64, 64, scene());
    final soft = signatureFromRgba(64, 64, scene(blurred: true));
    expect(soft.sharpness, lessThan(sharp.sharpness));
  });

  test('shots seconds apart of the same scene form one burst', () {
    final groups = groupBursts([
      cand('a', 0, scene()),
      cand('b', 2, scene(shift: 1, seed: 1)),
      cand('c', 4, scene(shift: 2, seed: 2)),
      cand('lunch', 40, scene(seed: 5)), // same scene, far later
      cand('other', 41, noise(9)),
    ]);
    expect(groups, hasLength(1));
    expect(groups.single.members.map((m) => m.id), ['a', 'b', 'c']);
  });

  // The chain rule: each photo is compared to the one before it, so a run of
  // shots that drifts stays together, but a pause breaks it.
  test('a pause longer than the gap starts a new burst', () {
    final groups = groupBursts([
      cand('a', 0, scene()),
      cand('b', 3, scene(seed: 1)),
      cand('c', 9, scene(seed: 2)), // 6s after b
      cand('d', 11, scene(seed: 3)),
    ]);
    expect(groups.map((g) => g.members.map((m) => m.id).toList()), [
      ['a', 'b'],
      ['c', 'd']
    ]);
  });

  test('different photos seconds apart are not a burst', () {
    final groups = groupBursts([
      cand('a', 0, scene()),
      cand('b', 1, noise(1)),
      cand('c', 2, noise(2)),
    ]);
    expect(groups, isEmpty, reason: 'nothing to collapse, so no groups');
  });

  test('the sharpest shot represents the burst', () {
    final groups = groupBursts([
      cand('soft', 0, scene(blurred: true)),
      cand('sharp', 1, scene(seed: 1)),
      cand('soft2', 2, scene(blurred: true, seed: 2)),
    ]);
    expect(groups.single.representative.id, 'sharp');
    expect(groups.single.extras.map((m) => m.id), ['soft', 'soft2']);
  });

  test('input order does not matter', () {
    final a =
        groupBursts([cand('a', 0, scene()), cand('b', 2, scene(seed: 1))]);
    final b =
        groupBursts([cand('b', 2, scene(seed: 1)), cand('a', 0, scene())]);
    expect(
        a.single.members.map((m) => m.id), b.single.members.map((m) => m.id));
  });

  testWidgets('an encoded image decodes to the same signature as its pixels',
      (tester) async {
    await tester.runAsync(() async {
      final recorder = ui.PictureRecorder();
      final canvas = ui.Canvas(recorder);
      canvas.drawRect(const ui.Rect.fromLTWH(0, 0, 64, 64),
          ui.Paint()..color = const ui.Color(0xFF202020));
      canvas.drawRect(const ui.Rect.fromLTWH(20, 20, 20, 20),
          ui.Paint()..color = const ui.Color(0xFFF0F0F0));
      final image = await recorder.endRecording().toImage(64, 64);
      final png = await image.toByteData(format: ui.ImageByteFormat.png);
      final raw = await image.toByteData(format: ui.ImageByteFormat.rawRgba);

      final viaCodec = await signatureOfEncodedImage(png!.buffer.asUint8List());
      final direct = signatureFromRgba(64, 64, raw!.buffer.asUint8List());
      expect(hammingDistance(viaCodec.hash, direct.hash), lessThanOrEqualTo(2));
    });
  });
}
