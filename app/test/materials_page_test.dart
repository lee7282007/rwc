import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/materials_page.dart';
import 'package:rwc_app/desktop/widgets/material_viewer.dart';
import 'package:rwc_app/documents/document_models.dart';
import 'package:rwc_app/materials/material_models.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/theme/pb_theme.dart';

/// A node with [items], answering as the real one does.
class FakeMaterials extends ApiService {
  FakeMaterials(this.items) : super('http://127.0.0.1:1');

  List<MaterialItem> items;
  List<MaterialItem> trash = [];
  final List<String> calls = [];
  int scansLeft = 0;
  DocsException? refuse;

  @override
  Future<({List<MaterialItem> items, String root})> listMaterials({
    String folder = '',
    bool recursive = true,
    String kind = '',
    String query = '',
    bool trash = false,
    int limit = 200,
    int offset = 0,
  }) async {
    if (refuse case final no?) throw no;
    calls.add('list $folder $recursive $kind $query $trash $offset');
    final all = [
      for (final m in trash ? this.trash : items)
        if ((folder.isEmpty ||
                (recursive
                    ? materialWithin(m.folder, folder)
                    : m.folder == folder)) &&
            (kind.isEmpty || m.kind == kind) &&
            m.name.contains(query))
          m
    ];
    return (items: all.skip(offset).take(limit).toList(), root: '/nowhere');
  }

  @override
  Future<({List<MaterialFolder> folders, bool scanning})>
      materialFolders() async {
    final counts = <String, int>{};
    for (final m in items) {
      counts[m.folder] = (counts[m.folder] ?? 0) + 1;
    }
    return (
      folders: [
        for (final e in counts.entries)
          MaterialFolder(e.key, e.value, e.key == '惯导' ? 2 : 0)
      ],
      scanning: scansLeft-- > 0,
    );
  }

  @override
  Future<({MaterialItem item, String path})> material(int id) async {
    calls.add('get $id');
    return (item: items.firstWhere((m) => m.id == id), path: '');
  }

  @override
  Future<void> rescanMaterials() async => calls.add('rescan');

  @override
  Future<MaterialItem> moveMaterial(int id,
      {String? folder, String? name}) async {
    calls.add('move $id $folder $name');
    final now = _item(id, folder!, name!);
    items = [
      for (final m in items)
        if (m.id == id) now else m
    ];
    return now;
  }

  @override
  Future<void> deleteMaterial(int id) async {
    calls.add('delete $id');
    items = [
      for (final m in items)
        if (m.id != id) m
    ];
  }

  @override
  Future<MaterialItem> undeleteMaterial(int id) async {
    calls.add('undelete $id');
    final back = trash.firstWhere((m) => m.id == id);
    trash = [];
    return back;
  }

  @override
  Future<void> moveMaterialFolder(String from, String to) async =>
      calls.add('folder $from > $to');

  @override
  Future<void> makeMaterialFolder(String folder) async =>
      calls.add('mkdir $folder');

  @override
  Future<int?> materialPlayPercent(int id) async {
    calls.add('play $id');
    throw const DocsException('转换失败：坏文件', 500);
  }
}

MaterialItem _item(int id, String folder, String name,
        {String kind = materialImage, String thumb = 'none'}) =>
    MaterialItem(
        id: id, folder: folder, name: name, kind: kind, thumbStatus: thumb);

List<MaterialItem> _some() => [
      _item(1, '惯导', 'a.png'),
      _item(2, '惯导/录屏', 'b.webm', kind: materialVideo),
      _item(3, '别的', 'c.mp3', kind: materialAudio),
    ];

Future<void> _show(WidgetTester t, FakeMaterials api) async {
  t.view.physicalSize = const Size(1200, 800);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(MaterialApp(
    theme: pbDesktopTheme(),
    home: Scaffold(body: MaterialsDesktopPage(api: api)),
  ));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('a folder shows what is in and below it', (t) async {
    final api = FakeMaterials(_some());
    await _show(t, api);
    expect(find.text('全部素材 · 3 个'), findsOneWidget);
    expect(find.text('录屏'), findsNothing); // folded in

    await t.tap(find.text('惯导'));
    await t.pumpAndSettle();
    expect(find.text('惯导 · 2 个'), findsOneWidget);
    expect(find.text('录屏'), findsOneWidget);
    expect(find.text('这个文件夹里有 2 个文件不是素材，没有显示'), findsOneWidget);
    expect(find.text('c.mp3'), findsNothing);

    await t.tap(find.text('含子文件夹'));
    await t.pumpAndSettle();
    expect(find.text('b.webm'), findsNothing);

    await t.tap(find.text('音频'));
    await t.pumpAndSettle();
    expect(find.text('没有找到'), findsOneWidget);
  });

  testWidgets('scrolling reads on', (t) async {
    final api =
        FakeMaterials([for (var i = 0; i < 450; i++) _item(i + 1, 'x', '$i')]);
    await _show(t, api);
    expect(api.calls.where((c) => c.startsWith('list')), hasLength(1));
    for (var i = 0; i < 40; i++) {
      await t.drag(find.byType(GridView), const Offset(0, -700));
      await t.pump();
    }
    await t.pumpAndSettle();
    expect(
        api.calls
            .where((c) => c.startsWith('list'))
            .map((c) => c.split(' ').last),
        ['0', '200', '400']);
    expect(find.text('449'), findsOneWidget);
  });

  testWidgets('a cover still being made is put in once it is there', (t) async {
    final api = FakeMaterials([_item(1, 'x', 'a.webm', thumb: 'pending')]);
    await _show(t, api);
    await t.pump(const Duration(seconds: 2));
    expect(api.calls.where((c) => c == 'get 1'), hasLength(1));
    api.items = [_item(1, 'x', 'a.webm', thumb: 'ready')];
    await t.pump(const Duration(seconds: 3)); // it waits twice as long now
    expect(api.calls.where((c) => c == 'get 1'), hasLength(1));
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(api.calls.where((c) => c == 'get 1'), hasLength(2));
    expect(find.byType(Image), findsOneWidget);
    await t.pump(const Duration(minutes: 1));
    expect(api.calls.where((c) => c == 'get 1'), hasLength(2));
  });

  testWidgets('refresh waits for the node to finish looking', (t) async {
    final api = FakeMaterials(_some());
    await _show(t, api);
    api.scansLeft = 2;
    await t.tap(find.byTooltip('刷新'));
    await t.pump();
    expect(find.byTooltip('正在看磁盘上的文件夹'), findsOneWidget);
    api.items = [...api.items, _item(9, '新的', 'z.png')];
    await t.pump(const Duration(milliseconds: 600));
    await t.pump(const Duration(milliseconds: 600));
    expect(find.text('z.png'), findsNothing);
    await t.pump(const Duration(milliseconds: 600));
    await t.pumpAndSettle();
    expect(find.text('z.png'), findsOneWidget);
    expect(find.byTooltip('刷新'), findsOneWidget);
  });

  testWidgets('right click: move out of the folder shown, then delete',
      (t) async {
    final api = FakeMaterials(_some());
    await _show(t, api);
    await t.tap(find.text('惯导'));
    await t.pumpAndSettle();
    await t.tap(find.text('a.png'), buttons: kSecondaryButton);
    await t.pumpAndSettle();
    await t.tap(find.text('改名或移动…'));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const ValueKey('material-folder')), '别的');
    await t.enterText(find.byKey(const ValueKey('material-name')), 'a2.png');
    await t.tap(find.text('保存'));
    await t.pumpAndSettle();
    expect(api.calls, contains('move 1 别的 a2.png'));
    expect(find.text('a2.png'), findsNothing);
    expect(find.text('惯导 · 1 个'), findsOneWidget);

    await t.tap(find.text('b.webm'), buttons: kSecondaryButton);
    await t.pumpAndSettle();
    await t.tap(find.text('删除…'));
    await t.pumpAndSettle();
    expect(api.calls, isNot(contains('delete 2'))); // asks first
    await t.tap(find.widgetWithText(FilledButton, '删除'));
    await t.pumpAndSettle();
    expect(api.calls, contains('delete 2'));
    expect(find.text('b.webm'), findsNothing);
  });

  testWidgets('folders: a new one inside, and a rename follows', (t) async {
    final api = FakeMaterials(_some());
    await _show(t, api);
    await t.tap(find.text('惯导'));
    await t.pumpAndSettle();
    await t.tap(find.text('新建文件夹'));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const ValueKey('material-name')), '宣传片');
    await t.tap(find.text('保存'));
    await t.pumpAndSettle();
    expect(api.calls, contains('mkdir 惯导/宣传片'));

    await t.tap(find.text('录屏'), buttons: kSecondaryButton);
    await t.pumpAndSettle();
    await t.tap(find.text('改名或移动…'));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const ValueKey('material-name')), '软件录屏');
    await t.tap(find.text('保存'));
    await t.pumpAndSettle();
    expect(api.calls, contains('folder 惯导/录屏 > 惯导/软件录屏'));
  });

  testWidgets('the trash puts back only what it has', (t) async {
    final api = FakeMaterials(_some())
      ..trash = [
        MaterialItem(
            id: 5,
            folder: '惯导',
            name: 'old.png',
            thumbStatus: 'none',
            relPath: '.material-trash/5-old.png',
            deletedAt: DateTime(2026)),
        MaterialItem(
            id: 6,
            folder: '',
            name: 'gone.png',
            thumbStatus: 'none',
            deletedAt: DateTime(2026)),
      ];
    await _show(t, api);
    await t.tap(find.text('回收站'));
    await t.pumpAndSettle();
    expect(find.text('已不在磁盘'), findsOneWidget);
    await t.tap(find.text('恢复'));
    await t.pumpAndSettle();
    expect(api.calls, contains('undelete 5'));
    expect(find.text('old.png'), findsNothing);
  });

  testWidgets('says what the node said when it cannot read', (t) async {
    final api = FakeMaterials(_some())
      ..refuse = const DocsException('数据盘现在读不到', 503);
    await _show(t, api);
    expect(find.text('数据盘现在读不到'), findsOneWidget);
    api.refuse = null;
    await t.tap(find.text('重试'));
    await t.pumpAndSettle();
    expect(find.text('a.png'), findsOneWidget);
  });

  testWidgets('the viewer goes on with the keys and says why it will not play',
      (t) async {
    final api = FakeMaterials(_some());
    await _show(t, api);
    await t.tap(find.text('b.webm'));
    await t.pumpAndSettle();
    expect(find.text('2 / 3'), findsOneWidget);
    expect(api.calls, isNot(contains('play 2'))); // nothing until asked
    await t.tap(find.byIcon(Icons.play_arrow_rounded).last);
    await t.pumpAndSettle();
    expect(find.text('转换失败：坏文件'), findsOneWidget);
    expect(find.text('用默认程序打开'), findsOneWidget);
    await t.sendKeyEvent(LogicalKeyboardKey.arrowRight);
    await t.pumpAndSettle();
    expect(find.text('3 / 3'), findsOneWidget);
    await t.sendKeyEvent(LogicalKeyboardKey.escape);
    await t.pumpAndSettle();
    expect(find.byType(MaterialViewer), findsNothing);
  });

  // The window goes down to 900 and opens at 1200, the sidebar taking 240.
  for (final width in [660.0, 930.0, 960.0]) {
    testWidgets('nothing runs over at $width wide', (t) async {
      final api = FakeMaterials(_some());
      await _show(t, api);
      t.view.physicalSize = Size(width, 600);
      await t.pumpAndSettle();
      await t.tap(find.text('惯导'));
      await t.pumpAndSettle();
      expect(t.takeException(), isNull);
      expect(find.byTooltip('刷新').hitTestable(), findsOneWidget);
    });
  }
}
