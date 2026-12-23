import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/memo.dart';
import 'package:rwc_app/screens/memo_screen.dart';

import 'fake_memo_store.dart';

void main() {
  void phoneSized(WidgetTester tester) {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
  }

  Future<FakeMemos> show(
      WidgetTester tester, void Function(FakeMemos) seed) async {
    final memos = FakeMemos();
    seed(memos);
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(home: MemoScreen(store: memos)));
    await tester.pump();
    await tester.pump();
    return memos;
  }

  testWidgets('items are grouped: in progress, to do, done', (tester) async {
    await show(tester, (m) {
      m.seed('给九月报名科学比赛');
      m.seed('导出会议纪要',
          status: MemoStatus.doing,
          assignee: 'Mac mini · Claude Code',
          claimedBy: 'Mac mini · Claude Code');
      m.seed('修好录音 5 分钟就停',
          status: MemoStatus.done,
          createdBy: 'Windows · Codex',
          claimedBy: 'Windows · Codex');
    });
    final doing = tester.getTopLeft(find.text('进行中')).dy;
    final todo = tester.getTopLeft(find.text('待办')).dy;
    final done = tester.getTopLeft(find.text('已完成')).dy;
    expect(doing < todo && todo < done, isTrue);
    expect(find.textContaining('Mac mini · Claude Code 在做'), findsOneWidget);
    expect(find.textContaining('Windows · Codex 完成'), findsOneWidget);
  });

  testWidgets('a question from a computer comes first and asks for a reply',
      (tester) async {
    await show(tester, (m) {
      m.seed('整理照片', status: MemoStatus.doing, claimedBy: 'Windows · Codex');
      m.seed('导出会议纪要',
          status: MemoStatus.waiting,
          claimedBy: 'Mac mini · Claude Code',
          logs: [
            MemoLog(
                id: 1,
                author: 'Mac mini · Claude Code',
                text: '导出成什么格式？\n可选：Markdown / Word',
                createdAt: DateTime(2026, 11, 5, 10)),
          ]);
    });
    final waiting = tester.getTopLeft(find.text('等你决定')).dy;
    final doing = tester.getTopLeft(find.text('进行中')).dy;
    expect(waiting < doing, isTrue);
    expect(find.textContaining('Mac mini · Claude Code 等你决定'), findsOneWidget);

    await tester.tap(find.text('导出会议纪要'));
    await tester.pumpAndSettle();
    expect(find.text('导出成什么格式？\n可选：Markdown / Word'), findsOneWidget);
    expect(find.text('回复它…'), findsOneWidget);
  });

  testWidgets('a new item is added, and ticking it marks it done',
      (tester) async {
    final memos = await show(tester, (_) {});
    expect(find.text('还没有要做的事'), findsOneWidget);

    await tester.enterText(find.byType(TextField), '买电池');
    await tester.tap(find.byTooltip('添加'));
    await tester.pumpAndSettle();
    expect(memos.items.single.text, '买电池');
    expect(find.text('买电池'), findsOneWidget);
    expect(find.text('待办'), findsOneWidget);

    await tester.tap(find.byTooltip('标为完成'));
    await tester.pumpAndSettle();
    expect(memos.items.single.status, MemoStatus.done);
    expect(find.text('已完成'), findsOneWidget);
  });

  testWidgets('an item can be assigned to a computer seen in the memo',
      (tester) async {
    final memos = await show(tester, (m) {
      m.seed('旧的', createdBy: 'Mac mini · Claude Code');
    });
    await tester.enterText(find.byType(TextField), '整理照片');
    await tester.tap(find.byTooltip('指派给'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Mac mini · Claude Code').last);
    await tester.pumpAndSettle();
    expect(find.text('指派给 Mac mini · Claude Code'), findsOneWidget);
    await tester.tap(find.byTooltip('添加'));
    await tester.pumpAndSettle();
    expect(memos.items.last.assignee, 'Mac mini · Claude Code');
  });

  testWidgets('an item opens with what each computer did', (tester) async {
    await show(tester, (m) {
      m.seed('导出会议纪要',
          status: MemoStatus.done,
          claimedBy: 'Mac mini · Claude Code',
          logs: [
            MemoLog(
                id: 1,
                author: 'Mac mini · Claude Code',
                text: '导出到 ~/notes/meetings/',
                createdAt: DateTime(2026, 11, 5, 10)),
          ]);
    });
    await tester.tap(find.text('导出会议纪要'));
    await tester.pumpAndSettle();
    expect(find.text('导出到 ~/notes/meetings/'), findsOneWidget);
    expect(find.textContaining('Mac mini · Claude Code · '), findsOneWidget);
    expect(find.text('标为未完成'), findsOneWidget);
  });

  testWidgets('offline, the last list stays and says why', (tester) async {
    final memos = await show(tester, (m) => m.seed('还在'));
    memos.offline = true;
    await tester.drag(find.text('还在'), const Offset(0, 300));
    await tester.pumpAndSettle();
    expect(find.text('还在'), findsOneWidget);
    expect(find.textContaining('连不上'), findsOneWidget);
  });

  testWidgets('opened from 工作 it is 全部待办, with a way back', (tester) async {
    phoneSized(tester);
    await tester.pumpWidget(MaterialApp(
        home: MemoScreen(store: FakeMemos(), title: '全部待办', showBack: true)));
    await tester.pump();
    expect(find.text('全部待办'), findsOneWidget);
    expect(find.byType(BackButton), findsOneWidget);
  });

  test('meta lines say who is on it and who did it', () {
    final now = DateTime(2026, 11, 5, 12);
    final m = Memo(
      id: 1,
      text: 'x',
      status: MemoStatus.todo,
      assignee: 'Windows · Codex',
      createdBy: 'Mac mini · Claude Code',
      createdAt: DateTime(2026, 11, 5, 9, 30),
      updatedAt: DateTime(2026, 11, 5, 9, 30),
      logCount: 2,
    );
    expect(memoMetaLabel(m, now: now),
        '指派给 Windows · Codex · Mac mini · Claude Code 记 · 今天 09:30 · 2 条记录');

    // Answered, not yet picked up again.
    final answered = Memo.fromJson({
      'id': 2,
      'text': 'y',
      'status': 'doing',
      'claimed_by': 'Mac mini · Claude Code',
      'created_at': '2026-11-05T09:30:00Z',
      'updated_at': '2026-11-05T10:00:00Z',
      'replied': true,
    });
    expect(memoMetaLabel(answered, now: now),
        startsWith('Mac mini · Claude Code 在做 · 你已回复 · '));
    expect(
        Memo.fromJson({
          'id': 3,
          'text': 'z',
          'status': 'waiting',
          'created_at': '2026-11-05T09:30:00Z',
          'updated_at': '2026-11-05T10:00:00Z',
        }).isWaiting,
        isTrue);
  });
}
