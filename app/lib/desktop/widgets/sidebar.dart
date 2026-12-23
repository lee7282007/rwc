import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import '../../services/relay_cert_status.dart';
import '../../theme/pb_theme.dart';
import '../wechat_keys.dart';

// The sidebar's colors before the dark redesign, kept as names for the
// palette in [PbColors].
const Color kSidebarBg = PbColors.sidebar;
const Color kSidebarBorder = PbColors.hairline;
const Color kSidebarSelected = PbColors.amberTint;
const Color kSidebarText = PbColors.text;
const Color kSecondaryText = PbColors.text2;
const Color kAccent = PbColors.amber;

/// The sidebar's width until its edge is dragged (and after a double click
/// on the edge).
const double kSidebarWidth = 240;

/// How narrow and how wide the sidebar's edge can be dragged with its words
/// showing.
const double kSidebarMinWidth = 180;
const double kSidebarMaxWidth = 360;

/// Dragged narrower than this, the sidebar folds to icons only; dragged back
/// past it, the words come back.
const double kSidebarFoldBelow = 130;

/// The sidebar on a narrow window: icons only.
const double kSidebarCompactWidth = 72;

/// Below this window width the sidebar shows icons only, so the page keeps
/// room (the window is at least 900 wide). That is at the default width; a
/// wider or narrower sidebar moves it so the page keeps the same room.
const double kSidebarCompactBelow = 1080;

enum SidebarPage {
  photos,
  albums,
  materials,
  people,
  map,
  recordings,
  documents,
  projects,
  devices,
  settings
}

class Sidebar extends StatelessWidget {
  final SidebarPage selected;
  final ValueChanged<SidebarPage> onSelect;
  final bool serverRunning;
  final String? userEmail;
  final VoidCallback? onLoginTap;

  /// The relay certificate warning (中转证书到期提醒), or null when there is
  /// nothing to warn about.
  final String? relayCertWarning;

  /// The data drive warning (移动硬盘状态提醒) in full, for the tooltip, and
  /// its few words for the line itself. It shows only when both are given.
  final String? storageWarning;
  final String? storageLabel;

  /// This computer's name, under 任我存, or null to leave it out.
  final String? hostName;

  /// WeChat's keys need fetching again (微信需要重新获取密钥).
  final bool wechatKeysWarning;

  /// Icons only, for a narrow window; the words show on hover.
  final bool compact;

  /// The width with the words showing; [kSidebarCompactWidth] when [compact].
  final double width;

  const Sidebar({
    super.key,
    required this.selected,
    required this.onSelect,
    required this.serverRunning,
    this.userEmail,
    this.onLoginTap,
    this.relayCertWarning,
    this.storageWarning,
    this.storageLabel,
    this.hostName,
    this.wechatKeysWarning = false,
    this.compact = false,
    this.width = kSidebarWidth,
  });

  bool get _storageShows =>
      (storageWarning?.isNotEmpty ?? false) &&
      (storageLabel?.isNotEmpty ?? false);

  @override
  Widget build(BuildContext context) {
    Widget nav(SidebarPage page, IconData icon, String label) => _NavItem(
          icon: icon,
          label: label,
          isSelected: selected == page,
          compact: compact,
          onTap: () => onSelect(page),
        );
    final warnings = [
      if (_storageShows) _Warning(storageLabel!, storageWarning!, drive: true),
      if (relayCertWarning case final warning?)
        _Warning(relayCertShortLabel(warning), warning),
      if (wechatKeysWarning)
        const _Warning(wechatKeysSidebarLabel, wechatKeysNotice),
    ];

    return Container(
      width: compact ? kSidebarCompactWidth : width,
      decoration: const BoxDecoration(
        color: PbColors.sidebar,
        border: Border(right: BorderSide(color: Color(0x0FFFFFFF))),
      ),
      padding: compact
          ? const EdgeInsets.fromLTRB(12, 0, 12, 18)
          : const EdgeInsets.fromLTRB(14, 0, 14, 18),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // The window has no title bar: the top of the sidebar, under the
          // window buttons, moves the window.
          DragToMoveArea(
            child: Padding(
              // On a Mac, room for the window buttons above.
              padding: EdgeInsets.fromLTRB(
                  compact ? 0 : 8,
                  Platform.isMacOS ? (compact ? 40 : 34) : 18,
                  compact ? 0 : 8,
                  22),
              child: _Brand(hostName: hostName, compact: compact),
            ),
          ),
          Expanded(
            child: SingleChildScrollView(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  nav(SidebarPage.photos, Icons.photo_outlined, '图片'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.albums, Icons.collections_outlined, '相册'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.materials, Icons.perm_media_outlined, '素材'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.people, Icons.people_alt_outlined, '人物'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.map, Icons.place_outlined, '地图'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.recordings, Icons.graphic_eq_rounded, '录音'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.documents, Icons.description_outlined, '文档'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.projects, Icons.folder_copy_outlined, '项目'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.devices, Icons.devices_outlined, '设备'),
                  const SizedBox(height: 4),
                  nav(SidebarPage.settings, Icons.tune_rounded, '设置'),
                ],
              ),
            ),
          ),
          const SizedBox(height: 16),
          // The app opens on 图片, and 设置 may not be visited for days:
          // the warnings sit with the node status, on every page. A drive
          // that stops backup comes first.
          if (compact)
            _CompactStatus(
              serverRunning: serverRunning,
              userEmail: userEmail,
              onLoginTap: onLoginTap,
              warnings: warnings,
              onWarningTap: () => onSelect(SidebarPage.settings),
            )
          else
            _StatusCard(
              serverRunning: serverRunning,
              userEmail: userEmail,
              onLoginTap: onLoginTap,
              warnings: warnings,
              onWarningTap: () => onSelect(SidebarPage.settings),
            ),
        ],
      ),
    );
  }
}

/// The amber app glyph, 任我存, and the computer's name.
class _Brand extends StatelessWidget {
  final String? hostName;

  /// The glyph alone, the names on hover.
  final bool compact;

  const _Brand({this.hostName, this.compact = false});

  @override
  Widget build(BuildContext context) {
    final host = hostName;
    final glyph = Container(
      width: 40,
      height: 40,
      decoration: BoxDecoration(
        color: PbColors.amber,
        borderRadius: BorderRadius.circular(13),
      ),
      alignment: Alignment.center,
      child: const CustomPaint(
        size: Size(22, 22),
        painter: _GlyphPainter(PbColors.onAmber),
      ),
    );
    if (compact) {
      return Center(
        child: Tooltip(
          message: host == null || host.isEmpty ? '任我存' : '任我存 · $host',
          child: glyph,
        ),
      );
    }
    return Row(
      children: [
        glyph,
        const SizedBox(width: 12),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              const Text(
                '任我存',
                style: TextStyle(
                  color: PbColors.text,
                  fontSize: 17,
                  height: 22 / 17,
                  fontWeight: FontWeight.w700,
                ),
              ),
              if (host != null && host.isNotEmpty) ...[
                const SizedBox(height: 1),
                Text(
                  host,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    color: PbColors.text4,
                    fontFamily: PbFonts.mono,
                    fontFamilyFallback: PbFonts.monoFallback,
                    fontSize: 11,
                    height: 16 / 11,
                  ),
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }
}

class _NavItem extends StatelessWidget {
  final IconData icon;
  final String label;
  final bool isSelected;
  final bool compact;
  final VoidCallback onTap;

  const _NavItem({
    required this.icon,
    required this.label,
    required this.isSelected,
    required this.onTap,
    this.compact = false,
  });

  @override
  Widget build(BuildContext context) {
    final color = isSelected ? PbColors.amber : PbColors.text2;
    if (compact) {
      return Tooltip(
        message: label,
        waitDuration: const Duration(milliseconds: 300),
        child: MouseRegion(
          cursor: SystemMouseCursors.click,
          child: GestureDetector(
            onTap: onTap,
            child: AnimatedContainer(
              duration: const Duration(milliseconds: 100),
              height: 44,
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(PbRadii.navPill),
                color: isSelected ? PbColors.amberTint : Colors.transparent,
              ),
              child: Icon(icon, color: color, size: 20, semanticLabel: label),
            ),
          ),
        ),
      );
    }
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      child: GestureDetector(
        onTap: onTap,
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 100),
          height: 44,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(PbRadii.navPill),
            color: isSelected ? PbColors.amberTint : Colors.transparent,
          ),
          child: Row(
            children: [
              Icon(icon, color: color, size: 20),
              const SizedBox(width: 12),
              Expanded(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    color: color,
                    fontSize: 14,
                    fontWeight: isSelected ? FontWeight.w600 : FontWeight.w500,
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// A warning for the status card: a few words, and the full text for the
/// tooltip.
class _Warning {
  final String label;
  final String tooltip;

  /// The data drive's, which gets the drive icon.
  final bool drive;

  const _Warning(this.label, this.tooltip, {this.drive = false});
}

/// The node's status at the bottom of the sidebar. Calm and amber when all
/// is well; with a coral edge, and the first warning as its title, when the
/// data drive or the relay certificate needs a look. Each warning shows the
/// full text on hover and clicks through to 设置, where it is spelled out.
class _StatusCard extends StatelessWidget {
  final bool serverRunning;
  final String? userEmail;
  final VoidCallback? onLoginTap;
  final List<_Warning> warnings;
  final VoidCallback onWarningTap;

  const _StatusCard({
    required this.serverRunning,
    required this.userEmail,
    required this.onLoginTap,
    required this.warnings,
    required this.onWarningTap,
  });

  static const _titleStyle = TextStyle(
    color: PbColors.text,
    fontSize: 14,
    height: 20 / 14,
    fontWeight: FontWeight.w700,
  );

  @override
  Widget build(BuildContext context) {
    final warn = warnings.isNotEmpty || !serverRunning;
    final nodeLine = serverRunning ? '节点运行中' : '节点已停止';
    final first = warnings.isEmpty ? null : warnings.first;

    final Widget title = first == null
        ? Text(nodeLine, style: _titleStyle)
        : _WarningTap(
            warning: first,
            onTap: onWarningTap,
            child: Text(
              first.label,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: _titleStyle,
            ),
          );

    final lines = <Widget>[
      for (final w in warnings.skip(1))
        _WarningTap(
          warning: w,
          onTap: onWarningTap,
          child: _DotLine(text: w.label, dot: PbColors.coral),
        ),
      if (first != null)
        _DotLine(
          text: nodeLine,
          dot: serverRunning ? PbColors.amber : PbColors.coral,
        ),
      _AccountLine(userEmail: userEmail, onLoginTap: onLoginTap),
    ];

    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(PbRadii.statusCard),
        border: Border.all(
            color: warn ? PbColors.coralBorder : PbColors.amberTintBorder),
        color: warn ? PbColors.surface : null,
        gradient: warn
            ? null
            : RadialGradient(
                center: Alignment.topLeft,
                radius: 1.6,
                transform: const _GlowShape(),
                colors: [
                  Color.alphaBlend(
                      PbColors.amber.withValues(alpha: 0.18), PbColors.surface),
                  PbColors.surface,
                ],
                stops: const [0, 0.58],
              ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              _StatusIcon(
                warn: warn,
                drive: first?.drive ?? false,
              ),
              const SizedBox(width: 10),
              Expanded(child: title),
            ],
          ),
          const SizedBox(height: 12),
          for (var i = 0; i < lines.length; i++) ...[
            if (i > 0) const SizedBox(height: 6),
            lines[i],
          ],
        ],
      ),
    );
  }
}

/// The status card on a narrow sidebar: its icon, everything it would say
/// on hover, and a click to what needs doing (设置, or signing in).
class _CompactStatus extends StatelessWidget {
  final bool serverRunning;
  final String? userEmail;
  final VoidCallback? onLoginTap;
  final List<_Warning> warnings;
  final VoidCallback onWarningTap;

  const _CompactStatus({
    required this.serverRunning,
    required this.userEmail,
    required this.onLoginTap,
    required this.warnings,
    required this.onWarningTap,
  });

  @override
  Widget build(BuildContext context) {
    final warn = warnings.isNotEmpty || !serverRunning;
    final lines = [
      for (final w in warnings) w.tooltip,
      serverRunning ? '节点运行中' : '节点已停止',
      userEmail ?? '未登录 · 点此登录',
    ];
    final VoidCallback? tap = warn
        ? onWarningTap
        : userEmail == null
            ? onLoginTap
            : null;
    return Center(
      child: Tooltip(
        message: lines.join('\n'),
        waitDuration: const Duration(milliseconds: 300),
        child: MouseRegion(
          cursor: tap == null ? MouseCursor.defer : SystemMouseCursors.click,
          child: GestureDetector(
            behavior: HitTestBehavior.opaque,
            onTap: tap,
            child: Padding(
              padding: const EdgeInsets.all(6),
              child: _StatusIcon(
                warn: warn,
                drive: warnings.isNotEmpty && warnings.first.drive,
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Stretches the status card's glow into the design's 140% × 160% ellipse
/// from the top left corner (the gradient itself is a circle of 1.6 × the
/// card's short side).
class _GlowShape extends GradientTransform {
  const _GlowShape();

  @override
  Matrix4? transform(Rect bounds, {TextDirection? textDirection}) {
    final base = 1.6 * bounds.shortestSide;
    if (base == 0) return null;
    return Matrix4.identity()
      ..translateByDouble(bounds.left, bounds.top, 0, 1)
      ..scaleByDouble(
          1.4 * bounds.width / base, 1.6 * bounds.height / base, 1, 1)
      ..translateByDouble(-bounds.left, -bounds.top, 0, 1);
  }
}

/// A warning's words: the full text on hover, and a click through to 设置.
class _WarningTap extends StatelessWidget {
  final _Warning warning;
  final VoidCallback onTap;
  final Widget child;

  const _WarningTap({
    required this.warning,
    required this.onTap,
    required this.child,
  });

  @override
  Widget build(BuildContext context) {
    return Tooltip(
      message: warning.tooltip,
      waitDuration: const Duration(milliseconds: 300),
      child: MouseRegion(
        cursor: SystemMouseCursors.click,
        child: GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTap: onTap,
          child: child,
        ),
      ),
    );
  }
}

/// The 34 px round icon at the top of the status card: the glowing home when
/// all is well, the dashed drive (or a warning sign) when not.
class _StatusIcon extends StatelessWidget {
  final bool warn;
  final bool drive;

  const _StatusIcon({required this.warn, required this.drive});

  @override
  Widget build(BuildContext context) {
    if (!warn) {
      return Container(
        width: 34,
        height: 34,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          // Opaque, so the glow shows only around the disc as in the
          // design: the amber tint over the card's glow behind it.
          color: Color.alphaBlend(
            PbColors.amberTint,
            Color.alphaBlend(
                PbColors.amber.withValues(alpha: 0.14), PbColors.surface),
          ),
          boxShadow: [
            BoxShadow(
              color: PbColors.amber.withValues(alpha: 0.35),
              blurRadius: 18,
            ),
          ],
        ),
        child: const Icon(Icons.home_outlined, size: 18, color: PbColors.amber),
      );
    }
    return CustomPaint(
      painter: const _DashedCirclePainter(),
      child: SizedBox(
        width: 34,
        height: 34,
        child: drive
            ? const CustomPaint(painter: _DrivePainter(PbColors.text3))
            : const Icon(Icons.warning_amber_rounded,
                size: 18, color: PbColors.coral),
      ),
    );
  }
}

class _DotLine extends StatelessWidget {
  final String text;
  final Color dot;
  final TextStyle? style;

  const _DotLine({required this.text, required this.dot, this.style});

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        Container(
          width: 6,
          height: 6,
          decoration: BoxDecoration(shape: BoxShape.circle, color: dot),
        ),
        const SizedBox(width: 8),
        Expanded(
          child: Text(
            text,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
              color: PbColors.text2,
              fontSize: 12,
              height: 17 / 12,
            ).merge(style),
          ),
        ),
      ],
    );
  }
}

/// Who is signed in, or a link to sign in.
class _AccountLine extends StatelessWidget {
  final String? userEmail;
  final VoidCallback? onLoginTap;

  const _AccountLine({this.userEmail, this.onLoginTap});

  @override
  Widget build(BuildContext context) {
    final email = userEmail;
    if (email != null) {
      return _DotLine(text: email, dot: PbColors.green);
    }
    return MouseRegion(
      cursor: onLoginTap == null ? MouseCursor.defer : SystemMouseCursors.click,
      child: GestureDetector(
        behavior: HitTestBehavior.opaque,
        onTap: onLoginTap,
        child: const _DotLine(
          text: '未登录 · 点此登录',
          dot: PbColors.coral,
          style: TextStyle(
            color: PbColors.amber,
            decoration: TextDecoration.underline,
            decorationColor: PbColors.amber,
          ),
        ),
      ),
    );
  }
}

/// The app glyph from the design: a photo card over a stack.
class _GlyphPainter extends CustomPainter {
  final Color color;

  const _GlyphPainter(this.color);

  @override
  void paint(Canvas canvas, Size size) {
    final s = size.width / 24;
    canvas.scale(s);
    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.9
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round;
    canvas.drawRRect(
      RRect.fromRectAndRadius(
          const Rect.fromLTWH(7, 7, 13, 13), const Radius.circular(3)),
      paint,
    );
    canvas.drawPath(
      Path()
        ..moveTo(4, 16)
        ..lineTo(4, 6.5)
        ..arcToPoint(const Offset(6.5, 4), radius: const Radius.circular(2.5))
        ..lineTo(16, 4),
      paint,
    );
    canvas.drawPath(
      Path()
        ..moveTo(9.5, 17)
        ..lineTo(12.7, 13.4)
        ..lineTo(15, 15.6)
        ..lineTo(16.6, 14),
      paint,
    );
  }

  @override
  bool shouldRepaint(_GlyphPainter old) => old.color != color;
}

/// An external drive: a rounded box with a light and a slot.
class _DrivePainter extends CustomPainter {
  final Color color;

  const _DrivePainter(this.color);

  @override
  void paint(Canvas canvas, Size size) {
    const box = 18.0;
    canvas.translate((size.width - box) / 2, (size.height - box) / 2);
    canvas.scale(box / 24);
    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.8
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round;
    canvas.drawRRect(
      RRect.fromRectAndRadius(
          const Rect.fromLTWH(3, 6, 18, 12), const Radius.circular(3)),
      paint,
    );
    canvas.drawLine(const Offset(7, 14), const Offset(7.01, 14), paint);
    canvas.drawLine(const Offset(11, 14), const Offset(17, 14), paint);
  }

  @override
  bool shouldRepaint(_DrivePainter old) => old.color != color;
}

/// The surface2 disc with a dashed rim behind a warning icon.
class _DashedCirclePainter extends CustomPainter {
  const _DashedCirclePainter();

  @override
  void paint(Canvas canvas, Size size) {
    final center = size.center(Offset.zero);
    final radius = size.shortestSide / 2;
    canvas.drawCircle(center, radius, Paint()..color = PbColors.surface2);
    final rim = Paint()
      ..color = Colors.white.withValues(alpha: 0.22)
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5;
    final r = radius - 0.75;
    const dashes = 18;
    const sweep = 2 * math.pi / dashes;
    final rect = Rect.fromCircle(center: center, radius: r);
    for (var i = 0; i < dashes; i++) {
      canvas.drawArc(rect, i * sweep, sweep * 0.55, false, rim);
    }
  }

  @override
  bool shouldRepaint(_DashedCirclePainter old) => false;
}
