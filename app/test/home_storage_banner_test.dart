import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/screens/home_screen.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:rwc_app/theme/pb_theme.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';

// 移动硬盘状态提醒: the phone's drive warnings use the relay certificate
// banner's room in the photo header, so each must fit it.

void main() {
  // The longest phone text, and the one the 2026-10-08 incident showed.
  final texts = {
    'full': phoneStorageWarning('full')!,
    'read_only': phoneStorageWarning('read_only')!,
  };

  test('the texts are the ones the contract gives', () {
    expect(texts['full'], '电脑上的移动硬盘空间已满，备份已暂停，腾出空间后自动继续。');
    expect(texts['read_only'], '电脑上的移动硬盘变成只读了，备份已暂停，修好后自动继续。');
    final longest = [
      for (final s in [
        'read_only',
        'unwritable',
        'missing',
        'full',
        'low_space'
      ])
        phoneStorageWarning(s)!,
    ].reduce((a, b) => b.length > a.length ? b : a);
    expect(longest.length, texts['full']!.length,
        reason: 'the fit test below checks the longest text');
  });

  for (final entry in texts.entries) {
    testWidgets('the ${entry.key} warning fits the room the grid leaves',
        (tester) async {
      // The narrowest current iPhone, with the header's 20 pt sides.
      await tester.binding.setSurfaceSize(const Size(375, 667));
      addTearDown(() => tester.binding.setSurfaceSize(null));
      // In the phone's dark theme, whose banner is the one the phone shows.
      await tester.pumpWidget(MaterialApp(
        theme: pbPhoneTheme(),
        home: Scaffold(
          body: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: Align(
              alignment: Alignment.topCenter,
              child: RelayCertBanner(text: entry.value),
            ),
          ),
        ),
      ));
      final height = tester.getSize(find.byType(RelayCertBanner)).height;
      expect(height, lessThanOrEqualTo(homeRelayCertBannerExtent - 4));
      final text = tester.renderObject<RenderParagraph>(find.text(entry.value));
      expect(text.didExceedMaxLines, isFalse, reason: 'the warning is cut off');
    });
  }
}
