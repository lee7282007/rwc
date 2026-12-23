import 'package:flutter/widgets.dart';

/// The line icons of the phone boards (design 2026-10-11), drawn from their
/// 24×24 SVG paths so they match the design stroke for stroke.
enum PbGlyphShape {
  /// 备忘录: a page with a ticked line and two lines.
  memo,

  /// 图片: a framed picture.
  photos,

  /// 音频: level bars.
  audio,

  /// 我的: head and shoulders.
  me,

  /// 文档: a page with a folded corner and lines of text.
  doc,

  /// The home node, with a filled dot.
  home,

  /// The home node with a hollow dot, for when it is offline.
  homeHollow,

  /// A burst: two stacked frames.
  burst,

  /// A video: a filled play triangle.
  play,

  /// Chevron to the right.
  chevron,

  /// An arrow up: waiting to be backed up.
  upload,

  /// The app: a photo card over a stack.
  app,

  /// A phone.
  phone,

  /// The relay between the phone and the node: a hub with four spokes.
  relay,

  /// A microphone.
  mic,
}

class PbGlyph extends StatelessWidget {
  const PbGlyph(
    this.shape, {
    super.key,
    this.size = 24,
    this.color,
    this.strokeWidth = 1.8,
  });

  final PbGlyphShape shape;
  final double size;

  /// Defaults to the ambient icon color.
  final Color? color;

  /// In the SVG's 24-unit space.
  final double strokeWidth;

  @override
  Widget build(BuildContext context) {
    final color =
        this.color ?? IconTheme.of(context).color ?? const Color(0xFFEEF2F8);
    return SizedBox.square(
      dimension: size,
      child: CustomPaint(
        painter: _GlyphPainter(shape, color, strokeWidth),
      ),
    );
  }
}

class _GlyphPainter extends CustomPainter {
  _GlyphPainter(this.shape, this.color, this.strokeWidth);

  final PbGlyphShape shape;
  final Color color;
  final double strokeWidth;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 24, size.height / 24);
    final stroke = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = strokeWidth
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round
      ..isAntiAlias = true;
    final fill = Paint()
      ..color = color
      ..style = PaintingStyle.fill
      ..isAntiAlias = true;

    switch (shape) {
      case PbGlyphShape.memo:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(4, 3, 16, 18), const Radius.circular(3)),
          stroke,
        );
        canvas.drawPath(
          Path()
            // A tick, then two lines of text.
            ..moveTo(7.5, 8.5)
            ..lineTo(9, 10)
            ..lineTo(11.5, 7.5)
            ..moveTo(13.5, 9)
            ..lineTo(16.5, 9)
            ..moveTo(7.5, 13.5)
            ..lineTo(16.5, 13.5)
            ..moveTo(7.5, 17)
            ..lineTo(13.5, 17),
          stroke,
        );
      case PbGlyphShape.doc:
        canvas.drawPath(
          Path()
            // The page, its top right corner folded.
            ..moveTo(14.5, 3)
            ..lineTo(7, 3)
            ..quadraticBezierTo(5, 3, 5, 5)
            ..lineTo(5, 19)
            ..quadraticBezierTo(5, 21, 7, 21)
            ..lineTo(17, 21)
            ..quadraticBezierTo(19, 21, 19, 19)
            ..lineTo(19, 7.5)
            ..close()
            ..moveTo(14.5, 3)
            ..lineTo(14.5, 7.5)
            ..lineTo(19, 7.5)
            // Lines of text.
            ..moveTo(8.5, 12)
            ..lineTo(15.5, 12)
            ..moveTo(8.5, 15.5)
            ..lineTo(15.5, 15.5)
            ..moveTo(8.5, 8.5)
            ..lineTo(11, 8.5),
          stroke,
        );
      case PbGlyphShape.photos:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(3, 5, 18, 14), const Radius.circular(3)),
          stroke,
        );
        canvas.drawCircle(const Offset(8.5, 10), 1.5, stroke);
        canvas.drawPath(
          Path()
            ..moveTo(21, 15)
            ..lineTo(16.5, 10.5)
            ..lineTo(9, 18),
          stroke,
        );
      case PbGlyphShape.audio:
        final bars = Path()
          ..moveTo(4, 10)
          ..lineTo(4, 14)
          ..moveTo(8, 6)
          ..lineTo(8, 18)
          ..moveTo(12, 9)
          ..lineTo(12, 15)
          ..moveTo(16, 4)
          ..lineTo(16, 20)
          ..moveTo(20, 10)
          ..lineTo(20, 14);
        canvas.drawPath(bars, stroke);
      case PbGlyphShape.me:
        canvas.drawCircle(const Offset(12, 8), 4, stroke);
        canvas.drawPath(
          Path()
            ..moveTo(4.5, 20)
            ..cubicTo(5.7, 16.4, 8.5, 14.5, 12, 14.5)
            ..cubicTo(15.5, 14.5, 18.3, 16.4, 19.5, 20),
          stroke,
        );
      case PbGlyphShape.home:
      case PbGlyphShape.homeHollow:
        canvas.drawPath(
          Path()
            ..moveTo(4, 11.2)
            ..lineTo(12, 4.5)
            ..lineTo(20, 11.2)
            ..lineTo(20, 19)
            ..arcToPoint(const Offset(18.5, 20.5),
                radius: const Radius.circular(1.5))
            ..lineTo(5.5, 20.5)
            ..arcToPoint(const Offset(4, 19),
                radius: const Radius.circular(1.5))
            ..close(),
          stroke,
        );
        canvas.drawCircle(const Offset(12, 14.2), 2,
            shape == PbGlyphShape.home ? fill : stroke);
      case PbGlyphShape.burst:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(3, 8, 13, 13), const Radius.circular(2.5)),
          stroke,
        );
        canvas.drawPath(
          Path()
            ..moveTo(8, 3.5)
            ..lineTo(18.5, 3.5)
            ..arcToPoint(const Offset(21, 6),
                radius: const Radius.circular(2.5))
            ..lineTo(21, 16.5),
          stroke,
        );
      case PbGlyphShape.play:
        canvas.drawPath(
          Path()
            ..moveTo(6, 3.5)
            ..lineTo(6, 20.5)
            ..lineTo(21, 12)
            ..close(),
          fill,
        );
      case PbGlyphShape.upload:
        canvas.drawPath(
          Path()
            ..moveTo(12, 19)
            ..lineTo(12, 6)
            ..moveTo(6.5, 11.5)
            ..lineTo(12, 6)
            ..lineTo(17.5, 11.5),
          stroke,
        );
      case PbGlyphShape.app:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(7, 7, 13, 13), const Radius.circular(3)),
          stroke,
        );
        canvas.drawPath(
          Path()
            ..moveTo(4, 16)
            ..lineTo(4, 6.5)
            ..arcToPoint(const Offset(6.5, 4),
                radius: const Radius.circular(2.5))
            ..lineTo(16, 4)
            ..moveTo(9.5, 17)
            ..lineTo(12.7, 13.4)
            ..lineTo(15, 15.6)
            ..lineTo(16.6, 14),
          stroke,
        );
      case PbGlyphShape.phone:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(7, 3, 10, 18), const Radius.circular(2.5)),
          stroke,
        );
        canvas.drawLine(const Offset(11, 18), const Offset(13, 18), stroke);
      case PbGlyphShape.relay:
        canvas.drawCircle(const Offset(12, 12), 2.5, stroke);
        canvas.drawPath(
          Path()
            ..moveTo(12, 3)
            ..lineTo(12, 9.5)
            ..moveTo(12, 14.5)
            ..lineTo(12, 21)
            ..moveTo(3, 12)
            ..lineTo(9.5, 12)
            ..moveTo(14.5, 12)
            ..lineTo(21, 12),
          stroke,
        );
      case PbGlyphShape.mic:
        canvas.drawRRect(
          RRect.fromRectAndRadius(
              const Rect.fromLTWH(9, 3, 6, 11), const Radius.circular(3)),
          stroke,
        );
        canvas.drawPath(
          Path()
            ..moveTo(5.5, 11)
            ..arcToPoint(const Offset(18.5, 11),
                radius: const Radius.circular(6.5), clockwise: false)
            ..moveTo(12, 17.5)
            ..lineTo(12, 21),
          stroke,
        );
      case PbGlyphShape.chevron:
        canvas.drawPath(
          Path()
            ..moveTo(9, 6)
            ..lineTo(15, 12)
            ..lineTo(9, 18),
          stroke,
        );
    }
    canvas.restore();
  }

  @override
  bool shouldRepaint(_GlyphPainter old) =>
      old.shape != shape ||
      old.color != color ||
      old.strokeWidth != strokeWidth;
}
