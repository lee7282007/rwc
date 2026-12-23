import 'package:flutter/material.dart';
import 'package:cached_network_image/cached_network_image.dart';

import '../theme/pb_theme.dart';

class PhotoTile extends StatelessWidget {
  final String thumbUrl;
  final String tinyUrl;
  final bool isVideo;

  /// Credentials for the image requests. CachedNetworkImage opens its own
  /// connections, so headers have to be handed to it explicitly.
  final Map<String, String> headers;

  const PhotoTile({
    super.key,
    required this.thumbUrl,
    required this.tinyUrl,
    this.isVideo = false,
    this.headers = const {},
  });

  @override
  Widget build(BuildContext context) {
    return Stack(
      fit: StackFit.expand,
      children: [
        // Progressive loading: tiny (blurred placeholder) → thumb
        CachedNetworkImage(
          imageUrl: thumbUrl,
          httpHeaders: headers,
          fit: BoxFit.cover,
          placeholder: (_, __) => CachedNetworkImage(
            imageUrl: tinyUrl,
            httpHeaders: headers,
            fit: BoxFit.cover,
            placeholder: (_, __) => const ColoredBox(color: PbColors.surface2),
            errorWidget: (_, __, ___) =>
                const ColoredBox(color: PbColors.surface2),
          ),
          errorWidget: (_, __, ___) => const ColoredBox(
            color: PbColors.surface2,
            child: Icon(Icons.broken_image_outlined,
                color: PbColors.text3, size: 24),
          ),
        ),
        // Video indicator
        if (isVideo)
          const Positioned(
            bottom: 4,
            right: 4,
            child: Icon(Icons.play_circle_fill_rounded,
                color: Colors.white, size: 20),
          ),
      ],
    );
  }
}
