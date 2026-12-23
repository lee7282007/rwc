import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/storage_health_watch.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/services/storage_health_status.dart';

// Contract 1.6: macOS, data_dir not read yet, missing.
const _missing = '移动硬盘未连接，备份已暂停。接上后会自动继续。';
const _passport = '/Volumes/My Passport/rwc';

/// The sidebar as the desktop shows it, on 图片 (where the app opens).
Future<List<SidebarPage>> _pumpSidebar(
  WidgetTester tester, {
  String? storageWarning,
  String? storageLabel,
  String? relayCertWarning,
}) async {
  final selected = <SidebarPage>[];
  await tester.binding.setSurfaceSize(const Size(900, 640));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: Align(
        alignment: Alignment.centerLeft,
        child: Sidebar(
          selected: SidebarPage.photos,
          onSelect: selected.add,
          serverRunning: true,
          userEmail: 'alice',
          relayCertWarning: relayCertWarning,
          storageWarning: storageWarning,
          storageLabel: storageLabel,
        ),
      ),
    ),
  ));
  return selected;
}

Map<String, dynamic> _status(String state) => {
      'storage_available': !storageBlocks(state),
      'storage': {'state': state, 'free_bytes': 0},
    };

void main() {
  group('sidebar data drive indicator', () {
    testWidgets('shows a few words on every page, and the full text on hover',
        (tester) async {
      await _pumpSidebar(tester,
          storageWarning: _missing, storageLabel: '移动硬盘未连接');
      expect(find.text('移动硬盘未连接'), findsOneWidget);
      final tip = tester.widget<Tooltip>(find.ancestor(
          of: find.text('移动硬盘未连接'), matching: find.byType(Tooltip)));
      expect(tip.message, _missing);
      expect(find.text('alice'), findsOneWidget);
    });

    testWidgets('a click opens 设置, where the full warning is', (tester) async {
      final selected = await _pumpSidebar(tester,
          storageWarning: _missing, storageLabel: '移动硬盘未连接');
      await tester.tap(find.text('移动硬盘未连接'));
      await tester.pump();
      expect(selected, [SidebarPage.settings]);
    });

    testWidgets('sits above the relay certificate warning when both show',
        (tester) async {
      await _pumpSidebar(
        tester,
        storageWarning: _missing,
        storageLabel: '移动硬盘未连接',
        relayCertWarning: relayCertBadText,
      );
      expect(find.text('移动硬盘未连接'), findsOneWidget);
      expect(find.text('中转证书已失效'), findsOneWidget);
      expect(find.byType(Tooltip), findsNWidgets(2));
      expect(tester.getTopLeft(find.text('移动硬盘未连接')).dy,
          lessThan(tester.getTopLeft(find.text('中转证书已失效')).dy));
      // Both above the node and account status.
      expect(tester.getTopLeft(find.text('中转证书已失效')).dy,
          lessThan(tester.getTopLeft(find.text('alice')).dy));
    });

    testWidgets('is not there when there is nothing to warn about',
        (tester) async {
      await _pumpSidebar(tester);
      expect(find.textContaining('移动硬盘'), findsNothing);
      expect(find.byType(Tooltip), findsNothing);
    });

    testWidgets('is not there for an ok drive (an empty label)',
        (tester) async {
      await _pumpSidebar(tester, storageWarning: null, storageLabel: '');
      expect(find.byType(Tooltip), findsNothing);
      await _pumpSidebar(tester, storageWarning: _missing, storageLabel: '');
      expect(find.byType(Tooltip), findsNothing);
      await _pumpSidebar(tester, storageWarning: '', storageLabel: '移动硬盘未连接');
      expect(find.byType(Tooltip), findsNothing);
    });
  });

  group('currentDesktopOs', () {
    tearDown(() => debugDesktopOsOverride = null);

    test('tests can pin the OS the wording is for', () {
      debugDesktopOsOverride = DesktopOs.windows;
      expect(currentDesktopOs(), DesktopOs.windows);
      debugDesktopOsOverride = DesktopOs.other;
      expect(currentDesktopOs(), DesktopOs.other);
    });
  });

  group('StorageHealthWatch', () {
    testWidgets('reads the node now and then every minute', (tester) async {
      var calls = 0;
      var state = 'ok';
      final watch = StorageHealthWatch(() async {
        calls++;
        return _status(state);
      });

      watch.start();
      await tester.pump();
      expect(calls, 1);
      expect(watch.value?.state, 'ok');

      state = 'read_only';
      await tester.pump(const Duration(seconds: 59));
      expect(calls, 1);
      expect(watch.value?.state, 'ok');
      await tester.pump(const Duration(seconds: 1));
      expect(calls, 2);
      expect(watch.value?.state, 'read_only');
      watch.dispose();
    });

    testWidgets('reads the data folder first, then the status', (tester) async {
      final order = <String>[];
      final watch = StorageHealthWatch(
        () async {
          order.add('status');
          return _status('read_only');
        },
        fetchDataDir: () async {
          order.add('data_dir');
          return _passport;
        },
      );
      expect(watch.dataDir, isNull);
      watch.start();
      await tester.pump();
      expect(order, ['data_dir', 'status']);
      expect(watch.dataDir, _passport);
      expect(watch.value?.state, 'read_only');
      watch.dispose();
    });

    testWidgets('keeps the last word while the node does not answer',
        (tester) async {
      var failDir = false;
      var failStatus = false;
      var state = 'read_only';
      final watch = StorageHealthWatch(
        () async {
          if (failStatus) throw StateError('node restarting');
          return _status(state);
        },
        fetchDataDir: () async {
          if (failDir) throw StateError('node restarting');
          return _passport;
        },
      );

      watch.start();
      await tester.pump();
      expect(watch.value?.state, 'read_only');
      expect(watch.dataDir, _passport);

      failDir = true;
      failStatus = true;
      await tester.pump(const Duration(minutes: 1));
      expect(watch.value?.state, 'read_only');
      expect(watch.dataDir, _passport);

      // A config read that fails does not hold up the status.
      failStatus = false;
      state = 'ok';
      await tester.pump(const Duration(minutes: 1));
      expect(watch.value?.state, 'ok');
      expect(watch.dataDir, _passport);
      watch.dispose();
    });

    testWidgets('tells its listeners when only the data folder changed',
        (tester) async {
      var dir = _passport;
      final watch = StorageHealthWatch(
        () async => <String, dynamic>{},
        fetchDataDir: () async => dir,
      );
      var heard = 0;
      watch.addListener(() => heard++);
      watch.start();
      await tester.pump();
      expect(watch.value, isNull);
      expect(heard, 1);

      await tester.pump(const Duration(minutes: 1));
      expect(heard, 1);

      dir = '/Volumes/Backup/rwc';
      await tester.pump(const Duration(minutes: 1));
      expect(watch.dataDir, dir);
      expect(heard, 2);
      watch.dispose();
    });

    testWidgets('an answer that lands after dispose is dropped',
        (tester) async {
      final answer = Completer<Map<String, dynamic>>();
      final watch = StorageHealthWatch(() => answer.future);
      watch.start();
      await tester.pump();
      watch.dispose();
      answer.complete(_status('read_only'));
      await tester.pump();
      // Setting a disposed notifier's value would throw here.
      expect(tester.takeException(), isNull);
    });

    testWidgets('a data folder that lands after dispose is dropped',
        (tester) async {
      final dir = Completer<String?>();
      var statusCalls = 0;
      final watch = StorageHealthWatch(
        () async {
          statusCalls++;
          return _status('read_only');
        },
        fetchDataDir: () => dir.future,
      );
      watch.start();
      await tester.pump();
      watch.dispose();
      dir.complete(_passport);
      await tester.pump();
      expect(tester.takeException(), isNull);
      expect(statusCalls, 0);
    });

    testWidgets('stops reading once disposed', (tester) async {
      var calls = 0;
      final watch = StorageHealthWatch(() async {
        calls++;
        return <String, dynamic>{};
      });
      watch.start();
      await tester.pump();
      watch.dispose();
      await tester.pump(const Duration(minutes: 5));
      expect(calls, 1);
    });
  });
}
