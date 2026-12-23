import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/relay_cert_watch.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/services/relay_cert_status.dart';

const _soon = '中转服务器证书将在 10 天后过期，过期后手机不在家时无法备份。';

/// The sidebar as the desktop shows it, on 图片 (where the app opens), with
/// [warning] from the node's relay certificate check.
Future<List<SidebarPage>> _pumpSidebar(
    WidgetTester tester, String? warning) async {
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
          relayCertWarning: warning,
        ),
      ),
    ),
  ));
  return selected;
}

void main() {
  group('sidebar relay certificate indicator', () {
    testWidgets('shows on every page when it runs out soon, and says why',
        (tester) async {
      await _pumpSidebar(tester, _soon);
      expect(find.text('中转证书即将过期'), findsOneWidget);
      final tip = tester.widget<Tooltip>(find.ancestor(
          of: find.text('中转证书即将过期'), matching: find.byType(Tooltip)));
      expect(tip.message, _soon);
      // Next to the node and account status it belongs with.
      expect(find.text('alice'), findsOneWidget);
    });

    testWidgets('says the certificate is invalid when it is', (tester) async {
      await _pumpSidebar(tester, relayCertBadText);
      expect(find.text('中转证书已失效'), findsOneWidget);
      final tip = tester.widget<Tooltip>(find.ancestor(
          of: find.text('中转证书已失效'), matching: find.byType(Tooltip)));
      expect(tip.message, relayCertBadText);
    });

    testWidgets('a click opens 设置, where the full warning is', (tester) async {
      final selected = await _pumpSidebar(tester, _soon);
      await tester.tap(find.text('中转证书即将过期'));
      await tester.pump();
      expect(selected, [SidebarPage.settings]);
    });

    testWidgets('is not there when there is nothing to warn about',
        (tester) async {
      await _pumpSidebar(tester, null);
      expect(find.textContaining('中转'), findsNothing);
      expect(find.byType(Tooltip), findsNothing);
    });
  });

  test('the sidebar says invalid for either kind of invalid', () {
    expect(relayCertShortLabel(relayCertBadText), '中转证书已失效');
    expect(relayCertShortLabel(relayTlsFailureText), '中转证书已失效');
    expect(relayCertShortLabel(_soon), '中转证书即将过期');
  });

  group('RelayCertWatch', () {
    testWidgets('reads the node check now and then every minute',
        (tester) async {
      var calls = 0;
      var status = <String, dynamic>{
        'relay_cert': {'level': 'ok', 'days_left': 80},
      };
      final watch = RelayCertWatch(() async {
        calls++;
        return status;
      });

      watch.start();
      await tester.pump();
      expect(calls, 1);
      expect(watch.value?.level, 'ok');

      status = {
        'relay_cert': {'level': 'soon', 'days_left': 10},
      };
      await tester.pump(const Duration(seconds: 59));
      expect(calls, 1);
      await tester.pump(const Duration(seconds: 1));
      expect(calls, 2);
      expect(relayCertWarning(watch.value), _soon);
      watch.dispose();
    });

    testWidgets('keeps the last word while the node does not answer',
        (tester) async {
      var fail = false;
      final watch = RelayCertWatch(() async {
        if (fail) throw StateError('node restarting');
        return {
          'relay_cert': {'level': 'bad', 'error': 'expired'},
        };
      });

      watch.start();
      await tester.pump();
      expect(watch.value?.level, 'bad');
      fail = true;
      await tester.pump(const Duration(minutes: 1));
      expect(watch.value?.level, 'bad');
      watch.dispose();
    });

    testWidgets('an answer that lands after dispose is dropped',
        (tester) async {
      final answer = Completer<Map<String, dynamic>>();
      final watch = RelayCertWatch(() => answer.future);
      watch.start();
      await tester.pump();
      watch.dispose();
      answer.complete({
        'relay_cert': {'level': 'bad'},
      });
      await tester.pump();
      // Setting a disposed notifier's value would throw here.
      expect(tester.takeException(), isNull);
    });

    testWidgets('stops reading once disposed', (tester) async {
      var calls = 0;
      final watch = RelayCertWatch(() async {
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
