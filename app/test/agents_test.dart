import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_files.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/agents/agent_sessions_screen.dart';
import 'package:rwc_app/agents/agent_rich.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';

final _t0 = DateTime.utc(2026, 11, 10, 8);

AgentThread _thread(String id,
        {String status = 'idle',
        List<AgentPending> pending = const [],
        DateTime? updated,
        String title = '修一下登录页'}) =>
    AgentThread(
      id: id,
      cwd: '/Users/alice/Documents/project/backup',
      title: title,
      status: status,
      pending: pending,
      createdAt: _t0,
      updatedAt: updated ?? _t0,
      live: true,
    );

AgentEvent _ev(int seq, String kind, Map<String, dynamic> data,
        {String item = ''}) =>
    AgentEvent(seq: seq, kind: kind, itemId: item, data: data, at: _t0);

/// Holds every send until the test lets it through.
class _SlowSend extends FakeAgents {
  _SlowSend({required super.thread});
  final waiting = <Completer<void>>[];

  @override
  Future<AgentThread> send(String id, String text,
      {List<AgentAttachment> files = const []}) async {
    await super.send(id, text, files: files);
    final c = Completer<void>();
    waiting.add(c);
    await c.future;
    return thread;
  }
}

class FakeAgents implements AgentsStore {
  @override
  Future<AgentThread> setEffort(String id, String effort) async {
    calls.add('effort $id $effort');
    return thread;
  }

  @override
  Future<void> delete(String id) async => calls.add('delete $id');

  @override
  Future<AgentThread> setModel(String id, String model) async {
    calls.add('model $id $model');
    return thread;
  }

  @override
  Future<void> moveTo(String id, String host) async {
    calls.add('move $id $host');
  }

  @override
  Future<AgentThread> archive(String id, bool archived) async {
    calls.add('archive $id $archived');
    return thread;
  }

  FakeAgents(
      {required this.thread, this.events = const [], this.threads = const []});

  AgentThread thread;
  List<AgentEvent> events;
  List<AgentThread> threads;
  AgentHost host = const AgentHost(
      name: 'Alice的Mac mini',
      operateEnabled: true,
      providers: [
        AgentProviderInfo(id: 'claude', name: 'Claude Code', available: true)
      ]);
  final calls = <String>[];

  @override
  Future<AgentsSnapshot> snapshot({int since = -1, int wait = 0}) async =>
      AgentsSnapshot(host: host, threads: threads, version: 1);

  @override
  Future<List<AgentProject>> projects() async => const [];

  @override
  Future<AgentThread> create(
      {required String cwd,
      required String text,
      String mode = 'default',
      String model = '',
      String effort = '',
      List<AgentAttachment> files = const []}) async {
    calls.add('create $cwd $text $mode');
    return thread;
  }

  @override
  Future<AgentView> view(String id,
          {int after = 0, int pv = -1, int wait = 0}) async =>
      AgentView(
          thread: thread, events: events.where((e) => e.seq > after).toList());

  @override
  Future<AgentThread> send(String id, String text,
      {List<AgentAttachment> files = const []}) async {
    calls.add([
      'send $text',
      for (final f in files) '+${f.name}',
    ].join(' '));
    return thread;
  }

  final sentFiles = <String, Uint8List>{};

  @override
  Future<List<AgentCommand>> commands(String id) async => commandList;
  @override
  Future<List<String>> paths(String id, String query) async => const [];
  List<AgentCommand> commandList = const [];

  @override
  Future<Uint8List> file(String id, String name) async {
    calls.add('file $name');
    final b = sentFiles[name];
    if (b == null) throw const AgentsException('not_found', '没有这个文件');
    return b;
  }

  @override
  Future<AgentThread> interrupt(String id) async {
    calls.add('interrupt');
    return thread;
  }

  @override
  Future<AgentThread> respond(String id, String requestId,
      {required bool allow, String message = '', bool always = false}) async {
    calls.add('respond $requestId $allow $message${always ? ' always' : ''}');
    thread = _thread(thread.id, status: 'running');
    return thread;
  }

  @override
  Future<AgentThread> setMode(String id, String mode) async {
    calls.add('mode $mode');
    return thread;
  }

  @override
  Future<AgentThread> rename(String id, String title) async {
    calls.add('rename $id $title');
    thread = _thread(thread.id, title: title);
    threads = [
      for (final t in threads) t.id == id ? _thread(t.id, title: title) : t
    ];
    return thread;
  }

  @override
  Future<AgentThread> stop(String id) async {
    calls.add('stop');
    return thread;
  }

  @override
  Future<AgentCheckpointDiff> checkpointDiff(String id, int cp,
      {bool againstCurrent = false}) async {
    calls.add('diff $cp${againstCurrent ? ' current' : ''}');
    return AgentCheckpointDiff(cp: cp);
  }

  @override
  Future<AgentThread> rewind(String id, int cp,
      {required bool files, required bool conversation}) async {
    calls.add('rewind $cp files=$files conversation=$conversation');
    return thread;
  }

  @override
  Future<AgentThread> undoRewind(String id, int seq) async {
    calls.add('undo $seq');
    return thread;
  }

  // Conversations started outside rwc.
  List<AgentDiskSession> outside = const [];
  List<AgentEvent> outsideEvents = const [];
  bool stillOpen = false;

  @override
  Future<List<AgentDiskSession>> sessions() async => outside;

  @override
  Future<AgentSessionView> session(String id,
          {int since = -1, int wait = 0}) async =>
      AgentSessionView(
          session: outside.firstWhere((s) => s.id == id),
          events: outsideEvents);

  @override
  Future<AgentThread> continueSession(String id, {bool force = false}) async {
    calls.add('continue $id${force ? ' force' : ''}');
    if (stillOpen && !force) {
      throw const AgentsException('active_elsewhere', '这个对话刚刚还在别处进行，可能还开着');
    }
    thread = _thread('t_imported', title: '接着做的');
    return thread;
  }
}

AgentDiskSession _outside(String id, String title,
        {String source = 'desktop', bool active = false}) =>
    AgentDiskSession(
      id: id,
      cwd: '/Users/alice/Documents/project/mac',
      title: title,
      source: source,
      lastText: '还剩 55%。',
      updatedAt: _t0,
      active: active,
    );

void main() {
  group('models', () {
    test('a thread parses what the node sends', () {
      final t = AgentThread.fromJson({
        'id': 't_1',
        'provider': 'claude',
        'cwd': '/Users/alice/work/rwc',
        'title': 'hi',
        'status': 'waiting',
        'mode': 'acceptEdits',
        'last_seq': 7,
        'pending': [
          {
            'request_id': 'r1',
            'kind': 'tool',
            'tool': 'Bash',
            'summary': 'ls',
            'at': '2026-11-10T08:00:00Z'
          }
        ],
        'created_at': '2026-11-10T08:00:00Z',
        'updated_at': '2026-11-10T08:05:00Z',
        'live': true,
      });
      expect(t.projectName, 'rwc');
      expect(t.waiting, isTrue);
      expect(t.pending.single.summary, 'ls');
      expect(t.lastSeq, 7);
      expect(agentModeLabel(t.mode), '自动接受编辑');
    });

    test('a question lists its offered answers', () {
      final p = AgentPending.fromJson({
        'request_id': 'q',
        'kind': 'question',
        'tool': 'AskUserQuestion',
        'summary': '用哪个？',
        'input': {
          'questions': [
            {
              'question': '用哪个？',
              'options': [
                {'label': 'SQLite'},
                {'label': 'Postgres'}
              ]
            }
          ]
        },
      });
      expect(p.isQuestion, isTrue);
      expect(p.options, ['SQLite', 'Postgres']);
    });

    test('what waits on the owner comes first, then what is working', () {
      final sorted = sortAgentThreads([
        _thread('old', updated: _t0),
        _thread('busy',
            status: 'running', updated: _t0.subtract(const Duration(hours: 1))),
        _thread('new', updated: _t0.add(const Duration(minutes: 5))),
        _thread('ask',
            status: 'waiting',
            updated: _t0.subtract(const Duration(days: 1)),
            pending: [
              AgentPending(
                  requestId: 'r',
                  kind: 'tool',
                  tool: 'Bash',
                  summary: 'ls',
                  at: _t0)
            ]),
      ]);
      expect(sorted.map((t) => t.id), ['ask', 'busy', 'new', 'old']);
    });

    test('a tool result folds into its call and streaming text comes last', () {
      final items = agentItems([
        _ev(1, 'user', {'text': '列一下文件'}),
        _ev(2, 'session', {'model': 'claude-haiku-4-5'}),
        _ev(
            3,
            'tool_call',
            {
              'tool': 'Bash',
              'summary': 'ls',
              'input': {'command': 'ls'}
            },
            item: 'toolu_1'),
        _ev(4, 'tool_result', {'is_error': false, 'output': 'hello.txt'},
            item: 'toolu_1'),
        _ev(5, 'assistant', {'text': '有一个文件'}),
        _ev(6, 'turn_done', {'is_error': false, 'duration_ms': 3200}),
      ], const AgentPartial(text: '接下来', v: 3));
      expect(items.length, 6);
      expect(items[0], isA<AgentUserItem>());
      expect((items[1] as AgentNoteItem).text, contains('claude-haiku-4-5'));
      final tool = items[2] as AgentToolItem;
      expect(tool.output, 'hello.txt');
      expect(tool.summary, 'ls');
      expect((items[4] as AgentNoteItem).text, '这一轮做完了 · 3.2 秒');
      final last = items.last as AgentTextItem;
      expect(last.streaming, isTrue);
      expect(last.text, '接下来');
    });

    test('answers to approvals read as the owner\'s', () {
      final items = agentItems([
        _ev(1, 'approval_done', {'decision': 'allow'}),
        _ev(2, 'approval_done', {'decision': 'deny', 'message': ''}),
        _ev(3, 'approval_done', {'decision': 'answer', 'message': 'SQLite'}),
        _ev(4, 'error', {'text': '登录失效了'}),
      ], const AgentPartial());
      expect([for (final i in items) (i as AgentNoteItem).text],
          ['你允许了', '你拒绝了', '你回答：SQLite', '登录失效了']);
      expect((items.last as AgentNoteItem).problem, isTrue);
    });
  });

  group('screens', () {
    testWidgets('an approval card sends allow back to the computer',
        (tester) async {
      final pending = AgentPending(
          requestId: 'cli_7',
          kind: 'tool',
          tool: 'Bash',
          summary: 'echo rwc-ok',
          at: _t0);
      final store = FakeAgents(
        thread: _thread('t1', status: 'waiting', pending: [pending]),
        events: [
          _ev(1, 'user', {'text': '跑一下'}),
          _ev(2, 'approval',
              {'kind': 'tool', 'tool': 'Bash', 'summary': 'echo rwc-ok'},
              item: 'cli_7'),
        ],
      );
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      expect(find.text('它要运行命令，允许吗？'), findsOneWidget);
      expect(find.text('跑一下'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agent-allow')));
      await tester.pumpAndSettle();
      expect(store.calls, contains('respond cli_7 true '));
      expect(find.text('它要运行命令，允许吗？'), findsNothing);
    });

    test('a code card names its language as ChatGPT does', () {
      const md = 'run:\n```bash\nls\n```\nout:\n```\n10\n```\n'
          '```py\nprint(1)\n```\n~~~go\nx := 1\n~~~\n```rust\nfn\n```\n``x``';
      final got = agentLabelCodeFences(md).split('\n');
      expect(got, [
        'run:',
        '```Bash',
        'ls',
        '```',
        'out:',
        '```Plain text',
        '10',
        '```',
        '```Python',
        'print(1)',
        '```',
        '~~~Go',
        'x := 1',
        '~~~',
        '```Rust',
        'fn',
        '```',
        '``x``',
      ]);
    });

    testWidgets('the note a moved conversation goes on with is not shown',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1'), events: [
        _ev(1, 'user', {'text': '把菜单改好'}),
        _ev(2, 'assistant', {'text': '改了一半'}),
        _ev(3, 'user', {
          'text': '（rwc：a.pb 上的 Claude 限额用完了，这个对话转到这台电脑接着做。请接着把刚才没做完的事做完。）',
          'hidden': true,
        }),
        // An older node did not mark it.
        _ev(4, 'user', {
          'text': '（rwc：用户把这个对话从 b.pb 转到这台电脑接着做。请接着把刚才没做完的事做完。）',
        }),
        _ev(5, 'assistant', {'text': '接着改好了'}),
      ]);
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      expect(find.text('把菜单改好'), findsOneWidget);
      expect(find.textContaining('转到这台电脑接着做'), findsNothing);
      expect(find.textContaining('接着改好了'), findsOneWidget);
    });

    test('a full model id reads as its name', () {
      expect(agentModelLabel('claude-opus-5-5'), 'Opus 5.5');
      expect(agentModelLabel('claude-sonnet-5-5[1m]'), 'Sonnet 5.5');
      expect(agentModelLabel('claude-haiku-4'), 'Haiku 4');
      expect(agentModelLabel(''), '默认模型');
      expect(agentModelLabel('my-model'), 'my-model');
    });

    testWidgets('the model and the host are picked under the box',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store,
              threadId: 't1',
              hostName: 'mac.pb',
              longPoll: false,
              hostChoices: const [
            AgentPickOption('mac.pb', 'mac'),
            AgentPickOption('win.pb', 'win', hint: '额度还剩 70%'),
            AgentPickOption('linuxbox.pb', 'linuxbox',
                hint: '不在线', enabled: false),
          ])));
      await tester.pumpAndSettle();
      expect(find.text('默认模型 · Medium'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agent-model')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('pick-m:claude-opus-5-5')));
      await tester.pumpAndSettle();
      expect(store.calls, ['model t1 claude-opus-5-5']);

      await tester.tap(find.byKey(const ValueKey('agent-model')));
      await tester.pumpAndSettle();
      expect(find.text('思考强度'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('pick-e:xhigh')));
      await tester.pumpAndSettle();
      expect(store.calls.last, 'effort t1 xhigh');

      await tester.tap(find.byKey(const ValueKey('agent-host')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('pick-win.pb')));
      await tester.pumpAndSettle();
      expect(find.textContaining('把这个对话转到 win 接着做'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-move-confirm')));
      await tester.pumpAndSettle();
      expect(store.calls.last, 'move t1 win.pb');
    });

    testWidgets('a long conversation opens on its newest, without a jump',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1'), events: [
        for (var i = 0; i < 40; i++) ...[
          _ev(i * 3 + 1, 'user', {'text': '问题 $i'}),
          _ev(i * 3 + 2, 'assistant', {'text': '回答 $i\n\n${'很长的一段话。' * 20}'}),
          _ev(i * 3 + 3, 'turn_done', {'is_error': false, 'duration_ms': 1000}),
        ],
      ]);
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      // The first frame with the conversation in it already shows the end.
      await tester.pump();
      await tester.pump();
      expect(find.textContaining('回答 39'), findsOneWidget);
      expect(find.text('问题 0'), findsNothing);
      final list = tester.widget<ListView>(find.byType(ListView).first);
      expect(list.controller!.offset, 0);
      await tester.pumpAndSettle();
      expect(list.controller!.offset, 0);
      expect(find.textContaining('回答 39'), findsOneWidget);
    });

    testWidgets(
        'on a wide window the AI is at the left, the owner at the right',
        (tester) async {
      tester.view.physicalSize = const Size(1600, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final store = FakeAgents(thread: _thread('t1'), events: [
        _ev(1, 'user', {'text': '好'}),
        _ev(2, 'assistant', {'text': '改了'}),
      ]);
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      expect(tester.getTopLeft(find.textContaining('改了')).dx, lessThan(60));
      expect(tester.getTopRight(find.text('好')).dx, greaterThan(1540));
    });

    testWidgets('a message typed in the box is sent', (tester) async {
      final store = FakeAgents(thread: _thread('t1'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('agent-input')), '再加个测试');
      await tester.tap(find.byKey(const ValueKey('agent-send')));
      await tester.pumpAndSettle();
      expect(store.calls, ['send 再加个测试']);
    });

    testWidgets('more can be sent while one message is still on its way',
        (tester) async {
      final store = _SlowSend(thread: _thread('t1'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      final input = find.byKey(const ValueKey('agent-input'));
      final send = find.byKey(const ValueKey('agent-send'));
      String typed() => tester.widget<TextField>(input).controller!.text;

      await tester.enterText(input, '第一条');
      await tester.tap(send);
      await tester.pump();
      expect(typed(), '');
      await tester.enterText(input, '第二条');
      await tester.tap(send);
      await tester.pump();
      expect(typed(), '');
      // One at a time, so they arrive in the order they were written.
      expect(store.calls, ['send 第一条']);
      expect(find.text('正在发送 2 条…'), findsOneWidget);

      store.waiting.removeAt(0).complete();
      await tester.pump();
      await tester.pump();
      expect(store.calls, ['send 第一条', 'send 第二条']);
      store.waiting.removeAt(0).complete();
      await tester.pumpAndSettle();
      expect(find.textContaining('正在发送'), findsNothing);
    });

    testWidgets('what did not get through comes back to the box, in order',
        (tester) async {
      final store = _SlowSend(thread: _thread('t1'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      final input = find.byKey(const ValueKey('agent-input'));
      for (final text in ['第一条', '第二条']) {
        await tester.enterText(input, text);
        await tester.tap(find.byKey(const ValueKey('agent-send')));
        await tester.pump();
      }
      await tester.enterText(input, '还在写');
      store.waiting
          .removeAt(0)
          .completeError(const AgentsException('offline', '连不上'));
      await tester.pumpAndSettle();
      // The second is not sent ahead of the one that failed.
      expect(store.calls, ['send 第一条']);
      expect(tester.widget<TextField>(input).controller!.text, '第一条\n第二条\n还在写');
    });

    testWidgets('on a computer Enter sends and Shift+Enter does not',
        (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        final store = FakeAgents(thread: _thread('t1'));
        await tester.pumpWidget(MaterialApp(
            home: AgentThreadScreen(
                store: store, threadId: 't1', longPoll: false)));
        await tester.pumpAndSettle();
        await tester.enterText(
            find.byKey(const ValueKey('agent-input')), '第一行');
        await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
        await tester.pump();
        expect(store.calls, isEmpty);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pumpAndSettle();
        expect(store.calls, ['send 第一行']);
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });

    group('files sent with a message', () {
      final png = base64Decode(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==');
      const pasteboard = MethodChannel('pasteboard');

      // A computer's clipboard holding [image] or [text].
      void clipboard(WidgetTester tester, {Uint8List? image, String? text}) {
        final m = tester.binding.defaultBinaryMessenger;
        m.setMockMethodCallHandler(
            pasteboard,
            (call) async => switch (call.method) {
                  'files' => <Object?>[],
                  'image' => image,
                  _ => null,
                });
        m.setMockMethodCallHandler(
            SystemChannels.platform,
            (call) async => call.method == 'Clipboard.getData' && text != null
                ? {'text': text}
                : null);
        addTearDown(() {
          m.setMockMethodCallHandler(pasteboard, null);
          m.setMockMethodCallHandler(SystemChannels.platform, null);
        });
      }

      Future<void> paste(WidgetTester tester) async {
        await tester.sendKeyDownEvent(LogicalKeyboardKey.metaLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.keyV);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.metaLeft);
        await tester.pumpAndSettle();
      }

      testWidgets('on a computer a pasted screenshot goes with the message',
          (tester) async {
        debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
        try {
          clipboard(tester, image: png);
          final store = FakeAgents(thread: _thread('t1'));
          await tester.pumpWidget(MaterialApp(
              home: AgentThreadScreen(
                  store: store, threadId: 't1', longPoll: false)));
          await tester.pumpAndSettle();
          final input = find.byKey(const ValueKey('agent-input'));
          await tester.enterText(input, '看这个报错');
          await paste(tester);
          expect(
              find.byKey(const ValueKey('agent-attachment-0')), findsOneWidget);
          expect(tester.widget<TextField>(input).controller!.text, '看这个报错');

          await tester.tap(find.byKey(const ValueKey('agent-send')));
          await tester.pumpAndSettle();
          expect(store.calls.single, startsWith('send 看这个报错 +粘贴的图片 '));
          expect(
              find.byKey(const ValueKey('agent-attachment-0')), findsNothing);
        } finally {
          debugDefaultTargetPlatformOverride = null;
        }
      });

      testWidgets('text on the clipboard pastes as text', (tester) async {
        debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
        try {
          clipboard(tester, image: png, text: '从网页复制的字');
          final store = FakeAgents(thread: _thread('t1'));
          await tester.pumpWidget(MaterialApp(
              home: AgentThreadScreen(
                  store: store, threadId: 't1', longPoll: false)));
          await tester.pumpAndSettle();
          final input = find.byKey(const ValueKey('agent-input'));
          await tester.tap(input);
          await tester.pump();
          await paste(tester);
          expect(tester.widget<TextField>(input).controller!.text, '从网页复制的字');
          expect(
              find.byKey(const ValueKey('agent-attachment-0')), findsNothing);
        } finally {
          debugDefaultTargetPlatformOverride = null;
        }
      });

      testWidgets('files alone can be sent, and taken out first',
          (tester) async {
        final store = FakeAgents(thread: _thread('t1'));
        final files = AgentAttachments()
          ..add([
            AgentAttachment('a.txt', Uint8List.fromList([1]))
          ]);
        await tester.pumpWidget(MaterialApp(
            home: Scaffold(
                body: AgentComposer(
          controller: TextEditingController(),
          files: files,
          sending: false,
          busy: false,
          mode: 'auto',
          onMode: (_) {},
          onSend: () => store.send('t1', '', files: files.files),
          onInterrupt: () {},
        ))));
        expect(find.text('a.txt'), findsOneWidget);
        await tester.tap(find.byKey(const ValueKey('agent-attachment-remove')));
        await tester.pump();
        expect(find.text('a.txt'), findsNothing);
        expect(files.isEmpty, isTrue);
        expect(
            files.add([
              for (var i = 0; i <= agentMaxFiles; i++)
                AgentAttachment('$i.txt', Uint8List.fromList([1]))
            ]),
            contains('最多'));
        expect(files.files.length, agentMaxFiles);
      });

      testWidgets('a message shows the pictures and files it was sent with',
          (tester) async {
        final store = FakeAgents(thread: _thread('t1'), events: [
          _ev(1, 'user', {
            'text': '看看',
            'files': [
              {'name': 'a.png', 'size': 70, 'mime': 'image/png', 'image': true},
              {'name': '报价.pdf', 'size': 2048, 'mime': 'application/pdf'},
            ],
          }),
        ]);
        store.sentFiles['a.png'] = png;
        await tester.pumpWidget(MaterialApp(
            home: AgentThreadScreen(
                store: store, threadId: 't1', longPoll: false)));
        await tester.pumpAndSettle();
        expect(store.calls, ['file a.png']);
        expect(find.text('看看'), findsOneWidget);
        expect(find.text('报价.pdf'), findsOneWidget);
        expect(find.text('2 KB'), findsOneWidget);
        expect(find.byType(Image), findsOneWidget);
      });
    });

    testWidgets('the mode sits under the box and Auto comes first',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store, threadId: 't1', longPoll: false)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agent-mode')));
      await tester.pumpAndSettle();
      expect(agentModes.first, 'auto');
      expect(find.text('Auto'), findsWidgets);
      await tester.tap(find.text('计划模式'));
      await tester.pumpAndSettle();
      expect(store.calls, ['mode plan']);
    });

    testWidgets('the conversation\'s title renames it and names the computer',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1', title: '旧名字'));
      await tester.pumpWidget(MaterialApp(
          home: AgentThreadScreen(
              store: store,
              threadId: 't1',
              hostName: 'Alice的Mac mini',
              longPoll: false)));
      await tester.pumpAndSettle();
      expect(find.text('Alice的Mac mini · backup · 做完了'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-rename')));
      await tester.pumpAndSettle();
      // Saving the name unchanged sends nothing.
      await tester.tap(find.byKey(const ValueKey('agent-rename-save')));
      await tester.pumpAndSettle();
      expect(store.calls, isEmpty);

      await tester.tap(find.byKey(const ValueKey('agent-rename')));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('agent-rename-input')), '新名字');
      await tester.tap(find.byKey(const ValueKey('agent-rename-save')));
      await tester.pumpAndSettle();
      expect(store.calls, ['rename t1 新名字']);
      expect(find.text('新名字'), findsOneWidget);
    });
  });

  group('conversations started outside rwc', () {
    test('a session parses what the node sends', () {
      final s = AgentDiskSession.fromJson({
        'id': '3059657e-0000-4000-8000-000000000000',
        'provider': 'claude',
        'cwd': '/Users/alice/Documents/project/mac',
        'title': 'Mac mini 存储空间检查',
        'source': 'desktop',
        'last_text': '红盘速度测完了',
        'size': 13392000,
        'updated_at': '2026-11-10T08:00:00Z',
        'active': true,
      });
      expect(s.projectName, 'mac');
      expect(s.byHand, isTrue);
      expect(s.active, isTrue);
      expect(agentSourceLabel(s.source), 'Claude 桌面端');
      expect(AgentDiskSession.fromJson({'source': 'other'}).byHand, isFalse);
    });

    testWidgets(
        'one opens read-only and carries on here, asking first while it is open',
        (tester) async {
      final store = FakeAgents(thread: _thread('t1'));
      store.outside = [_outside('s1', 'Mac mini 存储空间检查', active: true)];
      store.stillOpen = true;
      store.outsideEvents = [
        _ev(1, 'user', {'text': '看看磁盘还剩多少'}),
        _ev(2, 'tool_call', {'tool': 'Bash', 'summary': 'df -h'},
            item: 'toolu_1'),
        _ev(3, 'tool_result', {'output': '45% used'}, item: 'toolu_1'),
        _ev(4, 'assistant', {'text': '还剩 55%。'}),
      ];
      await tester.pumpWidget(MaterialApp(
          home: AgentSessionScreen(
              store: store,
              session: store.outside.first,
              host: store.host,
              longPoll: false)));
      await tester.pumpAndSettle();
      expect(find.text('看看磁盘还剩多少'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-work')).first);
      await tester.pumpAndSettle();
      expect(find.text('df -h'), findsOneWidget);
      expect(find.text('还剩 55%。'), findsOneWidget);
      expect(find.textContaining('可能还开着这个对话'), findsOneWidget);
      // Read-only: no box to type in until it is carried on.
      expect(find.byKey(const ValueKey('agent-input')), findsNothing);

      await tester.tap(find.byKey(const ValueKey('agent-continue')));
      await tester.pumpAndSettle();
      expect(store.calls, ['continue s1']);
      await tester.tap(find.byKey(const ValueKey('agent-continue-anyway')));
      await tester.pumpAndSettle();
      expect(store.calls, ['continue s1', 'continue s1 force']);
      // Now it is a conversation on the phone like any other.
      expect(find.byKey(const ValueKey('agent-input')), findsOneWidget);
      expect(find.text('接着做的'), findsOneWidget);
    });

    testWidgets('carrying on needs phone control', (tester) async {
      final store = FakeAgents(thread: _thread('t1'));
      store.host =
          const AgentHost(name: 'mini', operateEnabled: false, providers: [
        AgentProviderInfo(id: 'claude', name: 'Claude Code', available: true)
      ]);
      store.outside = [_outside('s1', 'Mac mini 存储空间检查')];
      await tester.pumpWidget(MaterialApp(
          home: AgentSessionScreen(
              store: store,
              session: store.outside.first,
              host: store.host,
              longPoll: false)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agent-continue')));
      await tester.pump();
      expect(find.textContaining('允许手机控制 AI'), findsOneWidget);
      expect(store.calls, isEmpty);
    });
  });
}
