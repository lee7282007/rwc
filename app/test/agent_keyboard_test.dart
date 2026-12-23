import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';

void main() {
  testWidgets('pulling down on the box puts the keyboard away', (tester) async {
    final input = TextEditingController();
    addTearDown(input.dispose);
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: Column(children: [
          const Expanded(child: SizedBox()),
          AgentComposer(
            controller: input,
            sending: false,
            busy: false,
            mode: null,
            onMode: null,
            onSend: () {},
            onInterrupt: () {},
          ),
        ]),
      ),
    ));
    final field = find.byKey(const ValueKey('agent-input'));
    await tester.tap(field);
    await tester.pump();
    bool focused() =>
        tester.binding.focusManager.primaryFocus?.context
            ?.findAncestorWidgetOfExactType<EditableText>() !=
        null;
    expect(focused(), isTrue);

    // A nudge, or a sideways drag, keeps it.
    await tester.drag(field, const Offset(0, 10));
    await tester.pump();
    expect(focused(), isTrue);
    await tester.drag(field, const Offset(80, 35));
    await tester.pump();
    expect(focused(), isTrue);

    // A pull down puts it away.
    await tester.drag(field, const Offset(0, 60));
    await tester.pump();
    expect(focused(), isFalse);
  });
}
