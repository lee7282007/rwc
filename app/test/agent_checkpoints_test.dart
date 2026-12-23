import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/agents/agent_client.dart';
import 'package:rwc_app/agents/agent_thread_screen.dart';
import 'package:rwc_app/agents/agent_changes.dart';
import 'package:rwc_app/agents/agent_models.dart';
import 'package:rwc_app/agents/agent_rich.dart';
import 'package:rwc_app/agents/agent_rewind.dart';

final _t0 = DateTime.utc(2026, 11, 26, 8);

AgentEvent _ev(int seq, String kind, [Map<String, dynamic> data = const {}]) =>
    AgentEvent(seq: seq, kind: kind, data: data, at: _t0);

/// Two turns: checkpoint 0, a message, its end, checkpoint 1, another
/// message, its end, checkpoint 2.
List<AgentEvent> _twoTurns() => [
      _ev(1, 'checkpoint', {'cp': 0, 'files': 0}),
      _ev(2, 'user', {'text': '第一轮'}),
      _ev(3, 'assistant', {'text': '写好了'}),
      _ev(4, 'turn_done', {'duration_ms': 1000}),
      _ev(5, 'checkpoint', {'cp': 1, 'files': 1, 'added': 3, 'removed': 0}),
      _ev(6, 'user', {'text': '第二轮'}),
      _ev(7, 'assistant', {'text': '改好了'}),
      _ev(8, 'turn_done', {'duration_ms': 1000}),
      _ev(9, 'checkpoint', {'cp': 2, 'files': 2, 'added': 5, 'removed': 1}),
    ];

void main() {
  group('checkpoints on the timeline', () {
    test('each message can go back to the checkpoint before it', () {
      final users = agentItems(_twoTurns(), const AgentPartial(v: 0))
          .whereType<AgentUserItem>()
          .toList();
      expect([for (final u in users) u.rewindTo], [0, 1]);
      expect([for (final u in users) u.seq], [2, 6]);
    });

    test('a turn\'s end carries its checkpoint', () {
      final ends = agentItems(_twoTurns(), const AgentPartial(v: 0))
          .whereType<AgentNoteItem>()
          .where((n) => n.turnEnd)
          .toList();
      expect(ends.length, 2);
      expect(ends[1].checkpoint?.cp, 2);
      expect(ends[1].checkpoint?.files, 2);
      expect(ends[1].checkpoint?.added, 5);
    });

    test('a rewound conversation folds what it left out', () {
      final events = [
        ..._twoTurns(),
        _ev(10, 'rewind', {
          'to_cp': 1,
          'files': true,
          'conversation': true,
          'undo_cp': 0,
          'hidden_from': 6,
          'hidden_to': 9,
        }),
      ];
      final items = agentItems(events, const AgentPartial(v: 0));
      final users = items.whereType<AgentUserItem>().toList();
      expect([for (final u in users) u.text], ['第一轮']);
      final fold = items.whereType<AgentRewindItem>().single;
      expect(fold.turns, 1);
      expect(fold.canUndo, isTrue);
      expect(fold.hidden.whereType<AgentUserItem>().single.text, '第二轮');
    });

    test('no undo once the conversation went on; undone shows nothing folded',
        () {
      final rewind = _ev(10, 'rewind', {
        'to_cp': 1,
        'files': false,
        'conversation': true,
        'undo_cp': -1,
        'hidden_from': 6,
        'hidden_to': 9,
      });
      var items = agentItems([
        ..._twoTurns(),
        rewind,
        _ev(11, 'user', {'text': '换个做法'})
      ], const AgentPartial(v: 0));
      expect(items.whereType<AgentRewindItem>().single.canUndo, isFalse);

      items = agentItems([
        ..._twoTurns(),
        rewind,
        _ev(11, 'rewind_undone', {'seq': 10})
      ], const AgentPartial(v: 0));
      expect(items.whereType<AgentRewindItem>(), isEmpty);
      expect(items.whereType<AgentUserItem>().length, 2);
    });

    test('files alone fold nothing', () {
      final items = agentItems([
        ..._twoTurns(),
        _ev(10, 'rewind',
            {'to_cp': 1, 'files': true, 'conversation': false, 'undo_cp': 0}),
      ], const AgentPartial(v: 0));
      final r = items.whereType<AgentRewindItem>().single;
      expect(r.files, isTrue);
      expect(r.conversation, isFalse);
      expect(r.hidden, isEmpty);
      expect(items.whereType<AgentUserItem>().length, 2);
    });

    test('only the newest standing rewind can be taken back', () {
      final a = _ev(10, 'rewind',
          {'to_cp': 1, 'files': true, 'conversation': false, 'undo_cp': 0});
      final b = _ev(11, 'rewind', {
        'to_cp': 1,
        'files': false,
        'conversation': true,
        'undo_cp': -1,
        'hidden_from': 6,
        'hidden_to': 9,
      });
      var items = agentItems([..._twoTurns(), a, b], const AgentPartial(v: 0));
      var r = items.whereType<AgentRewindItem>().toList();
      expect([for (final x in r) x.canUndo], [false, true]);

      items = agentItems([
        ..._twoTurns(),
        a,
        b,
        _ev(12, 'rewind_undone', {'seq': 11})
      ], const AgentPartial(v: 0));
      r = items.whereType<AgentRewindItem>().toList();
      expect(r.length, 1);
      expect(r.single.canUndo, isTrue);
    });
  });

  group('a checkpoint diff', () {
    test('a unified patch reads as its hunks', () {
      const patch = 'diff --git a/a.txt b/a.txt\n'
          'index 1..2 100644\n'
          '--- a/a.txt\n'
          '+++ b/a.txt\n'
          '@@ -1,2 +1,3 @@\n'
          ' one\n'
          '-two\n'
          '+TWO\n'
          '+three\n'
          '@@ -9 +10 @@\n'
          '-x\n'
          '+y\n';
      final hunks = parseUnifiedPatch(patch);
      expect(hunks.length, 2);
      expect([for (final l in hunks[0]) l.op],
          [DiffOp.same, DiffOp.removed, DiffOp.added, DiffOp.added]);
      expect(hunks[0][2].text, 'TWO');
    });

    test('files from the node become the changes panel\'s files', () {
      final d = AgentCheckpointDiff.fromJson({
        'cp': 2,
        'files': [
          {
            'path': 'a.txt',
            'status': 'modified',
            'added': 1,
            'removed': 1,
            'patch': '@@ -1 +1 @@\n-a\n+b\n'
          },
          {'path': 'pic.png', 'status': 'added', 'binary': true},
          {
            'path': 'huge.json',
            'status': 'modified',
            'added': 9000,
            'removed': 0,
            'cut': true
          },
        ],
        'foreign': ['mine.txt'],
      });
      final files = agentCheckpointEdits(d);
      expect([for (final f in files) f.label],
          ['a.txt', 'pic.png（二进制文件）', 'huge.json（改动太大，没有显示）']);
      expect(files[0].changes.single.length, 2);
      expect(d.foreign, ['mine.txt']);
    });
  });

  group('从这里改', () {
    testWidgets(
        'a long press on a message goes back, both, and puts the text back',
        (tester) async {
      final store = _Store(_twoTurns());
      await _open(tester, store);
      await tester.longPress(find.text('第二轮'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('从这里改'));
      await tester.pumpAndSettle();
      expect(store.calls, ['diff 1 current']);
      expect(find.text('a.txt'), findsOneWidget);
      expect(find.text('mine.txt'), findsOneWidget);
      expect(find.textContaining('也会被退回'), findsOneWidget);
      await tester.tap(find.text('两个都退'));
      await tester.pumpAndSettle();
      expect(store.calls.last, 'rewind 1 files=true conversation=true');
      final box = tester.widget<TextField>(find.byType(TextField).last);
      expect(box.controller?.text, '第二轮');
    });

    testWidgets('on a computer the pencil does it', (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      try {
        final store = _Store(_twoTurns());
        await _open(tester, store);
        final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
        await mouse.addPointer(location: Offset.zero);
        addTearDown(mouse.removePointer);
        await mouse.moveTo(tester.getCenter(find.text('第二轮')));
        await tester.pump(const Duration(milliseconds: 200));
        await tester.tap(find.byKey(const ValueKey('agent-rewind-6')));
        await tester.pumpAndSettle();
        await tester.tap(find.text('只退文件'));
        await tester.pumpAndSettle();
        expect(store.calls.last, 'rewind 1 files=true conversation=false');
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    });

    testWidgets('cancelling the chooser rewinds nothing', (tester) async {
      final store = _Store(_twoTurns());
      await _open(tester, store);
      await tester.longPress(find.text('第二轮'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('从这里改'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('取消'));
      await tester.pumpAndSettle();
      expect(store.calls, ['diff 1 current']);
    });

    testWidgets('a running conversation is not rewound', (tester) async {
      final store = _Store(_twoTurns(), status: 'running');
      await _open(tester, store);
      await tester.longPress(find.text('第二轮'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('从这里改'));
      await tester.pumpAndSettle();
      expect(store.calls, isEmpty);
      expect(find.text('先停止这个对话，再从这里改'), findsOneWidget);
    });

    testWidgets(
        'a checkpoint from the middle of an old conversation only '
        'takes the files back', (tester) async {
      final d = AgentCheckpointDiff.fromJson({
        'cp': 0,
        'legacy': true,
        'files': [
          {'path': 'a.txt', 'status': 'modified', 'added': 1, 'removed': 1},
        ],
      });
      expect(d.legacy, isTrue);
      expect(AgentCheckpointDiff.fromJson({'cp': 1}).legacy, isFalse);
      final chosen = <AgentRewindChoice>[];
      await tester.pumpWidget(MaterialApp(
          home: Scaffold(
              body: AgentRewindChooser(diff: d, onChoose: chosen.add))));
      expect(find.text('这条消息之前的对话没有检查点，只能退文件'), findsOneWidget);
      Widget button(String label) => tester.widget(find.ancestor(
          of: find.text(label),
          matching: find.byWidgetPredicate((w) => w is ButtonStyleButton)));
      expect((button('只退对话') as ButtonStyleButton).onPressed, isNull);
      expect((button('两个都退') as ButtonStyleButton).onPressed, isNull);
      await tester.tap(find.text('只退文件'));
      expect(chosen, [AgentRewindChoice.files]);
    });

    testWidgets('a turn\'s line opens what its checkpoint changed',
        (tester) async {
      final store = _Store(_twoTurns());
      await _open(tester, store);
      expect(find.text('2 个文件'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agent-checkpoint-2')));
      await tester.pumpAndSettle();
      expect(store.calls, ['diff 2']);
      expect(find.byKey(const ValueKey('agent-changes-panel')), findsOneWidget);
    });

    testWidgets('the folded turns can be opened and the rewind undone',
        (tester) async {
      final store = _Store([
        ..._twoTurns(),
        _ev(10, 'rewind', {
          'to_cp': 1,
          'files': true,
          'conversation': true,
          'undo_cp': 0,
          'hidden_from': 6,
          'hidden_to': 9,
        }),
      ]);
      await _open(tester, store);
      expect(find.text('第二轮'), findsNothing);
      expect(find.text('已退回的 1 轮'), findsOneWidget);
      await tester.tap(find.text('已退回的 1 轮'));
      await tester.pumpAndSettle();
      expect(find.text('第二轮'), findsOneWidget);
      await tester.tap(find.text('撤销'));
      await tester.pumpAndSettle();
      expect(store.calls.last, 'undo 10');
    });
  });
}

class _Store implements AgentsStore {
  _Store(this.events, {this.status = 'stopped'});
  List<AgentEvent> events;
  String status;
  final calls = <String>[];
  AgentCheckpointDiff diff = const AgentCheckpointDiff(cp: 1, files: [
    AgentFileDiff(
        path: 'a.txt', added: 1, removed: 1, patch: '@@ -1 +1 @@\n-a\n+b\n'),
    // Changed by hand: going back takes it away too.
    AgentFileDiff(
        path: 'mine.txt',
        status: 'deleted',
        removed: 1,
        patch: '@@ -1 +0,0 @@\n-x\n'),
  ], foreign: [
    'mine.txt'
  ]);

  AgentThread get thread => AgentThread(
      id: 't1', cwd: '/p/proj', status: status, createdAt: _t0, updatedAt: _t0);

  @override
  Future<AgentView> view(String id,
          {int after = 0, int pv = -1, int wait = 0}) async =>
      AgentView(
          thread: thread, events: events.where((e) => e.seq > after).toList());

  @override
  Future<AgentCheckpointDiff> checkpointDiff(String id, int cp,
      {bool againstCurrent = false}) async {
    calls.add('diff $cp${againstCurrent ? ' current' : ''}');
    return diff;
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

  @override
  Future<List<AgentCommand>> commands(String id) async => const [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Future<void> _open(WidgetTester tester, _Store store) async {
  await tester.pumpWidget(MaterialApp(
      home: AgentThreadScreen(store: store, threadId: 't1', longPoll: false)));
  await tester.pumpAndSettle();
}
