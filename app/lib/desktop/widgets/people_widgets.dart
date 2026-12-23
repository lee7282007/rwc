import 'package:flutter/material.dart';

import '../../models/person.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';

/// A face cut from its photo by the node (loopback, memory only). Without a
/// crop (no node, no preview yet) it shows a face icon on a dark disc.
class FaceCrop extends StatelessWidget {
  const FaceCrop({
    super.key,
    required this.api,
    required this.face,
    this.size = 96,
    this.circle = true,
  });

  final ApiService api;
  final FaceRef face;
  final double size;
  final bool circle;

  @override
  Widget build(BuildContext context) {
    // Ask for the pixels the screen shows; the node serves 48 to 320.
    final ratio = MediaQuery.maybeDevicePixelRatioOf(context) ?? 2;
    final pixels = (size * ratio).round().clamp(48, 320);
    final image = Image.network(
      api.faceCropUrl(face, size: pixels),
      width: size,
      height: size,
      fit: BoxFit.cover,
      errorBuilder: (_, __, ___) => FacePlaceholder(size: size, circle: circle),
    );
    return SizedBox(
      width: size,
      height: size,
      child: circle
          ? ClipOval(child: image)
          : ClipRRect(
              borderRadius: BorderRadius.circular(PbRadii.thumb), child: image),
    );
  }
}

/// The face shown where there is no crop.
class FacePlaceholder extends StatelessWidget {
  const FacePlaceholder({super.key, this.size = 96, this.circle = true});

  final double size;
  final bool circle;

  @override
  Widget build(BuildContext context) {
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: PbColors.surface2,
        shape: circle ? BoxShape.circle : BoxShape.rectangle,
        borderRadius: circle ? null : BorderRadius.circular(PbRadii.thumb),
      ),
      child:
          Icon(Icons.face_outlined, color: PbColors.text3, size: size * 0.45),
    );
  }
}

/// A small status pill under a person's name.
class _Badge extends StatelessWidget {
  const _Badge(this.text, {required this.color, required this.background});

  final String text;
  final Color color;
  final Color background;

  @override
  Widget build(BuildContext context) {
    return Container(
      height: 22,
      padding: const EdgeInsets.symmetric(horizontal: 9),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(11),
      ),
      child: Center(
        widthFactor: 1,
        child: Text(text,
            style: TextStyle(
                color: color, fontSize: 11, fontWeight: FontWeight.w600)),
      ),
    );
  }
}

/// One person on the overview: a surface card with the clearest face, the
/// name, the number of photos and, for a group nobody has named, 待命名.
class PersonTile extends StatelessWidget {
  const PersonTile({
    super.key,
    required this.api,
    required this.card,
    required this.onTap,
    this.width = 168,
  });

  final ApiService api;
  final PersonCard card;
  final VoidCallback onTap;
  final double width;

  static const double avatar = 76;

  @override
  Widget build(BuildContext context) {
    final cover = card.cover;
    final radius = BorderRadius.circular(20);
    return SizedBox(
      width: width,
      child: Material(
        color: PbColors.surface,
        shape: RoundedRectangleBorder(
          borderRadius: radius,
          side: const BorderSide(color: PbColors.hairline),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          hoverColor: Colors.white.withValues(alpha: 0.03),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 18, 12, 16),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                cover == null
                    ? const FacePlaceholder(size: avatar)
                    : FaceCrop(api: api, face: cover, size: avatar),
                const SizedBox(height: 10),
                Text(
                  card.displayName,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  textAlign: TextAlign.center,
                  style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 15,
                    height: 21 / 15,
                    fontWeight: FontWeight.w700,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  '${card.photoCount} 张',
                  style: const TextStyle(
                    color: PbColors.text2,
                    fontFamily: PbFonts.mono,
                    fontFamilyFallback: PbFonts.monoFallback,
                    fontSize: 11.5,
                    height: 16 / 11.5,
                  ),
                ),
                const SizedBox(height: 10),
                // The slot is kept without a badge, so cards line up.
                SizedBox(
                  height: 22,
                  child: card.named || card.isMe
                      ? null
                      : const _Badge('待命名',
                          color: PbColors.amber,
                          background: PbColors.amberTint),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A grid of person tiles, each keyed `person-<key>`: as many columns as
/// fit cards of at least 168, stretched to fill the row.
class PeopleSection extends StatelessWidget {
  const PeopleSection({
    super.key,
    required this.api,
    required this.cards,
    required this.onOpen,
  });

  final ApiService api;
  final List<PersonCard> cards;
  final ValueChanged<PersonCard> onOpen;

  static const double _min = 168;
  static const double _gap = 12;

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, constraints) {
      final width = constraints.maxWidth;
      final columns =
          ((width + _gap) / (_min + _gap)).floor().clamp(1, 99).toInt();
      final tile = width.isFinite
          ? ((width - (columns - 1) * _gap) / columns).floorToDouble()
          : _min;
      return Wrap(
        spacing: _gap,
        runSpacing: _gap,
        children: [
          for (final card in cards)
            PersonTile(
              key: ValueKey('person-${card.key}'),
              api: api,
              card: card,
              width: tile,
              onTap: () => onOpen(card),
            ),
        ],
      );
    });
  }
}
