import 'dart:async';

import 'package:flutter/material.dart';

import '../../materials/material_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';

IconData materialIcon(String kind) => switch (kind) {
      materialVideo => Icons.movie_outlined,
      materialAudio => Icons.graphic_eq_rounded,
      _ => Icons.image_outlined,
    };

/// A material's cover, or the icon of its kind while it has none. A cover
/// still being made is asked after again, less and less often; only what is
/// on screen is built, so only that is asked after.
class MaterialThumb extends StatefulWidget {
  final ApiService api;
  final MaterialItem item;

  /// The item as it is once its cover is settled.
  final ValueChanged<MaterialItem> onChanged;

  const MaterialThumb({
    super.key,
    required this.api,
    required this.item,
    required this.onChanged,
  });

  @override
  State<MaterialThumb> createState() => _MaterialThumbState();
}

class _MaterialThumbState extends State<MaterialThumb> {
  static const _first = Duration(seconds: 2);
  static const _longest = Duration(seconds: 30);

  Timer? _again;
  Duration _wait = _first;

  @override
  void initState() {
    super.initState();
    _watch();
  }

  @override
  void didUpdateWidget(MaterialThumb old) {
    super.didUpdateWidget(old);
    if (old.item.id != widget.item.id ||
        old.item.thumbStatus != widget.item.thumbStatus) {
      _wait = _first;
      _watch();
    }
  }

  void _watch() {
    _again?.cancel();
    if (!widget.item.thumbPending || widget.item.deletedAt != null) return;
    _again = Timer(_wait, _look);
  }

  Future<void> _look() async {
    final id = widget.item.id;
    try {
      final now = (await widget.api.material(id)).item;
      if (!mounted || widget.item.id != id) return;
      if (!now.thumbPending) {
        widget.onChanged(now);
        return;
      }
    } catch (_) {
      if (!mounted || widget.item.id != id) return;
    }
    _wait = _wait * 2 > _longest ? _longest : _wait * 2;
    _watch();
  }

  @override
  void dispose() {
    _again?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final icon = ColoredBox(
      color: PbColors.surface2,
      child: Center(
        child: Icon(materialIcon(widget.item.kind),
            color: PbColors.text3, size: 34),
      ),
    );
    if (!widget.item.thumbReady) return icon;
    return Image.network(
      widget.api.materialThumbUrl(widget.item),
      headers: widget.api.mediaHeaders,
      fit: BoxFit.cover,
      cacheWidth: 480,
      errorBuilder: (_, __, ___) => icon,
    );
  }
}
