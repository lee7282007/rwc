import 'package:flutter/material.dart';

import '../../theme/pb_theme.dart';

// What the photo viewer and the material viewer draw over a picture.

/// The chrome over the photo: see-through bg under icons and text.
const Color kViewerChrome = PbColors.overlay;

/// A round chrome button's look.
const BoxDecoration kViewerChromeCircle = BoxDecoration(
  color: kViewerChrome,
  shape: BoxShape.circle,
  border: Border.fromBorderSide(BorderSide(color: PbColors.hairline)),
);

/// The window bg at [alpha], for the fades behind the top and bottom bars.
Color viewerFade(double alpha) => PbColors.bg.withValues(alpha: alpha);

const TextStyle kViewerInfoText = TextStyle(
  color: PbColors.text2,
  fontFamily: PbFonts.mono,
  fontFamilyFallback: PbFonts.monoFallback,
  fontSize: 12,
);

class ViewerArrowButton extends StatefulWidget {
  final IconData icon;
  final VoidCallback onTap;
  const ViewerArrowButton({super.key, required this.icon, required this.onTap});

  @override
  State<ViewerArrowButton> createState() => _ViewerArrowButtonState();
}

class _ViewerArrowButtonState extends State<ViewerArrowButton> {
  bool _hovering = false;

  @override
  Widget build(BuildContext context) {
    return MouseRegion(
      onEnter: (_) => setState(() => _hovering = true),
      onExit: (_) => setState(() => _hovering = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: AnimatedOpacity(
          opacity: _hovering ? 1.0 : 0.3,
          duration: const Duration(milliseconds: 150),
          child: Container(
            width: 44,
            height: 44,
            decoration: kViewerChromeCircle,
            child: Icon(widget.icon, color: PbColors.text, size: 28),
          ),
        ),
      ),
    );
  }
}
