import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/agents/agent_rich.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';
import 'package:rwc_app/theme/pb_theme.dart';

AgentEvent _ev(int seq, String kind, Map<String, dynamic> data,
        {String item = ''}) =>
    AgentEvent(
        seq: seq, kind: kind, itemId: item, data: data, at: DateTime(2026));

Widget _host(Widget child) =>
    MaterialApp(home: Scaffold(body: SingleChildScrollView(child: child)));

void main() {
  test('a line diff keeps what is common and marks the rest', () {
    final d = lineDiff('a\nb\nc', 'a\nB\nc\nd');
    expect(d.map((l) => '${l.op.name}:${l.text}').toList(),
        ['same:a', 'removed:b', 'added:B', 'same:c', 'added:d']);
  });

  test('file tools turn into diffs; other tools do not', () {
    expect(fileChanges('Bash', const {'command': 'ls'}), isNull);
    expect(fileChanges('Write', const {'content': 'x\ny'})!.single.length, 2);
    final multi = fileChanges('MultiEdit', const {
      'edits': [
        {'old_string': 'a', 'new_string': 'b'},
        {'old_string': 'c', 'new_string': 'd'},
      ]
    })!;
    expect(multi.length, 2);
  });

  test('thinking becomes its own row', () {
    final items = agentItems([
      _ev(1, 'user', {'text': '改一下'}),
      _ev(2, 'thinking', {'text': '先读代码'}),
      _ev(3, 'assistant', {'text': '好'}),
    ], const AgentPartial());
    expect(items[1], isA<AgentThinkingItem>());
    expect((items[1] as AgentThinkingItem).text, '先读代码');
  });

  test('thinking still being written comes before the answer', () {
    final items = agentItems([
      _ev(1, 'user', {'text': '17×23'}),
    ], const AgentPartial(thinking: '先算 17×20', text: '3'));
    expect(items[1], isA<AgentThinkingItem>());
    expect((items[1] as AgentThinkingItem).streaming, isTrue);
    expect((items[2] as AgentTextItem).streaming, isTrue);
  });

  testWidgets('thinking is shown open while it is written', (tester) async {
    await tester.pumpWidget(
        _host(const ThinkingView('先算 17×20\n再加 17×3', streaming: true)));
    expect(find.text('思考中…'), findsOneWidget);
    expect(find.textContaining('再加 17×3'), findsOneWidget);
  });

  testWidgets('thinking is one quiet line until tapped', (tester) async {
    await tester.pumpWidget(_host(const ThinkingView('第一行\n第二行')));
    expect(find.text('第一行'), findsOneWidget);
    expect(find.textContaining('第二行'), findsNothing);
    await tester.tap(find.text('思考过程'));
    await tester.pump();
    expect(find.textContaining('第二行'), findsOneWidget);
  });

  testWidgets('thinking the model keeps to itself says only that it thought',
      (tester) async {
    final items = agentItems([
      _ev(1, 'thinking', {'hidden': true}),
    ], const AgentPartial());
    expect((items.single as AgentThinkingItem).hidden, isTrue);
    await tester.pumpWidget(_host(const ThinkingView('')));
    expect(find.text('思考了（内容未公开）'), findsOneWidget);
  });

  testWidgets('an Edit shows as a diff and the task list as a checklist',
      (tester) async {
    await tester.pumpWidget(_host(const Column(children: [
      AgentItemView(
          item: AgentToolItem(
              id: 't1',
              tool: 'Edit',
              summary: '/a.go',
              input: {
                'file_path': '/a.go',
                'old_string': 'old line',
                'new_string': 'new line'
              },
              output: 'ok')),
      AgentItemView(
          item: AgentToolItem(
              id: 't2',
              tool: 'TodoWrite',
              summary: '1/2 已完成',
              input: {
            'todos': [
              {'content': '读代码', 'activeForm': '读代码', 'status': 'completed'},
              {
                'content': '改测试',
                'activeForm': '正在改测试',
                'status': 'in_progress'
              },
            ]
          })),
    ])));
    expect(find.text('- old line'), findsOneWidget);
    expect(find.text('+ new line'), findsOneWidget);
    expect(find.text('读代码'), findsOneWidget);
    expect(find.text('正在改测试'), findsOneWidget);

    // A tap shows the raw arguments instead.
    await tester.tap(find.text('/a.go'));
    await tester.pump();
    expect(find.text('- old line'), findsNothing);
    expect(find.textContaining('"old_string"'), findsOneWidget);
  });

  testWidgets('an argument too long to keep says so', (tester) async {
    await tester.pumpWidget(_host(const AgentItemView(
        item: AgentToolItem(
            id: 't',
            tool: 'Write',
            summary: '/big',
            input: {'_truncated': true, '_size': 90000}))));
    await tester.tap(find.text('/big'));
    await tester.pump();
    expect(find.textContaining('参数太长'), findsOneWidget);
  });

  testWidgets('markdown text renders its parts', (tester) async {
    await tester.pumpWidget(
        _host(const AgentMarkdown('# 标题\n- 一项\n```\ncode here\n```')));
    expect(find.textContaining('标题', findRichText: true), findsWidgets);
    expect(find.textContaining('一项', findRichText: true), findsOneWidget);
    expect(find.textContaining('code here', findRichText: true), findsWidgets);
  });

  testWidgets('headings stand well above the text, in its colour',
      (tester) async {
    // A computer's sizes; a phone's are the ChatGPT app's (see
    // agent_markdown_style_test.dart).
    debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
    await tester.pumpWidget(_host(const AgentMarkdown('# 大标题\n\n## 二级\n\n正文')));
    TextStyle? styleOf(String s) {
      for (final rt in tester.widgetList<RichText>(find.byType(RichText))) {
        TextStyle? found;
        rt.text.visitChildren((span) {
          if (span is TextSpan && (span.text ?? '').contains(s)) {
            found = span.style;
            return false;
          }
          return true;
        });
        if (found != null) return found;
      }
      return null;
    }

    final h1 = styleOf('大标题')!;
    expect(h1.fontSize, 21);
    expect(h1.color, PbColors.text);
    expect(h1.fontWeight, FontWeight.w700);
    expect(styleOf('二级')!.fontSize, 18.5);
    debugDefaultTargetPlatformOverride = null;
  });

  testWidgets('a wide table scrolls sideways', (tester) async {
    final row = List.filled(12, '很长很长的单元格').join(' | ');
    final head = List.filled(12, '列').join(' | ');
    final rule = List.filled(12, '---').join(' | ');
    await tester
        .pumpWidget(_host(AgentMarkdown('| $head |\n| $rule |\n| $row |\n')));
    expect(
        find.byWidgetPredicate((w) =>
            w is SingleChildScrollView && w.scrollDirection == Axis.horizontal),
        findsOneWidget);
  });

  testWidgets('no effort picked shows and ticks Medium', (tester) async {
    expect(agentEffectiveEffort(''), 'medium');
    expect(agentEffectiveEffort('high'), 'high');
    expect(agentEfforts.contains(''), isFalse);
    expect(agentEffortLabel(''), 'Medium');
  });
}
