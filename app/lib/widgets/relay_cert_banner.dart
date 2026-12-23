import 'package:flutter/material.dart';

/// The amber warning strip for the relay certificate (中转证书到期提醒) and
/// the node's data drive (移动硬盘状态提醒), shared by the desktop settings
/// and the phone's photo header.
///
/// Solid, not tinted: in the phone's scrolled header it sits over photos,
/// where a 10 % tint was unreadable. On white it looks the same as one.
///
/// Under a dark theme (the desktop's and the phone's) it is the design's
/// coral warning instead: a coral tint over the dark surface, still solid.
class RelayCertBanner extends StatelessWidget {
  const RelayCertBanner({super.key, required this.text, this.maxLines = 2});

  final String text;

  /// Two on the phone, whose header leaves room for two. The desktop's
  /// 移动硬盘 warnings allow three, so a long drive name with the longest
  /// repair steps is never cut off at the smallest window.
  final int maxLines;

  @override
  Widget build(BuildContext context) {
    final dark = Theme.of(context).brightness == Brightness.dark;
    // The palette's surface and coral (theme/pb_theme.dart).
    const darkSurface = Color(0xFF121A2B);
    const coral = Color(0xFFFF8B73);
    final background = dark
        ? Color.alphaBlend(coral.withValues(alpha: 0.12), darkSurface)
        : Color.alphaBlend(Colors.orange.withValues(alpha: 0.10), Colors.white);
    final foreground = dark ? coral : Colors.orange.shade900;
    return Container(
      width: double.infinity,
      padding: dark
          ? const EdgeInsets.symmetric(horizontal: 12, vertical: 10)
          : const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(dark ? 16 : 10),
        border: dark ? Border.all(color: coral.withValues(alpha: 0.30)) : null,
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.warning_amber_rounded,
              size: 16, color: dark ? coral : Colors.orange.shade700),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              text,
              maxLines: maxLines,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: foreground,
                fontSize: 12.5,
                height: 1.3,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
        ],
      ),
    );
  }
}
