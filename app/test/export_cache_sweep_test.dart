import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_service.dart';

void main() {
  late Directory root;

  setUp(() async {
    root = await Directory.systemTemp.createTemp('sweep_test');
  });

  tearDown(() async {
    await root.delete(recursive: true);
  });

  Future<File> makeFile(String sub, String name, DateTime mtime) async {
    final dir = Directory('${root.path}/$sub');
    await dir.create(recursive: true);
    final f = File('${dir.path}/$name');
    await f.writeAsBytes(List.filled(16, 1));
    await f.setLastModified(mtime);
    return f;
  }

  test('deletes stale export files, keeps fresh ones', () async {
    final now = DateTime.now();
    final stale = await makeFile(
        '.video', 'old.MOV', now.subtract(const Duration(hours: 72)));
    final fresh = await makeFile(
        '.video', 'new.MOV', now.subtract(const Duration(hours: 1)));
    final staleImg = await makeFile(
        '.image', 'old.HEIC', now.subtract(const Duration(hours: 72)));

    final deleted = await sweepStaleExportCache(root: root);

    expect(deleted, 2);
    expect(await stale.exists(), isFalse);
    expect(await staleImg.exists(), isFalse);
    expect(await fresh.exists(), isTrue);
  });

  test('missing cache directories are fine', () async {
    expect(await sweepStaleExportCache(root: root), 0);
  });
}
