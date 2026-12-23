import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';

import 'agents_test.dart' show FakeAgents;

/// Fails the first [failures] long polls as the phone would after iOS cut
/// its connection, then answers each after the 25 s wait.
class _Flaky extends FakeAgents implements AgentsConnections {
  _Flaky({required super.thread, required this.failures});
  int failures;
  int resets = 0;
  int polls = 0;

  @override
  void resetConnections() => resets++;

  @override
  Future<AgentView> view(String id,
      {int after = 0, int pv = -1, int wait = 0}) async {
    if (wait == 0) return super.view(id, after: after, pv: pv);
    polls++;
    if (failures > 0) {
      failures--;
      throw const AgentsException('offline', '连不上这台电脑');
    }
    await Future<void>.delayed(const Duration(seconds: 25));
    return super.view(id, after: after, pv: pv);
  }
}

AgentThread _thread() => AgentThread(
      id: 't1',
      cwd: '/p',
      title: 't',
      status: 'idle',
      pending: const [],
      createdAt: DateTime(2026),
      updatedAt: DateTime(2026),
      live: true,
    );

void main() {
  testWidgets('one dropped connection is retried at once, with no banner',
      (tester) async {
    final store = _Flaky(thread: _thread(), failures: 1);
    await tester.pumpWidget(MaterialApp(
        home: AgentThreadScreen(store: store, threadId: 't1', longPoll: true)));
    await tester.pump();
    await tester.pump();
    expect(store.resets, 1);
    expect(store.polls, 2); // the retry went out without waiting
    expect(find.textContaining('连不上这台电脑'), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('a second failure in a row shows the banner', (tester) async {
    final store = _Flaky(thread: _thread(), failures: 2);
    await tester.pumpWidget(MaterialApp(
        home: AgentThreadScreen(store: store, threadId: 't1', longPoll: true)));
    await tester.pump();
    await tester.pump();
    expect(find.textContaining('连不上这台电脑'), findsOneWidget);
    await tester.pump(const Duration(seconds: 1)); // the 1 s back-off
    await tester.pump();
    expect(store.polls, 3);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });
}
