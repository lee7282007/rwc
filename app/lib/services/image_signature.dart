import 'dart:typed_data';
import 'dart:ui' as ui;

import 'burst_detector.dart';

/// Signature of an encoded image (JPEG/PNG/HEIC as the platform decodes it).
///
/// The image is decoded straight to a small size by the platform codec, so a
/// thumbnail costs a fraction of a millisecond of Dart work.
Future<ImageSignature> signatureOfEncodedImage(Uint8List bytes,
    {int size = 64}) async {
  final codec = await ui.instantiateImageCodec(bytes,
      targetWidth: size, targetHeight: size);
  final frame = await codec.getNextFrame();
  final image = frame.image;
  try {
    final data = await image.toByteData(format: ui.ImageByteFormat.rawRgba);
    return signatureFromRgba(
        image.width, image.height, data!.buffer.asUint8List());
  } finally {
    image.dispose();
    codec.dispose();
  }
}
