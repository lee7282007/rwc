import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/document_index.dart';
import 'package:rwc_app/services/document_protector.dart';

AssetEntity _photo(String id, {int taken = 0}) => AssetEntity(
    id: id, typeInt: 1, width: 10, height: 10, createDateSecond: taken);

AssetEntity _video(String id) =>
    AssetEntity(id: id, typeInt: 2, width: 10, height: 10);

void main() {
  late Directory dir;
  setUp(() async {
    dir = await Directory.systemTemp.createTemp('docidx');
  });
  tearDown(() => dir.delete(recursive: true));

  File store() => File('${dir.path}/document_index.json');

  test('photos with document text are protected, the rest are not', () async {
    final texts = {
      'card': '居民身份证\n11010519491231002X',
      'cat': 'a cat on a sofa',
    };
    final index =
        DocumentIndex(textOf: (a) async => texts[a.id], store: store());
    await index.update([_photo('card'), _photo('cat')]);

    expect(index.isProtected('card'), isTrue);
    expect(index.kindOf('card'), DocumentKind.idCard);
    expect(index.isProtected('cat'), isFalse);
    expect(index.protectedIds, {'card'});
    expect(index.scannedCount, 2);
  });

  test('verdicts survive a restart without rescanning', () async {
    var reads = 0;
    Future<String?> textOf(AssetEntity a) async {
      reads++;
      return '护照';
    }

    final first = DocumentIndex(textOf: textOf, store: store());
    await first.update([_photo('p')]);
    expect(reads, 1);

    final second = DocumentIndex(textOf: textOf, store: store());
    await second.load();
    expect(second.isProtected('p'), isTrue);
    await second.update([_photo('p')]);
    expect(reads, 1, reason: 'already known — nothing to read');
  });

  test('a photo that cannot be read yet is left for next time', () async {
    var available = false;
    final index = DocumentIndex(
        textOf: (a) async => available ? '护照' : null, store: store());
    await index.update([_photo('p')]);
    expect(index.scannedCount, 0);
    expect(index.isProtected('p'), isFalse);

    available = true;
    await index.update([_photo('p')]);
    expect(index.isProtected('p'), isTrue);
  });

  test('videos are skipped', () async {
    var reads = 0;
    final index = DocumentIndex(
        textOf: (a) async {
          reads++;
          return '身份证';
        },
        store: store());
    await index.update([_video('v')]);
    expect(reads, 0);
    expect(index.isProtected('v'), isFalse);
  });

  test('newest photos are read first', () async {
    final order = <String>[];
    final index = DocumentIndex(
        textOf: (a) async {
          order.add(a.id);
          return '';
        },
        store: store());
    await index.update([
      _photo('old', taken: 100),
      _photo('new', taken: 300),
      _photo('mid', taken: 200)
    ]);
    expect(order, ['new', 'mid', 'old']);
  });

  test('photos deleted from the phone drop out of the index', () async {
    final index = DocumentIndex(textOf: (a) async => '护照', store: store());
    await index.update([_photo('a'), _photo('b')]);
    await index.update([_photo('a')]);
    expect(index.protectedIds, {'a'});
  });

  test('pausing stops the pass; the next update finishes it', () async {
    final index = DocumentIndex(textOf: (a) async => '', store: store());
    index.paused = true;
    await index.update([_photo('a'), _photo('b')]);
    expect(index.scannedCount, 0);

    index.paused = false;
    await index.update([_photo('a'), _photo('b')]);
    expect(index.scannedCount, 2);
  });

  test('a corrupt store is treated as empty', () async {
    await store().writeAsString('not json');
    final index = DocumentIndex(textOf: (a) async => '护照', store: store());
    await index.load();
    expect(index.scannedCount, 0);
    await index.update([_photo('p')]);
    expect(jsonDecode(await store().readAsString())['verdicts'],
        {'p': 'passport'});
  });
}
