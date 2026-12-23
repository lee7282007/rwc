import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/app_logger.dart';

void main() {
  late Directory dir;

  setUp(() async {
    dir = await Directory.systemTemp.createTemp('app_logger_test');
  });

  tearDown(() async {
    await dir.delete(recursive: true);
  });

  test('log() records a formatted, timestamped entry', () async {
    final logger = AppLogger();
    await logger.init(directory: dir);

    logger.log('backup', 'asset start id=abc');
    await logger.flush();

    expect(logger.entries, hasLength(1));
    expect(logger.entries.single, contains('[backup]'));
    expect(logger.entries.single, contains('asset start id=abc'));
    // Starts with a "YYYY-MM-DD HH:MM:SS" timestamp.
    expect(
      RegExp(r'^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}').hasMatch(
        logger.entries.single,
      ),
      isTrue,
    );

    final text = await logger.dump();
    expect(text, contains('asset start id=abc'));
  });

  test('logs persist across logger instances (app restarts)', () async {
    final first = AppLogger();
    await first.init(directory: dir);
    first.log('crash', 'about to die');
    await first.flush();

    final second = AppLogger();
    await second.init(directory: dir);

    // Visible both in the on-screen tail and in the full dump.
    expect(second.entries.join('\n'), contains('about to die'));
    expect(await second.dump(), contains('about to die'));
  });

  test('rotates the file but keeps previous content in dump', () async {
    final logger = AppLogger();
    await logger.init(directory: dir, maxFileBytes: 200);

    logger.log('t', 'first-marker');
    for (var i = 0; i < 20; i++) {
      logger.log('t', 'filler line number $i padding padding padding');
    }
    logger.log('t', 'last-marker');
    await logger.flush();

    final text = await logger.dump();
    expect(text, contains('last-marker'));
    // Older rotated content is still available (single rotation of history).
    expect(text, contains('filler line number 19'));
  });

  test('clear() removes everything', () async {
    final logger = AppLogger();
    await logger.init(directory: dir);
    logger.log('t', 'something');
    await logger.flush();

    await logger.clear();

    expect(logger.entries, isEmpty);
    expect(await logger.dump(), isNot(contains('something')));
  });
}
