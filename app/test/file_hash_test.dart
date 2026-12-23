import 'dart:io';
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/file_hash.dart';

void main() {
  late Directory dir;
  setUp(() => dir = Directory.systemTemp.createTempSync('file_hash'));
  tearDown(() => dir.deleteSync(recursive: true));

  test('matches a known digest', () async {
    final f = File('${dir.path}/hello.txt')..writeAsStringSync('hello');
    expect(await sha256OfFile(f.path),
        '2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824');
  });

  // Videos are read in many chunks; the streamed digest must equal the digest
  // of the whole file, or the node would refuse every large upload as corrupt.
  test('a multi-megabyte file hashes the same as reading it whole', () async {
    final bytes =
        List<int>.generate(5 * 1024 * 1024 + 17, (i) => Random(i).nextInt(256));
    final f = File('${dir.path}/big.bin')..writeAsBytesSync(bytes);
    expect(await sha256OfFile(f.path), sha256.convert(bytes).toString());
  });

  test('a missing file is an error, not a digest of nothing', () async {
    expect(
        sha256OfFile('${dir.path}/nope'), throwsA(isA<FileSystemException>()));
  });
}
