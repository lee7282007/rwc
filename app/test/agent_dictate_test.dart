import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_dictate.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';

class _Mic implements DictationMic {
  _Mic({this.allowed = true});
  final bool allowed;
  final started = <String>[];
  var stopped = 0;

  @override
  Future<bool> hasPermission() async => allowed;
  @override
  Future<void> start(String path) async => started.add(path);
  @override
  Future<void> stop() async => stopped++;
  @override
  Future<void> dispose() async {}
}

Future<TextEditingController> _pump(
    WidgetTester tester, AgentTranscriber? transcribe) async {
  final c = TextEditingController();
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: AgentComposer(
        controller: c,
        sending: false,
        busy: false,
        mode: null,
        onMode: null,
        onSend: () {},
        onInterrupt: () {},
        transcribe: transcribe,
      ),
    ),
  ));
  return c;
}

void main() {
  late _Mic mic;
  setUp(() {
    mic = _Mic();
    AgentDictation.mic = () => mic;
    AgentDictation.tempDir = () async => Directory.systemTemp.path;
  });

  testWidgets('a computer has no microphone button', (tester) async {
    await _pump(tester, null);
    expect(find.byKey(const ValueKey('agent-dictate')), findsNothing);
  });

  testWidgets('tap, speak, tap: the words go in where the cursor is',
      (tester) async {
    final sent = <String>[];
    final c = await _pump(tester, (path) async {
      sent.add(path);
      return '看看行情';
    });
    c.value = const TextEditingValue(
        text: '帮我。', selection: TextSelection.collapsed(offset: 2));

    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pump();
    expect(mic.started, hasLength(1));
    expect(mic.started.single, endsWith('.m4a'));
    await tester.pump(const Duration(seconds: 3));
    expect(find.text('0:03'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pumpAndSettle();
    expect(mic.stopped, 1);
    expect(sent, mic.started);
    expect(c.text, '帮我看看行情。');
    expect(c.selection.baseOffset, 6);
    expect(find.byKey(const ValueKey('agent-dictate-clock')), findsNothing);
  });

  testWidgets('nothing heard, or no microphone, says so', (tester) async {
    final c = await _pump(tester, (_) async => '');
    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pumpAndSettle();
    expect(c.text, '');
    expect(find.text('没听清，再说一遍'), findsOneWidget);

    mic = _Mic(allowed: false);
    await tester.pumpAndSettle(const Duration(seconds: 5));
    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pumpAndSettle();
    expect(mic.started, isEmpty);
    expect(find.textContaining('没有麦克风权限'), findsOneWidget);
  });

  testWidgets('a clip stops by itself at the limit', (tester) async {
    AgentDictation.maxLength = const Duration(seconds: 2);
    addTearDown(() => AgentDictation.maxLength = const Duration(minutes: 2));
    final c = await _pump(tester, (_) async => '好');
    await tester.tap(find.byKey(const ValueKey('agent-dictate')));
    await tester.pump();
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
    expect(mic.stopped, 1);
    expect(c.text, '好');
  });
}
