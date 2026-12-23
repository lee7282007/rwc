import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/widgets/video_page.dart';
import 'package:rwc_app/documents/document_models.dart';

void main() {
  testWidgets('where there is no player, play opens another program',
      variant: TargetPlatformVariant.only(TargetPlatform.windows), (t) async {
    var opened = 0;
    await t.pumpWidget(MaterialApp(
      home: VideoPage(
        url: 'http://127.0.0.1:1/x',
        poster: const SizedBox(),
        prepare: (_) async => fail('nothing to convert'),
        onOpenElsewhere: () => opened++,
        controlsVisible: true,
        onTap: () {},
      ),
    ));
    await t.tap(find.byIcon(Icons.play_arrow_rounded));
    await t.pump();
    expect(opened, 1);
  });

  testWidgets('shows how far the conversion is, then why it failed',
      variant: TargetPlatformVariant.only(TargetPlatform.macOS), (t) async {
    final failed = Completer<void>();
    await t.pumpWidget(MaterialApp(
      home: VideoPage(
        url: 'http://127.0.0.1:1/x',
        poster: const SizedBox(),
        prepare: (progress) {
          progress(40);
          return failed.future;
        },
        controlsVisible: true,
        onTap: () {},
      ),
    ));
    await t.tap(find.byIcon(Icons.play_arrow_rounded));
    await t.pump();
    expect(find.text('正在转成能播放的格式 40%'), findsOneWidget);
    failed.completeError(const DocsException('转换失败：坏文件', 500));
    await t.pump();
    await t.pump();
    expect(find.text('转换失败：坏文件'), findsOneWidget);
    expect(find.text('用默认程序打开'), findsNothing); // no way to, not offered
  });
}
