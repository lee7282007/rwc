import 'dart:async';
import 'dart:ui';

import 'package:flutter/material.dart';
import 'package:flutter_foreground_task/flutter_foreground_task.dart';
import '../apps/app_models.dart';
import '../apps/app_tab_view.dart';
import '../apps/app_tabs.dart';
import '../apps/apps_screen.dart';
import '../services/launch_actions.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_glyph.dart';
import 'documents_screen.dart';
import 'home_screen.dart';
import 'nodes_screen.dart';
import 'recordings_screen.dart';
import 'work_screen.dart';

/// The labels of the default tab bar. Apps can take tabs too (AppTabs); the
/// bar then shows their names.
const List<String> mainNavigationLabels = ['工作', '图片', '音频', '文档', '我的'];

/// Raised while a screen is in a mode that owns the bottom of the display —
/// photo multi-select puts its own action bar there, and two stacked bars read
/// as a bug.
final ValueNotifier<bool> hideMainNavigation = ValueNotifier(false);

/// The phone's own screens, always kept alive in this order whether or not
/// the layout shows their tab.
const List<String> _builtinStack = [
  workTab,
  photosTab,
  audioTab,
  docsTab,
  meTab
];

PbGlyphShape navGlyphFor(String tab) => switch (tab) {
      workTab => PbGlyphShape.memo,
      photosTab => PbGlyphShape.photos,
      audioTab => PbGlyphShape.audio,
      docsTab => PbGlyphShape.doc,
      meTab => PbGlyphShape.me,
      _ => PbGlyphShape.app,
    };

class MainScreen extends StatefulWidget {
  const MainScreen({super.key});

  @override
  State<MainScreen> createState() => _MainScreenState();
}

class _MainScreenState extends State<MainScreen> with WidgetsBindingObserver {
  final _apps = AppTabs.instance;

  /// The tab shown. 音频 may be shown without being in the bar: the 开始录音
  /// widget and icon menu lead there whatever the layout.
  String _selected = workTab;

  /// The apps given a tab so far, kept alive (in order) once opened.
  final List<String> _appStack = [];

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _apps.addListener(_layoutChanged);
    unawaited(_apps.start());
    LaunchActions.startRecording.addListener(_openAudio);
    // A request made before sign-in finished, or before this screen existed.
    _selected =
        LaunchActions.startRecording.value ? audioTab : _apps.tabs.first;
    _syncAppStack();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _apps.removeListener(_layoutChanged);
    LaunchActions.startRecording.removeListener(_openAudio);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_apps.refresh());
  }

  void _openAudio() {
    if (LaunchActions.startRecording.value && mounted) {
      setState(() => _selected = audioTab);
    }
  }

  void _syncAppStack() {
    for (final t in _apps.tabs) {
      if (appIdOfTab(t) != null && !_appStack.contains(t)) _appStack.add(t);
    }
  }

  void _layoutChanged() {
    if (!mounted) return;
    setState(() {
      _syncAppStack();
      final tabs = _apps.tabs;
      // A tab that left the bar (an app turned off or removed) gives way to
      // the first one; 音频 stays reachable from the widget.
      if (!tabs.contains(_selected) && _selected != audioTab) {
        _selected = tabs.first;
      }
      // Drop the screens of apps no longer installed.
      _appStack.removeWhere((t) => _apps.app(appIdOfTab(t)!) == null);
    });
  }

  @override
  Widget build(BuildContext context) {
    final tabs = _apps.tabs;
    final stack = [..._builtinStack, ..._appStack];
    final index = stack.indexOf(_selected);
    return WithForegroundTask(
      child: Scaffold(
        extendBody: true,
        body: Stack(
          children: [
            Positioned.fill(
              child: IndexedStack(
                index: index < 0 ? 0 : index,
                children: [
                  const WorkScreen(),
                  const HomeScreen(),
                  const RecordingsScreen(),
                  const DocumentsScreen(),
                  const NodesScreen(),
                  for (final t in _appStack)
                    AppTabView(key: ValueKey(t), appId: appIdOfTab(t)!),
                ],
              ),
            ),
            // Content fades into the background behind the floating bar.
            Positioned(
              left: 0,
              right: 0,
              bottom: 0,
              height: 150,
              child: ValueListenableBuilder<bool>(
                valueListenable: hideMainNavigation,
                builder: (context, hidden, child) =>
                    hidden ? const SizedBox.shrink() : child!,
                child: const IgnorePointer(child: _BottomFade()),
              ),
            ),
          ],
        ),
        bottomNavigationBar: ValueListenableBuilder<bool>(
          valueListenable: hideMainNavigation,
          builder: (context, hidden, child) =>
              hidden ? const SizedBox.shrink() : child!,
          child: Builder(builder: (context) {
            // 28 above the bottom edge on a phone with a home indicator, as
            // in the design; 12 on one without.
            final inset = MediaQuery.paddingOf(context).bottom;
            return Padding(
              padding:
                  EdgeInsets.fromLTRB(24, 0, 24, inset > 18 ? inset - 6 : 12),
              child: _FloatingNav(
                labels: [for (final t in tabs) tabLabel(t, _apps.snapshot)],
                glyphs: [for (final t in tabs) navGlyphFor(t)],
                selectedIndex: tabs.indexOf(_selected),
                onSelected: (i) => setState(() => _selected = tabs[i]),
              ),
            );
          }),
        ),
      ),
    );
  }
}

class _BottomFade extends StatelessWidget {
  const _BottomFade();

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.topCenter,
          end: Alignment.bottomCenter,
          colors: [
            PbColors.bg.withValues(alpha: 0),
            PbColors.bg.withValues(alpha: 0.92),
            PbColors.bg,
          ],
          stops: const [0, 0.62, 1],
        ),
      ),
    );
  }
}

/// The floating capsule of the phone boards: frosted navy glass, a hairline
/// edge and a soft shadow, the current tab in an amber pill.
class _FloatingNav extends StatelessWidget {
  final List<String> labels;
  final List<PbGlyphShape> glyphs;
  final int selectedIndex;
  final ValueChanged<int> onSelected;

  const _FloatingNav({
    required this.labels,
    required this.glyphs,
    required this.selectedIndex,
    required this.onSelected,
  });

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(32),
        boxShadow: [
          BoxShadow(
            color: Colors.black.withValues(alpha: 0.45),
            blurRadius: 32,
            offset: const Offset(0, 12),
          ),
        ],
      ),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(32),
        child: BackdropFilter(
          filter: ImageFilter.blur(sigmaX: 20, sigmaY: 20),
          child: Container(
            height: 64,
            padding: const EdgeInsets.all(5),
            decoration: BoxDecoration(
              color: const Color(0xDB161F32), // rgba(22,31,50,0.86)
              borderRadius: BorderRadius.circular(32),
              border: Border.all(color: const Color(0x17FFFFFF)), // white 9%
            ),
            child: Row(
              children: [
                for (var i = 0; i < labels.length; i++) ...[
                  if (i > 0) const SizedBox(width: 4),
                  Expanded(
                    child: _NavItem(
                      label: labels[i],
                      glyph: glyphs[i],
                      selected: selectedIndex == i,
                      onTap: () => onSelected(i),
                    ),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _NavItem extends StatelessWidget {
  final String label;
  final PbGlyphShape glyph;
  final bool selected;
  final VoidCallback onTap;

  const _NavItem({
    required this.label,
    required this.glyph,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final color = selected ? PbColors.amber : PbColors.text2;
    return Semantics(
      selected: selected,
      button: true,
      child: ClipRRect(
        borderRadius: BorderRadius.circular(27),
        child: Material(
          color: selected ? PbColors.amberTint : Colors.transparent,
          child: InkWell(
            onTap: onTap,
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              children: [
                PbGlyph(glyph, size: 22, color: color),
                const SizedBox(height: 3),
                Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    color: color,
                    fontSize: 11,
                    height: 14 / 11,
                    fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                    letterSpacing: 0,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
