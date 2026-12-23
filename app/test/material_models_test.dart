import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/materials/material_models.dart';

void main() {
  test('folders become a tree with counts from below', () {
    final root = materialTree(const [
      MaterialFolder('', 1, 2),
      MaterialFolder('惯导/参考视频/国内', 3),
      MaterialFolder('惯导', 0, 1),
      MaterialFolder('A', 5),
    ]);
    expect((root.total, root.totalSkipped), (9, 3));
    expect(root.children.map((n) => n.name), ['A', '惯导']);
    final guandao = root.children.last;
    expect((guandao.own, guandao.total, guandao.totalSkipped), (0, 3, 1));
    // 参考视频 was not named by the node.
    expect(guandao.children.single.path, '惯导/参考视频');
    expect(guandao.children.single.children.single.total, 3);
  });

  test('a folder is not within one whose name only starts the same', () {
    expect(materialWithin('惯导/录屏', '惯导'), isTrue);
    expect(materialWithin('惯导2', '惯导'), isFalse);
    expect(materialWithin('惯导', ''), isTrue);
  });

  test('only what rwc put in the trash can come back', () {
    const mine = MaterialItem(
        id: 1, folder: '', name: 'a', relPath: '.material-trash/1-a');
    const gone =
        MaterialItem(id: 2, folder: '', name: 'b', relPath: 'materials/b');
    expect((mine.restorable, gone.restorable), (true, false));
  });

  test('lengths', () {
    expect(formatMediaLength(65000), '1:05');
    expect(formatMediaLength(3723000), '1:02:03');
  });
}
