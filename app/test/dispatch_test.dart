import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/dispatch/dispatch_client.dart';
import 'package:rwc_app/dispatch/dispatch_models.dart';
import 'package:rwc_app/dispatch/dispatch_screen.dart';
import 'package:rwc_app/dispatch/dispatch_settings_card.dart';

class FakeDispatch implements DispatchStore {
  final messages = <DispatchMessage>[];
  final tasks = <DispatchTask>[];
  final said = <String>[];
  final commandIds = <String>[];
  final answers = <(int, String, bool)>[];
  bool ready = true;
  bool primary = true;
  int _seq = 0;

  DispatchMessage add(String role, String text, {int taskId = 0}) {
    final m = DispatchMessage(
        seq: ++_seq,
        role: role,
        text: text,
        taskId: taskId,
        at: DateTime(2026, 11, 14));
    messages.add(m);
    return m;
  }

  @override
  Future<DispatchSnapshot> fetch(
          {int after = 0, int version = -1, int wait = 0}) async =>
      DispatchSnapshot(
        messages: messages.where((m) => m.seq > after).toList(),
        tasks: List.of(tasks),
        version: _seq,
        ready: ready,
        primary: primary,
        primaryName: primary ? '' : 'alicemac-mini.pb',
      );

  @override
  Future<DispatchMessage> say(String text, {required String commandId}) async {
    said.add(text);
    commandIds.add(commandId);
    final m = add('user', text);
    add('assistant', '好，交给 Windows 上的 Claude 了。');
    return m;
  }

  @override
  Future<void> respond(int taskId, String requestId,
      {required bool allow, String message = ''}) async {
    answers.add((taskId, requestId, allow));
  }

  @override
  AgentsStore agentsFor(String nodeId) => throw UnimplementedError();
}

DispatchTask task(
        {List<AgentPending> pending = const [], String status = 'running'}) =>
    DispatchTask(
      id: 1,
      nodeId: 'n2',
      host: 'desktop-pc.pb',
      threadId: 'th1',
      cwd: r'C:\src\rwc-build\app',
      title: '跑测试',
      status: status,
      pending: pending,
      updatedAt: DateTime(2026, 11, 14),
    );

Widget _app(Widget child) => MaterialApp(home: child);

void main() {
  testWidgets('says something and shows the answer', (tester) async {
    final store = FakeDispatch();
    await tester
        .pumpWidget(_app(DispatchScreen(store: store, longPoll: false)));
    await tester.pumpAndSettle();
    expect(find.textContaining('跟我说要做什么'), findsOneWidget);

    await tester.enterText(
        find.byKey(const ValueKey('dispatch-input')), '让 Windows 跑测试');
    await tester.tap(find.byKey(const ValueKey('dispatch-send')));
    await tester.pumpAndSettle();

    expect(store.said, ['让 Windows 跑测试']);
    expect(store.commandIds.single, isNotEmpty);
    expect(find.text('让 Windows 跑测试'), findsOneWidget);
    expect(find.text('好，交给 Windows 上的 Claude 了。'), findsOneWidget);
  });

  testWidgets('a task card shows where it runs and passes on the owner\'s yes',
      (tester) async {
    final store = FakeDispatch();
    store.add('user', '装依赖');
    store.add('card', '跑测试', taskId: 1);
    store.tasks.add(task(status: 'waiting', pending: [
      AgentPending(
          requestId: 'r1',
          kind: 'tool',
          tool: 'Bash',
          summary: 'npm install',
          at: DateTime(2026, 11, 14)),
    ]));
    await tester
        .pumpWidget(_app(DispatchScreen(store: store, longPoll: false)));
    await tester.pumpAndSettle();

    expect(find.text('任务 #1  跑测试'), findsOneWidget);
    expect(find.text('desktop-pc · Claude Code · app'), findsOneWidget);
    expect(find.text('等你批准'), findsOneWidget);
    expect(find.text('它想：npm install'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('dispatch-allow-r1')));
    await tester.pumpAndSettle();
    expect(store.answers, [(1, 'r1', true)]);
  });

  testWidgets('says where to set it up, and when this is not the 主节点',
      (tester) async {
    final store = FakeDispatch()
      ..ready = false
      ..primary = false;
    await tester
        .pumpWidget(_app(DispatchScreen(store: store, longPoll: false)));
    await tester.pumpAndSettle();
    expect(find.textContaining('填写模型和 API key'), findsOneWidget);
    expect(find.textContaining('主节点 alicemac-mini.pb'), findsOneWidget);
  });

  testWidgets('the desktop card saves a key without showing the saved one',
      (tester) async {
    final api = FakeSettings();
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body:
                SingleChildScrollView(child: DispatchSettingsCard(api: api)))));
    await tester.pumpAndSettle();
    expect(find.textContaining('还没有 API key'), findsOneWidget);

    await tester.enterText(
        find.byKey(const ValueKey('dispatch-key')), ' sk-new-key-5678 ');
    await tester.tap(find.byKey(const ValueKey('dispatch-save')));
    await tester.pumpAndSettle();

    expect(api.updates.single['api_key'], ' sk-new-key-5678 ');
    expect(api.updates.single['provider'], 'deepseek');
    expect(api.updates.single['no_confirm'], false);
    expect(find.textContaining('调度助手」可以用了'), findsOneWidget);
    expect(find.textContaining('sk-new'), findsNothing);
  });
}

class FakeSettings implements DispatchSettingsApi {
  DispatchSettings saved = const DispatchSettings();
  final updates = <Map<String, Object?>>[];

  @override
  Future<DispatchSettings> get() async => saved;

  @override
  Future<DispatchSettings> update({
    String? provider,
    String? apiKey,
    String? baseUrl,
    String? model,
    String? taskMode,
    bool? noConfirm,
  }) async {
    updates.add({
      'provider': provider,
      'api_key': apiKey,
      'task_mode': taskMode,
      'no_confirm': noConfirm,
    });
    saved = DispatchSettings(
        provider: provider ?? saved.provider,
        hasKey: (apiKey ?? '').trim().isNotEmpty || saved.hasKey,
        keyHint: '…5678');
    return saved;
  }
}
