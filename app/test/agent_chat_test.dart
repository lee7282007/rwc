import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_changes.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_files.dart';
import 'package:rwc_app/agents/agent_mention.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/agents/agent_rich.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';
import 'package:rwc_app/agents/agent_tools.dart';

// The details that make a conversation read like Claude Code's desktop
// app: tool calls folded into one line, diffs with counts, the end of a
// turn, plan approval, refusing with a reason, the reconnect banner.

final _t0 = DateTime.utc(2026, 11, 19, 8);

AgentEvent _ev(int seq, String kind, Map<String, dynamic> data,
        {String item = '', DateTime? at}) =>
    AgentEvent(seq: seq, kind: kind, itemId: item, data: data, at: at ?? _t0);

AgentToolItem _tool(String id, String tool, String summary,
        {Map<String, dynamic> input = const {},
        String? output = 'ok',
        bool isError = false}) =>
    AgentToolItem(
        id: id,
        tool: tool,
        summary: summary,
        input: input,
        output: output,
        isError: isError);

AgentThread _thread(
        {String status = 'idle', List<AgentPending> pending = const []}) =>
    AgentThread(
      id: 't1',
      cwd: '/Users/alice/Documents/project/backup',
      title: '对话',
      status: status,
      pending: pending,
      createdAt: _t0,
      updatedAt: _t0,
      live: true,
    );

Widget _host(Widget child) =>
    MaterialApp(home: Scaffold(body: SingleChildScrollView(child: child)));

/// A store that answers with fixed events and records what is asked of it.
class _Store implements AgentsStore {
  _Store(this.thread, [this.events = const []]);
  AgentThread thread;
  List<AgentEvent> events;
  int failures = 0;
  final calls = <String>[];

  @override
  Future<AgentView> view(String id,
      {int after = 0, int pv = -1, int wait = 0}) async {
    if (failures > 0) {
      failures--;
      throw const AgentsException('unreachable', '连不上这台电脑');
    }
    return AgentView(
        thread: thread, events: events.where((e) => e.seq > after).toList());
  }

  @override
  Future<AgentThread> respond(String id, String requestId,
      {required bool allow, String message = '', bool always = false}) async {
    calls.add('respond $requestId $allow $message${always ? ' always' : ''}');
    thread = _thread(status: 'running');
    return thread;
  }

  @override
  Future<AgentThread> setMode(String id, String mode) async {
    calls.add('mode $mode');
    return thread;
  }

  @override
  Future<AgentThread> interrupt(String id) async {
    calls.add('interrupt');
    return thread;
  }

  @override
  Future<AgentThread> send(String id, String text,
      {List<AgentAttachment> files = const []}) async {
    calls.add('send $text');
    return thread;
  }

  List<AgentCommand> commandList = const [];

  @override
  Future<List<AgentCommand>> commands(String id) async => commandList;

  List<String> pathList = const [];
  final pathQueries = <String>[];
  @override
  Future<List<String>> paths(String id, String query) async {
    pathQueries.add(query);
    return [
      for (final p in pathList)
        if (p.contains(query)) p
    ];
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Future<_Store> _open(WidgetTester tester, _Store store,
    {bool settle = true}) async {
  await tester.pumpWidget(MaterialApp(
      home: AgentThreadScreen(store: store, threadId: 't1', longPoll: false)));
  // A step still running spins for ever: there is nothing to settle on.
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    await tester.pump();
    await tester.pump(const Duration(seconds: 1));
  }
  return store;
}

void main() {
  group('folding tool calls', () {
    testWidgets('an opened file change shows its diff, not the raw arguments',
        (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        _tool('1', 'Edit', '/a.dart', input: {
          'file_path': '/a.dart',
          'old_string': 'old line',
          'new_string': 'new line'
        }),
      ]))));
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('agent-step-0')));
      await tester.pump();
      expect(find.byType(FileChangeView), findsOneWidget);
      expect(find.textContaining('"old_string"'), findsNothing);
    });

    testWidgets('a stopped conversation\'s unanswered step does not spin',
        (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        _tool('1', 'Bash', 'sleep 99', output: null),
      ]))));
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNothing);
      expect(find.byIcon(Icons.more_horiz_rounded), findsOneWidget);
    });

    testWidgets('an unanswered call in a stopped conversation is not live',
        (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        _tool('1', 'Bash', 'ls'),
        _tool('2', 'Bash', 'sleep 99', output: null),
      ]))));
      expect(find.textContaining('工作中'), findsNothing);
      expect(find.text('sleep 99'), findsNothing);
      expect(find.text('运行了 2 条命令'), findsOneWidget);
    });

    test(
        'a run of calls folds into one line, with what was said on the way; '
        'the latest task list stays out and splits the work', () {
      final grouped = groupAgentWork([
        const AgentUserItem('看看'),
        _tool('1', 'Read', '/a.go', input: {'file_path': '/a.go'}),
        _tool('2', 'Read', '/b.go', input: {'file_path': '/b.go'}),
        _tool('3', 'Bash', 'go test'),
        const AgentTextItem('再搜一下'),
        _tool('4', 'Grep', 'TODO'),
        _tool('5', 'TodoWrite', '1/2'),
        _tool('6', 'Edit', '/a.go', input: {'file_path': '/a.go'}),
      ]);
      expect(grouped.map((i) => i.runtimeType.toString()).toList(), [
        'AgentUserItem',
        'AgentWorkItem',
        'AgentTextItem',
        'AgentWorkItem',
        'AgentToolItem',
        'AgentWorkItem',
      ]);
      // What it says on the way stands in the text; only calls fold.
      final work = grouped[1] as AgentWorkItem;
      expect(work.steps.length, 3);
      expect(work.summary, '读了 2 个文件 · 运行了 1 条命令');
      expect((grouped[2] as AgentTextItem).text, '再搜一下');
      expect((grouped[3] as AgentWorkItem).summary, '搜索了 1 次');
    });

    test('an older task list is a step; only the latest stays out', () {
      final grouped = groupAgentWork([
        const AgentUserItem('做'),
        _tool('1', 'TodoWrite', '0/2'),
        _tool('2', 'Bash', 'ls'),
        _tool('3', 'TodoWrite', '1/2'),
        const AgentTextItem('好了'),
      ]);
      expect(grouped.map((i) => i.runtimeType.toString()).toList(), [
        'AgentUserItem',
        'AgentWorkItem',
        'AgentToolItem',
        'AgentTextItem',
      ]);
      expect((grouped[1] as AgentWorkItem).steps.length, 2);
      expect((grouped[2] as AgentToolItem).id, '3');
    });

    test(
        'thinking and what was said stand in the text; each run of calls '
        'folds on its own', () {
      final grouped = groupAgentWork([
        const AgentUserItem('改一下侧栏'),
        const AgentThinkingItem('先找侧栏在哪'),
        const AgentTextItem('我先看看代码。'),
        _tool('1', 'Grep', 'Sidebar'),
        const AgentThinkingItem('找到了'),
        _tool('2', 'Edit', '/s.dart', input: {'file_path': '/s.dart'}),
        const AgentTextItem('改好了。'),
        const AgentNoteItem('用时 1 分钟', turnEnd: true),
      ]);
      expect(grouped.map((i) => i.runtimeType.toString()).toList(), [
        'AgentUserItem',
        'AgentThinkingItem',
        'AgentTextItem',
        'AgentWorkItem',
        'AgentThinkingItem',
        'AgentWorkItem',
        'AgentTextItem',
        'AgentNoteItem',
      ]);
      expect((grouped[3] as AgentWorkItem).summary, '搜索了 1 次');
      expect((grouped[5] as AgentWorkItem).summary, '改了 1 个文件');
      expect((grouped[6] as AgentTextItem).text, '改好了。');
    });

    test('a thought before the answer stands in the text', () {
      final grouped = groupAgentWork([
        const AgentUserItem('你好'),
        const AgentThinkingItem('打个招呼'),
        const AgentTextItem('你好！'),
      ]);
      expect(grouped.map((i) => i.runtimeType.toString()).toList(),
          ['AgentUserItem', 'AgentThinkingItem', 'AgentTextItem']);
    });

    test('work knows how long it took, from its first step to its last end',
        () {
      final items = groupAgentWork(agentItems([
        _ev(1, 'user', {'text': '跑'}),
        _ev(2, 'thinking', {'text': '想'},
            at: _t0.add(const Duration(seconds: 2))),
        _ev(3, 'tool_call', {'tool': 'Bash', 'summary': 'ls'},
            item: 'c1', at: _t0.add(const Duration(seconds: 3))),
        _ev(4, 'tool_result', {'output': 'a'},
            item: 'c1', at: _t0.add(const Duration(seconds: 44))),
        _ev(5, 'assistant', {'text': '好了'},
            at: _t0.add(const Duration(seconds: 45))),
      ], const AgentPartial()));
      final work = items[2] as AgentWorkItem;
      expect(work.took, const Duration(seconds: 41));
      expect(agentWorkTook(work), '工作了 41 秒');
      expect(agentWorkTook(AgentWorkItem([_tool('1', 'Bash', 'ls')])), isNull);
    });

    testWidgets('finished work is one line saying what it did', (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        AgentThinkingItem('先找侧栏在哪\n再看看', at: _t0),
        AgentTextItem('我先看看代码。', at: _t0.add(const Duration(seconds: 1))),
        AgentToolItem(
            id: '1',
            tool: 'Bash',
            summary: 'ls',
            input: const {'command': 'ls'},
            output: 'a',
            at: _t0.add(const Duration(seconds: 2)),
            doneAt: _t0.add(const Duration(seconds: 42))),
      ]))));
      expect(find.text('思考 1 次 · 运行了 1 条命令'), findsOneWidget);
      expect(find.text('ls'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.text('先找侧栏在哪'), findsOneWidget);
      expect(find.textContaining('我先看看代码', findRichText: true), findsOneWidget);
      expect(find.text('ls'), findsOneWidget);
      expect(find.text('思考过程'), findsNothing);
    });

    testWidgets('a thought opens onto all of it', (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        const AgentThinkingItem('第一句\n第二句'),
        _tool('1', 'Bash', 'ls'),
      ]))));
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.textContaining('第二句'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agent-step-0')));
      await tester.pump();
      expect(find.textContaining('第二句'), findsOneWidget);
    });

    testWidgets('calls under way stay folded, as in the Claude app',
        (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          live: true,
          startedAt: DateTime.now().subtract(const Duration(seconds: 12)),
          work: AgentWorkItem([
            for (var i = 1; i <= 5; i++)
              _tool('$i', 'Bash', 'cmd$i', output: i == 5 ? null : 'ok'),
          ]))));
      expect(find.text('正在运行 · 运行了 5 条命令'), findsOneWidget);
      expect(find.text('cmd1'), findsNothing);
      expect(find.text('cmd5'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.text('cmd1'), findsOneWidget);
      expect(find.text('cmd5'), findsOneWidget);
    });

    testWidgets('it stays folded, live or not, unless opened by hand',
        (tester) async {
      Widget at(bool live) => _host(AgentWorkView(
          live: live,
          work: AgentWorkItem(
              [_tool('1', 'Bash', 'ls'), _tool('2', 'Bash', 'pwd')])));
      await tester.pumpWidget(at(true));
      expect(find.text('ls'), findsNothing);
      await tester.pumpWidget(at(false));
      expect(find.text('ls'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pumpWidget(at(false));
      expect(find.text('ls'), findsOneWidget);
    });

    testWidgets('a failed step is marked, and the line counts it',
        (tester) async {
      await tester.pumpWidget(_host(AgentWorkView(
          work: AgentWorkItem([
        _tool('1', 'Bash', 'false', output: 'boom', isError: true),
        _tool('2', 'Edit', '/a',
            input: {'file_path': '/a', 'old_string': 'a', 'new_string': 'b'}),
      ]))));
      expect(find.text('1 处出错'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.byIcon(Icons.close_rounded), findsOneWidget);
      // Inside a work block a step stays one line until tapped.
      expect(find.text('boom'), findsNothing);
      expect(find.byType(FileChangeView), findsNothing);
    });

    test('the summary counts each file once and names every kind', () {
      expect(
          agentWorkSummary([
            _tool('1', 'Edit', 'x', input: {'file_path': '/a'}),
            _tool('2', 'Edit', 'x', input: {'file_path': '/a'}),
            _tool('3', 'Write', 'x', input: {'file_path': '/b'}),
            _tool('4', 'Glob', '*.go'),
            _tool('5', 'WebSearch', 'flutter'),
            _tool('6', 'Task', '查资料'),
            _tool('7', 'mcp__rwc__list_memos', ''),
          ]),
          '改了 2 个文件 · 搜索了 1 次 · 上网 1 次 · 派了 1 个子任务 · 用了 1 次工具');
    });

    testWidgets('a command shows as in a terminal, its last lines first',
        (tester) async {
      final out = [for (var i = 1; i <= 20; i++) 'line $i'].join('\n');
      await tester.pumpWidget(_host(AgentToolView(
          tool: _tool('1', 'Bash', 'seq 20',
              input: {'command': 'seq 20'}, output: out))));
      await tester.tap(find.text('seq 20'));
      await tester.pump();
      expect(find.text('\$ seq 20'), findsOneWidget);
      expect(find.textContaining('line 20'), findsOneWidget);
      expect(find.textContaining('line 1\n'), findsNothing);
      await tester.tap(find.textContaining('前面还有 12 行'));
      await tester.pump();
      expect(find.textContaining('line 1\n'), findsOneWidget);
    });

    testWidgets('a failed command shows its output without a tap',
        (tester) async {
      await tester.pumpWidget(_host(AgentToolView(
          tool: _tool('1', 'Bash', 'false',
              input: {'command': 'false'},
              output: 'exit status 1',
              isError: true))));
      expect(find.text('exit status 1'), findsOneWidget);
      expect(find.text('出错'), findsOneWidget);
    });

    test('tools go by names the owner reads', () {
      expect(agentToolLabel('Bash'), '运行');
      expect(agentToolLabel('mcp__rwc__list_memos'), 'rwc · list_memos');
      expect(agentToolLabel('Frobnicate'), 'Frobnicate');
    });
  });

  group('diffs', () {
    test('a change counts the lines it adds and removes', () {
      final n = diffCounts([lineDiff('a\nb', 'a\nc\nd')]);
      expect(n.added, 2);
      expect(n.removed, 1);
    });

    testWidgets('a file change names the file and its counts', (tester) async {
      await tester.pumpWidget(_host(FileChangeView(
          path: '/Users/alice/x/main.go',
          changes: [lineDiff('a\nb', 'a\nc')])));
      expect(find.text('main.go'), findsOneWidget);
      expect(find.text('+1'), findsOneWidget);
      expect(find.text('−1'), findsOneWidget);
    });

    testWidgets('a long diff shows its start and the rest on a tap',
        (tester) async {
      final after = [for (var i = 0; i < 50; i++) 'n$i'].join('\n');
      await tester.pumpWidget(_host(DiffView(lineDiff('', after))));
      expect(find.text('+ n19'), findsOneWidget);
      expect(find.text('+ n20'), findsNothing);
      await tester.tap(find.text('展开其余 30 行'));
      await tester.pump();
      expect(find.text('+ n49'), findsOneWidget);
    });
  });

  group('markdown', () {
    testWidgets('a table shows its cells', (tester) async {
      await tester.pumpWidget(_host(const AgentMarkdown(
          '| 文件 | 改动 |\n| --- | --- |\n| a.go | 修了登录 |\n')));
      expect(find.textContaining('修了登录', findRichText: true), findsOneWidget);
    });
  });

  group('the turn', () {
    test('a turn starts at the first message after the last one ended', () {
      final later = _t0.add(const Duration(minutes: 3));
      expect(
          agentTurnStartedAt([
            _ev(1, 'user', {'text': 'a'}),
            _ev(2, 'turn_done', {}),
            _ev(3, 'user', {'text': 'b'}, at: later),
            _ev(4, 'user', {'text': 'c'},
                at: later.add(const Duration(seconds: 5))),
          ]),
          later);
      expect(agentTurnStartedAt([_ev(1, 'turn_done', {})]), isNull);
    });

    test('elapsed time reads in seconds, then minutes', () {
      expect(agentElapsed(const Duration(seconds: 12)), '12 秒');
      expect(agentElapsed(const Duration(seconds: 185)), '3 分 05 秒');
      expect(agentElapsed(const Duration(minutes: 62)), '1 小时 02 分');
    });

    test('the end of a turn carries its last answer', () {
      final items = agentItems([
        _ev(1, 'user', {'text': '改'}),
        _ev(2, 'assistant', {'text': '先看看'}),
        _ev(3, 'assistant', {'text': '改好了'}),
        _ev(4, 'turn_done', {'duration_ms': 1500}),
      ], const AgentPartial());
      final end = items.last as AgentNoteItem;
      expect(end.turnEnd, isTrue);
      expect(end.reply, '改好了');
    });

    testWidgets('the answer can be copied under it', (tester) async {
      String? copied;
      tester.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String?;
        }
        return null;
      });
      await _open(
          tester,
          _Store(_thread(), [
            _ev(1, 'user', {'text': '改'}),
            _ev(2, 'assistant', {'text': '改好了'}),
            _ev(3, 'turn_done', {'duration_ms': 1500}),
          ]));
      await tester.tap(find.byKey(const ValueKey('agent-copy-reply')));
      await tester.pump();
      expect(copied, '改好了');
      tester.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
    });

    testWidgets('while it works the bottom line says so', (tester) async {
      await _open(
          tester,
          _Store(_thread(status: 'running'), [
            _ev(1, 'user', {'text': '跑测试'}),
          ]));
      expect(find.text('思考中…'), findsOneWidget);
    });

    testWidgets('a task list at the end keeps the work live', (tester) async {
      await _open(
          tester,
          _Store(_thread(status: 'running'), [
            _ev(1, 'user', {'text': '跑测试'}),
            _ev(2, 'tool_call', {'tool': 'Bash', 'summary': 'go test'},
                item: 'c1'),
            _ev(3, 'tool_result', {'output': 'ok'}, item: 'c1'),
            _ev(
                4,
                'tool_call',
                {
                  'tool': 'TodoWrite',
                  'summary': '1/2',
                  'input': {
                    'todos': [
                      {
                        'content': 'a',
                        'activeForm': 'doing a',
                        'status': 'completed'
                      },
                      {
                        'content': 'b',
                        'activeForm': 'doing b',
                        'status': 'pending'
                      },
                    ]
                  }
                },
                item: 'c2'),
            _ev(5, 'tool_result', {'output': 'ok'}, item: 'c2'),
          ]),
          settle: false);
      await tester.pump(const Duration(seconds: 1));
      // The calls fold; the line at the bottom says it is still at it.
      expect(find.text('运行了 1 条命令'), findsOneWidget);
      expect(find.text('go test'), findsNothing);
      expect(find.text('✻'), findsOneWidget);
    });

    testWidgets('while it works, the line at the bottom keeps the time',
        (tester) async {
      await _open(
          tester,
          _Store(_thread(status: 'running'), [
            _ev(1, 'user', {'text': '跑测试'}),
            _ev(2, 'tool_call', {'tool': 'Bash', 'summary': 'go test'},
                item: 'c1'),
          ]),
          settle: false);
      expect(find.text('正在运行 · 运行了 1 条命令'), findsOneWidget);
      expect(find.text('go test'), findsNothing);
      expect(find.text('✻'), findsOneWidget);
    });
  });

  group('asking the owner', () {
    AgentPending pending(String tool, Map<String, dynamic> input,
            {String kind = 'tool', String summary = ''}) =>
        AgentPending(
            requestId: 'r1',
            kind: kind,
            tool: tool,
            summary: summary,
            input: input,
            at: _t0);

    testWidgets('a plan goes ahead in the mode picked', (tester) async {
      final store = await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            pending('ExitPlanMode', {'plan': '## 计划\n1. 改登录页'})
          ])));
      expect(find.text('计划写好了，开始做吗？'), findsOneWidget);
      expect(find.textContaining('改登录页', findRichText: true), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-plan-accept')));
      await tester.pumpAndSettle();
      expect(store.calls, ['respond r1 true ', 'mode acceptEdits']);
    });

    testWidgets('a plan can be sent back to keep planning', (tester) async {
      final store = await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            pending('ExitPlanMode', {'plan': '计划'})
          ])));
      await tester.tap(find.byKey(const ValueKey('agent-plan-keep')));
      await tester.pumpAndSettle();
      expect(store.calls.single, startsWith('respond r1 false 用户想继续规划'));
    });

    testWidgets('a step can be refused with what to do instead',
        (tester) async {
      final store = await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            pending('Bash', {'command': 'rm -rf build'},
                summary: 'rm -rf build')
          ])));
      await tester.tap(find.byKey(const ValueKey('agent-explain')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('agent-deny-reason')), '只删 build/tmp');
      await tester.tap(find.byKey(const ValueKey('agent-deny-explained')));
      await tester.pumpAndSettle();
      expect(store.calls, ['respond r1 false 只删 build/tmp']);
    });

    testWidgets('an edit to approve shows its diff', (tester) async {
      await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            pending(
                'Edit',
                {
                  'file_path': '/a.go',
                  'old_string': 'old',
                  'new_string': 'new'
                },
                summary: '/a.go')
          ])));
      expect(find.text('它要改文件，允许吗？'), findsOneWidget);
      expect(find.text('- old'), findsOneWidget);
      expect(find.text('+ new'), findsOneWidget);
    });

    testWidgets('on a computer Enter allows and Esc refuses', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        final store = await _open(
            tester,
            _Store(_thread(status: 'waiting', pending: [
              pending('Bash', {'command': 'ls'}, summary: 'ls')
            ])));
        expect(find.text('回车允许 · Esc 拒绝'), findsOneWidget);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pumpAndSettle();
        expect(store.calls, ['respond r1 true ']);
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });

    testWidgets('several questions are answered together', (tester) async {
      final store = await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            pending(
                'AskUserQuestion',
                {
                  'questions': [
                    {
                      'question': '用哪个数据库？',
                      'options': [
                        {'label': 'SQLite'},
                        {'label': 'Postgres'}
                      ]
                    },
                    {
                      'question': '要哪些功能？',
                      'multiSelect': true,
                      'options': [
                        {'label': '导出'},
                        {'label': '分享'}
                      ]
                    },
                  ]
                },
                kind: 'question')
          ])));
      await tester.tap(find.text('SQLite'));
      await tester.tap(find.text('导出'));
      await tester.tap(find.text('分享'));
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('agent-answer')));
      await tester.pumpAndSettle();
      expect(store.calls, ['respond r1 false 用哪个数据库？：SQLite\n要哪些功能？：导出、分享']);
    });
  });

  group('the box', () {
    test('↑ walks back through what was sent', () {
      const sent = ['a', 'b', 'c'];
      expect(EnterToSend.previous(sent, ''), 'c');
      expect(EnterToSend.previous(sent, 'c'), 'b');
      expect(EnterToSend.previous(sent, 'a'), isNull);
      expect(EnterToSend.previous(const [], ''), isNull);
    });

    testWidgets('on a computer Esc stops the turn', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        final store = await _open(
            tester,
            _Store(_thread(status: 'running'), [
              _ev(1, 'user', {'text': '跑'}),
            ]));
        await tester.tap(find.byKey(const ValueKey('agent-input')));
        await tester.sendKeyEvent(LogicalKeyboardKey.escape);
        await tester.pumpAndSettle();
        expect(store.calls, ['interrupt']);
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });

    testWidgets('on a computer ↑ in the empty box brings back the last one',
        (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        await _open(
            tester,
            _Store(_thread(), [
              _ev(1, 'user', {'text': '第一句'}),
              _ev(2, 'user', {'text': '第二句'}),
            ]));
        await tester.tap(find.byKey(const ValueKey('agent-input')));
        await tester.sendKeyEvent(LogicalKeyboardKey.arrowUp);
        await tester.pump();
        final field =
            tester.widget<TextField>(find.byKey(const ValueKey('agent-input')));
        expect(field.controller!.text, '第二句');
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });
  });

  testWidgets('a lost connection says so and can be retried now',
      (tester) async {
    final store = _Store(_thread())..failures = 1;
    await _open(tester, store);
    expect(find.textContaining('连不上这台电脑'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('agent-retry')));
    await tester.pumpAndSettle();
    expect(find.textContaining('连不上这台电脑'), findsNothing);
  });

  group('batch 2: subagents, 本次都允许, slash commands', () {
    List<AgentEvent> taskEvents({bool done = false}) => [
          _ev(1, 'user', {'text': '查一下'}),
          _ev(
              2,
              'tool_call',
              {
                'tool': 'Task',
                'summary': '读代码',
                'input': {'description': '读代码'}
              },
              item: 'task'),
          _ev(3, 'tool_call',
              {'tool': 'Read', 'summary': '/p/main.go', 'parent': 'task'},
              item: 's1'),
          _ev(4, 'tool_result', {'output': 'package main', 'parent': 'task'},
              item: 's1'),
          _ev(5, 'tool_call',
              {'tool': 'Grep', 'summary': 'TODO', 'parent': 'task'},
              item: 's2'),
          if (done) _ev(6, 'tool_result', {'output': '没有 TODO'}, item: 'task'),
        ];

    test('a subagent\'s calls hang under its Task, not in the conversation',
        () {
      final items = agentItems(taskEvents(), const AgentPartial());
      final tools = items.whereType<AgentToolItem>().toList();
      expect(tools.map((t) => t.id), ['task']);
      expect(tools.single.children.map((c) => c.id), ['s1', 's2']);
      expect(tools.single.children.first.output, 'package main');
      expect(tools.single.children.last.output, isNull);
    });

    testWidgets('a running Task says what its subagent is on', (tester) async {
      final store = _Store(_thread(status: 'running'), taskEvents());
      await _open(tester, store, settle: false);
      await tester.tap(find.byKey(const ValueKey('agent-work')));
      await tester.pump();
      expect(find.textContaining('已经用了 2 次工具 · 正在搜索 TODO'), findsOneWidget);
      await tester.tap(find.text('子任务'));
      await tester.pump(const Duration(seconds: 1));
      expect(find.byKey(const ValueKey('tool-s1')), findsOneWidget);
      expect(find.byKey(const ValueKey('tool-s2')), findsOneWidget);
    });

    testWidgets('a finished Task sums up what its subagent did',
        (tester) async {
      await tester.pumpWidget(_host(AgentToolView(
          tool: (agentItems(taskEvents(done: true), const AgentPartial())
              .whereType<AgentToolItem>()
              .single))));
      expect(find.text('读了 1 个文件 · 搜索了 1 次'), findsOneWidget);
    });

    testWidgets('本次都允许 answers with always', (tester) async {
      final store = await _open(
          tester,
          _Store(_thread(status: 'waiting', pending: [
            AgentPending(
                requestId: 'r1',
                kind: 'tool',
                tool: 'Bash',
                summary: 'git status',
                input: const {'command': 'git status'},
                at: _t0,
                always: '本次对话里 git status 命令都允许'),
          ])));
      await tester.tap(find.byKey(const ValueKey('agent-allow-always')));
      await tester.pumpAndSettle();
      expect(store.calls, ['respond r1 true  always']);
    });

    test('the rule given shows in the timeline; what it let through does not',
        () {
      final items = agentItems([
        _ev(1, 'approval_done',
            {'decision': 'allow', 'always': '本次对话里 git 命令都允许'},
            item: 'r1'),
        _ev(2, 'approval_done', {'decision': 'allow', 'auto': true},
            item: 'r2'),
      ], const AgentPartial());
      expect(items.whereType<AgentNoteItem>().map((n) => n.text),
          ['你允许了，本次对话里 git 命令都允许']);
    });

    test('commands match by name first, then by what they say', () {
      const all = [
        AgentCommand(name: 'compact', description: 'Free up context'),
        AgentCommand(name: 'context', description: 'Show context usage'),
        AgentCommand(name: 'clear', aliases: ['reset']),
        AgentCommand(name: 'dbs-goal', description: '把目标说清'),
      ];
      expect(matchAgentCommands(all, 'co').map((c) => c.name),
          ['compact', 'context']);
      expect(matchAgentCommands(all, 'res').map((c) => c.name), ['clear']);
      expect(matchAgentCommands(all, '目标').map((c) => c.name), ['dbs-goal']);
      expect(matchAgentCommands(all, '').length, 4);
    });

    testWidgets('typing / lists the commands; a tap puts one in the box',
        (tester) async {
      final store = _Store(_thread())
        ..commandList = const [
          AgentCommand(
              name: 'compact',
              description: 'Free up context',
              argumentHint: '<instructions>'),
          AgentCommand(name: 'clear', description: 'Start over'),
        ];
      await _open(tester, store);
      await tester.enterText(find.byKey(const ValueKey('agent-input')), '/');
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agent-slash-menu')), findsOneWidget);
      expect(find.text('Free up context'), findsOneWidget);
      await tester.enterText(find.byKey(const ValueKey('agent-input')), '/cl');
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('slash-compact')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('slash-clear')));
      await tester.pumpAndSettle();
      final field =
          tester.widget<TextField>(find.byKey(const ValueKey('agent-input')));
      expect(field.controller!.text, '/clear ');
      expect(find.byKey(const ValueKey('agent-slash-menu')), findsNothing);
    });

    testWidgets('on a computer Enter picks the command, then sends it',
        (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        final store = _Store(_thread())
          ..commandList = const [
            AgentCommand(name: 'compact'),
            AgentCommand(name: 'context'),
          ];
        await _open(tester, store);
        await tester.tap(find.byKey(const ValueKey('agent-input')));
        await tester.enterText(
            find.byKey(const ValueKey('agent-input')), '/co');
        await tester.pumpAndSettle();
        await tester.sendKeyEvent(LogicalKeyboardKey.arrowDown);
        await tester.pumpAndSettle();
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pumpAndSettle();
        final field =
            tester.widget<TextField>(find.byKey(const ValueKey('agent-input')));
        expect(field.controller!.text, '/context ');
        expect(store.calls, isEmpty);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pumpAndSettle();
        expect(store.calls, ['send /context']);
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });
  });

  group('batch 3: change panel, @ files', () {
    Map<String, dynamic> edit(String path, String a, String b) =>
        {'file_path': path, 'old_string': a, 'new_string': b};

    List<AgentEvent> turn({bool failedWrite = false}) => [
          _ev(1, 'user', {'text': '改一下'}),
          _ev(
              2,
              'tool_call',
              {
                'tool': 'Edit',
                'summary': 'a.dart',
                'input': edit('/p/lib/a.dart', 'x\ny', 'x\nz')
              },
              item: 'e1'),
          _ev(3, 'tool_result', {'output': 'ok'}, item: 'e1'),
          _ev(
              4,
              'tool_call',
              {
                'tool': 'Write',
                'summary': 'b.dart',
                'input': {
                  'file_path': '/p/lib/src/b.dart',
                  'content': '1\n2\n3'
                }
              },
              item: 'w1'),
          _ev(5, 'tool_result',
              {'output': failedWrite ? 'no' : 'ok', 'is_error': failedWrite},
              item: 'w1'),
          _ev(
              6,
              'tool_call',
              {
                'tool': 'Edit',
                'summary': 'a.dart',
                'input': edit('/p/lib/a.dart', 'q', 'r')
              },
              item: 'e2'),
          _ev(7, 'tool_result', {'output': 'ok'}, item: 'e2'),
          _ev(
              8,
              'tool_call',
              {
                'tool': 'Read',
                'summary': 'c.dart',
                'input': {'file_path': '/p/c.dart'}
              },
              item: 'r1'),
          _ev(9, 'tool_result', {'output': 'ok'}, item: 'r1'),
          _ev(10, 'assistant', {'text': '好了'}),
          _ev(11, 'turn_done', {'duration_ms': 3000}),
        ];

    test('a turn end carries its file changes, by file', () {
      final end = agentItems(turn(), const AgentPartial())
          .whereType<AgentNoteItem>()
          .singleWhere((n) => n.turnEnd);
      expect(end.changes.map((t) => t.id), ['e1', 'w1', 'e2']);
      final files = agentTurnEdits(end.changes);
      expect(files.map((f) => f.label), ['a.dart', 'src/b.dart']);
      expect(files[0].changes.length, 2);
      expect(files[1].written, isTrue);
      final n = agentEditCounts(files);
      expect((n.added, n.removed), (5, 2));
      // A change that failed is not one.
      final failed = agentItems(turn(failedWrite: true), const AgentPartial())
          .whereType<AgentNoteItem>()
          .singleWhere((n) => n.turnEnd);
      expect(failed.changes.map((t) => t.id), ['e1', 'e2']);
    });

    testWidgets('the turn end opens the change panel', (tester) async {
      await _open(tester, _Store(_thread())..events = turn());
      expect(find.text('改了 2 个文件'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-turn-changes')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agent-changes-panel')), findsOneWidget);
      expect(find.text('这一轮改了 2 个文件'), findsOneWidget);
      expect(find.text('src/b.dart（新写）'), findsOneWidget);
    });

    test('an @ counts only at a word start, up to the cursor', () {
      TextEditingValue v(String t, [int? c]) => TextEditingValue(
          text: t, selection: TextSelection.collapsed(offset: c ?? t.length));
      expect(agentMentionAt(v('看看 @lib/a')), (at: 3, query: 'lib/a'));
      expect(agentMentionAt(v('@')), (at: 0, query: ''));
      expect(agentMentionAt(v('mail a@b.com')), isNull);
      expect(agentMentionAt(v('@a.dart 然后')), isNull);
      expect(agentMentionAt(v('@a.dart 然后', 3)), (at: 0, query: 'a.'));
    });

    testWidgets('typing @ lists the files; a pick puts the path in',
        (tester) async {
      final store = _Store(_thread())
        ..pathList = const ['lib/', 'lib/a.dart', 'README.md'];
      await _open(tester, store);
      await tester.enterText(find.byKey(const ValueKey('agent-input')), '看 @');
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agent-mention-menu')), findsOneWidget);
      expect(find.byKey(const ValueKey('mention-README.md')), findsOneWidget);
      await tester.enterText(
          find.byKey(const ValueKey('agent-input')), '看 @lib');
      await tester.pump(const Duration(milliseconds: 200));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('mention-README.md')), findsNothing);
      expect(store.pathQueries.last, 'lib');
      // A folder is filled in, to go on typing in it.
      await tester.tap(find.byKey(const ValueKey('mention-lib/')));
      await tester.pumpAndSettle();
      final field =
          tester.widget<TextField>(find.byKey(const ValueKey('agent-input')));
      expect(field.controller!.text, '看 @lib/');
      await tester.pump(const Duration(milliseconds: 200));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('mention-lib/a.dart')));
      await tester.pumpAndSettle();
      expect(field.controller!.text, '看 @lib/a.dart ');
      expect(find.byKey(const ValueKey('agent-mention-menu')), findsNothing);
    });
  });

  group('the owner\'s message', () {
    testWidgets('on a computer it can be copied from under it', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      String? copied;
      tester.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String?;
        }
        return null;
      });
      try {
        await _open(
            tester,
            _Store(_thread(), [
              _ev(1, 'user', {'text': '帮我看看'}),
            ]));
        final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
        await mouse.addPointer(location: Offset.zero);
        addTearDown(mouse.removePointer);
        await mouse.moveTo(tester.getCenter(find.text('帮我看看')));
        await tester.pump(const Duration(milliseconds: 200));
        await tester.tap(find.byKey(const ValueKey('agent-copy-message-1')));
        await tester.pump();
        expect(copied, '帮我看看');
      } finally {
        tester.binding.defaultBinaryMessenger
            .setMockMethodCallHandler(SystemChannels.platform, null);
        debugDefaultTargetPlatformOverride = null;
      }
    });

    testWidgets('on a phone a long press offers copy', (tester) async {
      String? copied;
      tester.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String?;
        }
        return null;
      });
      await _open(
          tester,
          _Store(_thread(), [
            _ev(1, 'user', {'text': '帮我看看'}),
          ]));
      await tester.longPress(find.text('帮我看看'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('复制'));
      await tester.pumpAndSettle();
      expect(copied, '帮我看看');
      tester.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
    });

    testWidgets('a long message folds to eight lines', (tester) async {
      final long = [for (var i = 1; i <= 12; i++) '第 $i 行'].join('\n');
      await _open(
          tester,
          _Store(_thread(), [
            _ev(1, 'user', {'text': long}),
          ]));
      final text = tester.widget<Text>(find.text(long));
      expect(text.maxLines, 8);
      await tester.tap(find.byKey(const ValueKey('agent-message-more-1')));
      await tester.pump();
      expect(tester.widget<Text>(find.text(long)).maxLines, isNull);
      expect(find.text('收起'), findsOneWidget);
    });
  });
}
