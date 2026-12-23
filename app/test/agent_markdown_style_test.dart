import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_rich.dart';

/// Each run of text in the answer: its words, weight and size.
List<(String, FontWeight?, double?)> spans(WidgetTester tester) => [
      for (final rt in tester.widgetList<RichText>(find.byType(RichText)))
        ...() {
          final out = <(String, FontWeight?, double?)>[];
          rt.text.visitChildren((s) {
            if (s is TextSpan && (s.text ?? '').trim().isNotEmpty) {
              out.add((s.text!.trim(), s.style?.fontWeight, s.style?.fontSize));
            }
            return true;
          });
          return out;
        }(),
    ];

void main() {
  testWidgets('an answer reads like a document: headings in steps, bold bold',
      (tester) async {
    await tester.pumpWidget(const MaterialApp(
        home: Scaffold(
            body: AgentMarkdown('# 一级\n\n## 二级\n\n### 三级\n\n已把**项目列表**放到首页'))));
    await tester.pumpAndSettle();
    final s = spans(tester);
    double size(String t) => s.firstWhere((x) => x.$1 == t).$3!;
    expect(size('一级'), greaterThan(size('二级')));
    expect(size('二级'), greaterThan(size('三级')));
    expect(size('三级'), greaterThan(size('已把')));
    // Well above the text, not a point or two.
    expect(size('二级') - size('已把'), greaterThanOrEqualTo(3));
    expect(s.firstWhere((x) => x.$1 == '项目列表').$2, FontWeight.w700);
    expect(s.firstWhere((x) => x.$1 == '已把').$2, isNot(FontWeight.w700));
  });

  testWidgets('on a phone an answer is at reading size, as in the ChatGPT app',
      (tester) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.iOS;
    await tester.pumpWidget(const MaterialApp(
        home: Scaffold(body: AgentMarkdown('# 一级\n\n## 二级\n\n正文'))));
    await tester.pumpAndSettle();
    final s = spans(tester);
    double size(String t) => s.firstWhere((x) => x.$1 == t).$3!;
    expect(size('正文'), 17);
    expect(size('一级'), greaterThan(22));
    expect(size('二级'), greaterThan(size('正文') + 3));
    debugDefaultTargetPlatformOverride = null;
  });
}
