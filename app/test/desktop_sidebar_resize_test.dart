import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/desktop_app.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// The shell at [size] with the real sidebar, on 图片.
Future<void> _pumpShell(WidgetTester t,
    {Size size = const Size(1440, 900)}) async {
  t.view.physicalSize = size;
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(MaterialApp(
    home: DesktopShell(
      sidebar: (compact, width) => Sidebar(
        compact: compact,
        width: width,
        selected: SidebarPage.photos,
        onSelect: (_) {},
        serverRunning: true,
        userEmail: 'alice',
      ),
      content: const SizedBox.expand(key: ValueKey('page')),
    ),
  ));
  await t.pumpAndSettle();
}

double _sidebarWidth(WidgetTester t) => t.getSize(find.byType(Sidebar)).width;
double _pageLeft(WidgetTester t) =>
    t.getTopLeft(find.byKey(const ValueKey('page'))).dx;

Future<void> _drag(WidgetTester t, double dx) async {
  await t.drag(find.byKey(const ValueKey('sidebar-edge')), Offset(dx, 0));
  await t.pumpAndSettle();
}

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('the edge drags the sidebar wider, and the page moves over',
      (t) async {
    await _pumpShell(t);
    expect(_sidebarWidth(t), kSidebarWidth);

    await _drag(t, 60);
    expect(_sidebarWidth(t), kSidebarWidth + 60);
    expect(_pageLeft(t), kSidebarWidth + 60);
    expect(find.text('图片'), findsOneWidget);
  });

  testWidgets('it stops at the narrowest and widest with words', (t) async {
    await _pumpShell(t);
    await _drag(t, 500);
    expect(_sidebarWidth(t), kSidebarMaxWidth);
    await _drag(t, -(kSidebarMaxWidth - kSidebarFoldBelow - 10));
    expect(_sidebarWidth(t), kSidebarMinWidth);
    expect(find.text('图片'), findsOneWidget);
  });

  testWidgets('dragged far enough it folds to icons, and back out again',
      (t) async {
    await _pumpShell(t);
    await _drag(t, -200);
    expect(_sidebarWidth(t), kSidebarCompactWidth);
    expect(_pageLeft(t), kSidebarCompactWidth);
    expect(find.text('图片'), findsNothing);

    // From the folded edge: the words come back at the width dragged to.
    await _drag(t, 150);
    expect(_sidebarWidth(t), kSidebarCompactWidth + 150);
    expect(find.text('图片'), findsOneWidget);
  });

  testWidgets('a double click puts the default width back', (t) async {
    await _pumpShell(t);
    await _drag(t, 80);
    final edge = find.byKey(const ValueKey('sidebar-edge'));
    await t.tap(edge);
    await t.pump(const Duration(milliseconds: 50));
    await t.tap(edge);
    await t.pumpAndSettle();
    expect(_sidebarWidth(t), kSidebarWidth);
  });

  testWidgets('the width is kept for the next launch', (t) async {
    await _pumpShell(t);
    await _drag(t, 40);
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getDouble('desktop.sidebar_width'), kSidebarWidth + 40);

    await t.pumpWidget(const SizedBox());
    await _pumpShell(t);
    expect(_sidebarWidth(t), kSidebarWidth + 40);
  });

  testWidgets('a narrow window still shows icons only, with no edge to drag',
      (t) async {
    await _pumpShell(t, size: const Size(1000, 800));
    expect(_sidebarWidth(t), kSidebarCompactWidth);
    expect(find.byKey(const ValueKey('sidebar-edge')), findsNothing);
  });

  testWidgets('a narrower sidebar keeps its words on a narrower window',
      (t) async {
    SharedPreferences.setMockInitialValues(
        {'desktop.sidebar_width': kSidebarMinWidth});
    await _pumpShell(t, size: const Size(1040, 800));
    expect(_sidebarWidth(t), kSidebarMinWidth);
    expect(find.text('图片'), findsOneWidget);
  });
}
