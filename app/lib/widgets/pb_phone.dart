import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';

/// Pieces the phone boards (design 2026-10-11) repeat from screen to screen:
/// the page title row, round header buttons, chips, setting rows.

/// Numbers, times and addresses on the phone.
TextStyle pbPhoneMono({
  double size = 12,
  double? height,
  Color color = PbColors.text2,
  FontWeight weight = FontWeight.w400,
}) =>
    TextStyle(
      fontFamily: PbFonts.mono,
      fontFamilyFallback: PbFonts.phoneMonoFallback,
      fontSize: size,
      height: height,
      color: color,
      fontWeight: weight,
      letterSpacing: 0,
    );

/// A tab's title row: 52 high under the status bar, the title in 30/38 bold
/// and the screen's round buttons on the right.
class PbPhoneHeader extends StatelessWidget {
  const PbPhoneHeader(
      {super.key, required this.title, this.actions = const []});

  final String title;
  final List<Widget> actions;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(20, 0, 16, 0),
      child: SizedBox(
        height: 52,
        child: Row(
          children: [
            Expanded(
              child: Text(
                title,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 30,
                  height: 38 / 30,
                  fontWeight: FontWeight.w700,
                  letterSpacing: 0.5,
                ),
              ),
            ),
            for (var i = 0; i < actions.length; i++) ...[
              if (i > 0) const SizedBox(width: 8),
              actions[i],
            ],
          ],
        ),
      ),
    );
  }
}

/// A 44 pt round button on the surface color with a hairline edge.
class PbCircleButton extends StatelessWidget {
  const PbCircleButton({
    super.key,
    required this.icon,
    required this.onTap,
    this.tooltip,
    this.background = PbColors.surface,
    this.foreground = PbColors.text,
    this.border = PbColors.hairline,
    this.size = 44,
    this.iconSize = 20,
  });

  final Widget icon;
  final VoidCallback? onTap;
  final String? tooltip;
  final Color background;
  final Color foreground;
  final Color? border;
  final double size;
  final double iconSize;

  @override
  Widget build(BuildContext context) {
    Widget button = Material(
      color: background,
      shape: CircleBorder(
        side: border == null ? BorderSide.none : BorderSide(color: border!),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: SizedBox.square(
          dimension: size,
          child: IconTheme.merge(
            data: IconThemeData(color: foreground, size: iconSize),
            child: Center(child: icon),
          ),
        ),
      ),
    );
    if (tooltip != null) button = Tooltip(message: tooltip!, child: button);
    return button;
  }
}

/// A small rounded chip in a tone's tint: 已连接, 离线, a recording's state.
class PbChip extends StatelessWidget {
  const PbChip({
    super.key,
    required this.label,
    required this.color,
    this.icon,
    this.dot = false,
    this.glow = false,
    this.height = 24,
  });

  final String label;
  final Color color;
  final IconData? icon;

  /// A round dot before the label; [glow] lights it up.
  final bool dot;
  final bool glow;
  final double height;

  @override
  Widget build(BuildContext context) {
    return Container(
      height: height,
      padding: EdgeInsets.fromLTRB(dot || icon != null ? 8 : 10, 0, 10, 0),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(height / 2),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (dot) ...[
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                color: color,
                shape: BoxShape.circle,
                boxShadow: glow
                    ? [
                        BoxShadow(
                          color: color.withValues(alpha: 0.9),
                          blurRadius: 8,
                        ),
                      ]
                    : null,
              ),
            ),
            const SizedBox(width: 6),
          ] else if (icon != null) ...[
            Icon(icon, size: 13, color: color),
            const SizedBox(width: 4),
          ],
          Flexible(
            child: Text(
              label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: color,
                fontSize: 11.5,
                height: 16 / 11.5,
                fontWeight: FontWeight.w600,
                letterSpacing: 0,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// The 34 pt rounded square in front of a setting.
class PbIconSquare extends StatelessWidget {
  const PbIconSquare({
    super.key,
    required this.icon,
    this.color = PbColors.text2,
    this.background = PbColors.surface2,
    this.size = 34,
  });

  final IconData icon;
  final Color color;
  final Color background;
  final double size;

  @override
  Widget build(BuildContext context) {
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(size * 11 / 34),
      ),
      child: Icon(icon, color: color, size: size * 18 / 34),
    );
  }
}

/// One setting in a surface card: icon square, 15/21 label, 12/17 hint,
/// and whatever sits on the right (a switch, a chevron).
class PbSettingRow extends StatelessWidget {
  const PbSettingRow({
    super.key,
    required this.icon,
    required this.title,
    this.subtitle,
    this.subtitleWidget,
    this.subtitleLines = 1,
    this.trailing,
    this.onTap,
  });

  final IconData icon;
  final String title;
  final String? subtitle;

  /// In place of [subtitle], for a hint that mixes fonts.
  final Widget? subtitleWidget;
  final int subtitleLines;
  final Widget? trailing;
  final VoidCallback? onTap;

  static const TextStyle subtitleStyle = TextStyle(
    color: PbColors.text2,
    fontSize: 12,
    height: 17 / 12,
    letterSpacing: 0,
  );

  @override
  Widget build(BuildContext context) {
    return InkWell(
      onTap: onTap,
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: 62),
        child: Padding(
          padding: EdgeInsets.fromLTRB(14, 10, trailing == null ? 14 : 8, 10),
          child: Row(
            children: [
              PbIconSquare(icon: icon),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(
                      title,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 15,
                        height: 21 / 15,
                        fontWeight: FontWeight.w600,
                        letterSpacing: 0,
                      ),
                    ),
                    if (subtitleWidget != null || subtitle != null) ...[
                      const SizedBox(height: 1),
                      subtitleWidget ??
                          Text(
                            subtitle!,
                            maxLines: subtitleLines,
                            overflow: TextOverflow.ellipsis,
                            style: subtitleStyle,
                          ),
                    ],
                  ],
                ),
              ),
              if (trailing != null) ...[
                const SizedBox(width: 8),
                trailing!,
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// The chevron after a setting that opens a page.
class PbChevron extends StatelessWidget {
  const PbChevron({super.key});

  @override
  Widget build(BuildContext context) => const Padding(
        padding: EdgeInsets.only(right: 6),
        child:
            Icon(Icons.chevron_right_rounded, size: 20, color: PbColors.text3),
      );
}

/// The hairline between settings, starting under their labels.
class PbRowDivider extends StatelessWidget {
  const PbRowDivider({super.key});

  @override
  Widget build(BuildContext context) => const Divider(
      height: 1, thickness: 1, indent: 60, color: PbColors.hairline);
}

/// A surface card, radius 22, hairline edge, its rows clipped to it.
class PbSurfaceCard extends StatelessWidget {
  const PbSurfaceCard({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: PbColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.card),
        side: const BorderSide(color: PbColors.hairline),
      ),
      clipBehavior: Clip.antiAlias,
      child: child,
    );
  }
}
