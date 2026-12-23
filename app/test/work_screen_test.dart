import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/memo.dart';
import 'package:rwc_app/screens/work_screen.dart';

import 'fake_memo_store.dart';

const mac = 'Mac mini · Claude Code';
const win = 'Windows · Codex';
const winCc = 'Windows · Claude Code';

MemoLog note(int id, String author, String text, [int minute = 0]) => MemoLog(
    id: id,
    author: author,
    text: text,
    createdAt: DateTime(2026, 11, 5, 10, minute));

/// Three computers: Mac mini asks a question, Codex is on photos, the
/// Windows Claude Code finished a fix; and two items nobody took.
FakeMemos office() {
  final now = DateTime.now();
  final memos = FakeMemos()
    ..worker(mac, now.subtract(const Duration(minutes: 2)))
    ..worker(win, now.subtract(const Duration(minutes: 15)))
    ..worker(winCc, now.subtract(const Duration(hours: 1)));
  memos.seed('导出会议纪要', status: MemoStatus.waiting, claimedBy: mac, logs: [
    note(1, mac, '找到 11 月的会议录音，转写都有了', 5),
    note(2, mac, '导出成什么格式？\n可选：Markdown / Word', 12),
  ]);
  memos.seed('整理照片', status: MemoStatus.doing, claimedBy: win, logs: [
    note(3, win, '9 月的已按日期分好，正在处理 10 月'),
  ]);
  memos.seed('修好录音 5 分钟就停', status: MemoStatus.done, claimedBy: winCc, logs: [
    note(4, winCc, '找到原因：分段切换时旧的录音器没等写完就被释放'),
    note(5, memoOwnerAuthor, '先别动上传那部分', 20),
    note(6, winCc, '做完了，上传部分没改', 41),
  ]);
  memos.seed('备份脚本加上失败提醒');
  memos.seed('整理科学比赛资料', assignee: mac);
  return memos;
}

void main() {
  void phoneSized(WidgetTester tester) {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
  }

  Future<void> show(WidgetTester tester, Widget page) async {
    phoneSized(tester);
    // A fresh app each time: nothing (a snack bar) left from the last one.
    await tester.pumpWidget(MaterialApp(key: UniqueKey(), home: page));
    await tester.pump();
    await tester.pump();
  }

  test('a question parses into its text and answers', () {
    final q = MemoQuestion.parse('导出成什么格式？\n可选：Markdown / Word');
    expect(q.text, '导出成什么格式？');
    expect(q.options, ['Markdown', 'Word']);
    expect(MemoQuestion.parse('要继续吗？').options, isEmpty);
  });

  testWidgets('the home screen shows only what waits on you, and leads to it',
      (tester) async {
    final memos = office();
    await show(tester, WorkScreen(store: memos, longPoll: false));
    expect(find.text('工作'), findsOneWidget);
    expect(find.byTooltip('全部待办'), findsNothing);
    expect(find.byTooltip('派新活'), findsNothing);
    expect(find.text(mac), findsNothing);

    await tester.tap(find.text('1 条等你决定'));
    await tester.pumpAndSettle();
    expect(find.text('导出成什么格式？'), findsOneWidget);
    await tester.tap(find.widgetWithText(OutlinedButton, 'Markdown'));
    await tester.pumpAndSettle();
    final m = memos.items.first;
    expect(m.status, MemoStatus.doing);
    expect(m.replied, isTrue);
    expect(m.logs.last.text, 'Markdown');
    expect(find.widgetWithText(OutlinedButton, 'Markdown'), findsNothing);
  });

  testWidgets('with nothing waiting the home screen says nothing about it',
      (tester) async {
    final memos = FakeMemos()..seed('备份脚本加上失败提醒');
    await show(tester, WorkScreen(store: memos, longPoll: false));
    expect(find.textContaining('等你决定'), findsNothing);
  });

  testWidgets('a done item is sent back with why, then looked over',
      (tester) async {
    final memos = office();
    final fix = memos.items[2];
    await show(tester, MemoTaskScreen(store: memos, memoId: fix.id));
    expect(find.text('结果'), findsOneWidget);
    expect(find.text('做完了，上传部分没改'), findsNWidgets(2));
    expect(find.text('记录 · 3 条'), findsOneWidget);

    await tester.tap(find.text('没做好，重开'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).last, '录 10 分钟还是会停');
    await tester.tap(find.text('退回'));
    await tester.pumpAndSettle();
    var m = memos.byId(fix.id);
    expect(m.status, MemoStatus.doing);
    expect(m.claimedBy, winCc);
    expect(m.replied, isTrue);
    expect(m.logs.last.text, '没做好，重开：录 10 分钟还是会停');
    expect(find.text('在做 · 你已回复'), findsOneWidget);
    expect(find.text('验收，收起'), findsNothing);

    // It is done again; looked over, it is put away.
    await memos.setStatus(fix.id, MemoStatus.done);
    await show(tester, MemoTaskScreen(store: memos, memoId: fix.id));
    await tester.tap(find.text('验收，收起'));
    await tester.pumpAndSettle();
    m = memos.byId(fix.id);
    expect(m.isAccepted, isTrue);
    expect(find.textContaining('已验收'), findsWidgets);
  });
}
