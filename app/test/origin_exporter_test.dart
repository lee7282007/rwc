import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/origin_exporter.dart';

import 'fake_export_backend.dart';

const _mb = 1024 * 1024;

AssetEntity _video(String id) =>
    AssetEntity(id: id, typeInt: AssetType.video.index, width: 1, height: 1);
AssetEntity _image(String id) =>
    AssetEntity(id: id, typeInt: AssetType.image.index, width: 1, height: 1);

void main() {
  late Directory dir;
  late FakeExportBackend backend;
  late OriginExporter exporter;

  File fileOf(String name, int length) {
    final f = File('${dir.path}/$name');
    f.writeAsBytesSync(List.filled(length, 7));
    return f;
  }

  setUp(() {
    dir = Directory.systemTemp.createTempSync('origin_exporter_test');
    backend = FakeExportBackend();
    exporter = OriginExporter(backend);
    OriginExporter.resetForTest();
  });
  tearDown(() => dir.deleteSync(recursive: true));

  group('pre-flight', () {
    test('not enough free space: skip at once with no_space, no export',
        () async {
      backend.info = const OriginResourceInfo(
          candidateSizes: [2012560604], freeBytes: 2000 * _mb);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.file, isNull);
      expect(r.issueCode, 'no_space');
      expect(r.bytes, 2012560604);
      expect(r.free, 2000 * _mb);
      expect(backend.loads, isEmpty, reason: 'no 2 × 20 min wasted');
    });

    test('size plus margin fits: exports', () async {
      final size = 100 * _mb;
      // The second candidate size lets a 10-byte stand-in pass the length
      // check; the space check uses the first (the one normally exported).
      backend.info = OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: size + preflightMarginBytes);
      backend.script.add((_) async => fileOf('a.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r.file, isNotNull);
      expect(r.issueCode, isNull);
    });

    test('a large original just under size + margin is refused', () async {
      final size = 100 * _mb;
      backend.info = OriginResourceInfo(
          candidateSizes: [size], freeBytes: size + preflightMarginBytes - 1);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r.issueCode, 'no_space');
    });

    test('background handoff never downloads an iCloud-only original',
        () async {
      backend.local = false;
      backend.info =
          const OriginResourceInfo(candidateSizes: [900], freeBytes: null);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(seconds: 10), foreground: false);

      expect(r.issueCode, 'icloud_download');
      expect(r.detail, contains('pending'));
      expect(r.bytes, 900);
      expect(backend.loads, isEmpty);
    });

    test(
        'foreground downloads an iCloud-only original with progress and no '
        'short timeout', () async {
      backend.local = false;
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((onProgress) async {
        onProgress?.call(0.37);
        await Future<void>.delayed(const Duration(milliseconds: 80));
        onProgress?.call(1.0);
        return fileOf('a.mov', 10);
      });
      final progress = <double>[];
      final r = await exporter.export(_video('v'),
          timeout: const Duration(milliseconds: 10),
          foreground: true,
          onDownloadProgress: progress.add);

      expect(r.file, isNotNull, reason: 'the 10 ms timeout must not apply');
      expect(progress, containsAllInOrder([0.0, 0.37, 1.0]));
      expect(backend.cancelled, isEmpty);
    });

    test('a stalled iCloud download is cancelled and recorded', () async {
      backend.local = false;
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((onProgress) {
        onProgress?.call(0.5);
        return Completer<File?>().future; // never finishes
      });
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20),
          foreground: true,
          downloadStallTimeout: const Duration(milliseconds: 30));

      expect(r.issueCode, 'icloud_download');
      expect(r.detail, contains('50%'));
      expect(backend.cancelled, backend.loads);
    });

    test('photos skip the pre-flight and the length check', () async {
      backend.info = const OriginResourceInfo(candidateSizes: [999]);
      backend.script.add((_) async => fileOf('a.heic', 10));
      final r = await exporter.export(_image('p'),
          timeout: const Duration(minutes: 3), foreground: true);
      expect(r.file, isNotNull);
      expect(backend.infoCalls, 0);
    });

    test('unknown sizes (no native probe) export as before', () async {
      backend.info = null;
      backend.script.add((_) async => fileOf('a.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r.file, isNotNull);
    });
  });

  group('cancel', () {
    test('a timeout cancels the export token and never clears the cache',
        () async {
      final hanging = Completer<File?>();
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((_) => hanging.future);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(milliseconds: 20), foreground: true);

      expect(r.issueCode, 'export_failed');
      expect(r.detail, contains('timed out'));
      expect(backend.cancelled, [backend.loads.single]);
      expect(backend.clearCalls, 0);
      expect(OriginExporter.isRunning('v'), isTrue,
          reason: 'PhotoKit may still be writing the copy');

      hanging.complete(null);
      await Future<void>.delayed(Duration.zero);
      expect(OriginExporter.isRunning('v'), isFalse);
    });

    test('a second export of the same asset joins the running one', () async {
      final hanging = Completer<File?>();
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((_) => hanging.future);
      await exporter.export(_video('v'),
          timeout: const Duration(milliseconds: 20), foreground: true);

      final second = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      await Future<void>.delayed(const Duration(milliseconds: 20));
      hanging.complete(fileOf('a.mov', 10));
      final r = await second;

      expect(backend.loads.length, 1, reason: 'no doubled export');
      expect(r.file, isNotNull);
    });

    test('stopping the run cancels the export without recording an issue',
        () async {
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((_) => Completer<File?>().future);
      final stop = Completer<void>();
      final pending = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20),
          foreground: true,
          stopped: stop.future);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      stop.complete();
      final r = await pending;

      expect(r.file, isNull);
      expect(r.issueCode, isNull);
      expect(backend.cancelled, [backend.loads.single]);
    });

    test('stopping an iCloud download records where it got to', () async {
      backend.local = false;
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((onProgress) {
        onProgress?.call(0.25);
        return Completer<File?>().future;
      });
      final stop = Completer<void>();
      final pending = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20),
          foreground: true,
          stopped: stop.future);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      stop.complete();
      final r = await pending;

      expect(r.issueCode, 'icloud_download');
      expect(r.detail, contains('25%'));
    });

    test(
        'a stale path re-exports once; the cache is cleared only when no '
        'other export runs', () async {
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script
        ..add((_) async => File('${dir.path}/gone.mov'))
        ..add((_) async => fileOf('a.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r.file, isNotNull);
      expect(backend.clearCalls, 1);

      // Now with another asset's export still running.
      final other = FakeExportBackend()
        ..info = const OriginResourceInfo(candidateSizes: [10])
        ..script.add((_) => Completer<File?>().future);
      await OriginExporter(other).export(_video('busy'),
          timeout: const Duration(milliseconds: 10), foreground: true);
      expect(OriginExporter.isRunning('busy'), isTrue);

      backend.script
        ..clear()
        ..add((_) async => File('${dir.path}/gone2.mov'))
        ..add((_) async => fileOf('b.mov', 10));
      backend.loads.clear();
      final r2 = await exporter.export(_video('v2'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r2.file, isNotNull);
      expect(backend.clearCalls, 1, reason: 'busy export still writing');
    });
  });

  group('the app\'s own copy of the asset', () {
    // The investigation's video on its nearly-full phone: 2 GB, ~3 GB free.
    const size = 2000 * _mb;

    test(
        'below the margin while the same asset is exporting: a new run joins '
        'the export and gets the file', () async {
      final writing = Completer<File?>();
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 3000 * _mb);
      backend.script.add((_) => writing.future);
      final stop = Completer<void>();
      final first = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20),
          foreground: true,
          stopped: stop.future);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      stop.complete(); // the lock: the handoff stops the foreground run
      expect((await first).issueCode, isNull);
      expect(OriginExporter.isRunning('v'), isTrue,
          reason: 'PhotoKit keeps writing the copy');

      // The running copy now holds ~1 GB of what was free.
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 2000 * _mb);
      final second = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      writing.complete(fileOf('a.mov', 10));
      final r = await second;

      expect(r.issueCode, isNull, reason: 'not no_space: it joins');
      expect(r.file, isNotNull);
      expect(backend.loads.length, 1, reason: 'joined, not started again');
    });

    test('the background handoff joins a running export below the margin too',
        () async {
      final writing = Completer<File?>();
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 2000 * _mb);
      // The foreground run's export, still being written after the lock.
      unawaited(
          OriginExporter.track('v', PMCancelToken(), () => writing.future));
      final pending = exporter.export(_video('v'),
          timeout: const Duration(seconds: 10), foreground: false);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      writing.complete(fileOf('a.mov', 10));
      final r = await pending;

      expect(r.issueCode, isNull);
      expect(r.file, isNotNull);
      expect(backend.loads, isEmpty, reason: 'nothing new started');
    });

    test('a complete leftover copy is reused, not refused for space', () async {
      final copy = fileOf('v_1.0_o_IMG_0001.MOV', 10);
      backend.info = OriginResourceInfo(
        candidateSizes: const [size, 10],
        freeBytes: 1000 * _mb,
        leftovers: [OriginLeftover(copy.path, size)],
      );
      // photo_manager hands the finished copy back as a cache hit.
      backend.script.add((_) async => copy);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.issueCode, isNull);
      expect(r.file?.path, copy.path);
      expect(backend.discarded, isEmpty);
    });

    test(
        'a half-written leftover copy is deleted and the space probed again '
        'before refusing', () async {
      final partial = fileOf('v_1.0_o_IMG_0001.MOV', 4);
      backend.infoQueue
        ..add(OriginResourceInfo(
          candidateSizes: const [size, 10],
          freeBytes: 2000 * _mb,
          leftovers: [OriginLeftover(partial.path, 1000 * _mb)],
        ))
        ..add(const OriginResourceInfo(
            candidateSizes: [size, 10], freeBytes: 3000 * _mb));
      backend.script.add((_) async => fileOf('fresh.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.issueCode, isNull, reason: 'the app held the missing space');
      expect(r.file?.path, endsWith('fresh.mov'));
      expect(backend.discarded, [partial.path]);
      expect(partial.existsSync(), isFalse);
      expect(backend.loads.length, 1);
    });

    test('still short once the leftovers are gone: no_space, probed once more',
        () async {
      final partial = fileOf('v_1.0_o_IMG_0001.MOV', 4);
      backend.infoQueue
        ..add(OriginResourceInfo(
          candidateSizes: const [size],
          freeBytes: 1000 * _mb,
          leftovers: [OriginLeftover(partial.path, 300 * _mb)],
        ))
        ..add(const OriginResourceInfo(
            candidateSizes: [size], freeBytes: 1300 * _mb));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.issueCode, 'no_space');
      expect(r.free, 1300 * _mb, reason: 'what is really free now');
      expect(backend.discarded, [partial.path]);
      expect(backend.infoCalls, 2);
      expect(backend.loads, isEmpty);
    });

    test(
        'a leftover copy that was not reused is dropped when the export runs '
        'out of space', () async {
      // Same size as the original but under an older name (photo_manager
      // keys copies by modification date), so the export writes a new one.
      final stale = fileOf('v_0.5_o_IMG_0001.MOV', 10);
      backend.info = OriginResourceInfo(
        candidateSizes: const [size, 10],
        freeBytes: 1000 * _mb,
        leftovers: [OriginLeftover(stale.path, size)],
      );
      backend.script.add((_) async => throw PlatformException(
          code: 'NSCocoaErrorDomain (640)', message: 'disk full'));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.issueCode, 'no_space');
      expect(backend.discarded, [stale.path],
          reason: 'or every later run fails the same way');
    });

    test(
        'the background handoff exports a large local original that fits, '
        'as it did before the pre-flight', () async {
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 10000 * _mb);
      backend.script.add((_) async => fileOf('a.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(seconds: 10), foreground: false);

      expect(r.file, isNotNull, reason: 'handed to the background uploader');
      expect(backend.loads.length, 1);
    });

    test(
        'a large export the handoff cannot finish in its time box records '
        'nothing and is left for the foreground run to join', () async {
      final writing = Completer<File?>();
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 10000 * _mb);
      backend.script.add((_) => writing.future);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(milliseconds: 20), foreground: false);

      expect(r.file, isNull);
      expect(r.issueCode, isNull,
          reason: 'the handoff\'s few seconds are not the asset\'s failure');
      expect(backend.loads.length, 1, reason: 'the copy was started');
      expect(OriginExporter.isRunning('v'), isTrue);

      final next = exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      await Future<void>.delayed(const Duration(milliseconds: 10));
      writing.complete(fileOf('a.mov', 10));
      expect((await next).file, isNotNull);
      expect(backend.loads.length, 1, reason: 'the next run joined it');
    });

    test(
        'the handoff that joins the foreground\'s still-running large export '
        'records nothing when its time box ends', () async {
      backend.info = const OriginResourceInfo(
          candidateSizes: [size, 10], freeBytes: 10000 * _mb);
      // The export the foreground run was on when the phone locked.
      unawaited(OriginExporter.track(
          'v', PMCancelToken(), () => Completer<File?>().future));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(milliseconds: 20), foreground: false);

      expect(r.file, isNull);
      expect(r.issueCode, isNull, reason: 'no 「导出原件超时」 on every lock');
      expect(backend.loads, isEmpty, reason: 'joined, not started again');
      expect(OriginExporter.isRunning('v'), isTrue);
    });

    test('a photo the handoff cannot export in its time box records nothing',
        () async {
      backend.script.add((_) => Completer<File?>().future);
      final r = await exporter.export(_image('p'),
          timeout: const Duration(milliseconds: 20), foreground: false);

      expect(r.file, isNull);
      expect(r.issueCode, isNull);
    });

    test('the handoff still takes a large original whose copy is ready',
        () async {
      final copy = fileOf('v_1.0_o_IMG_0001.MOV', 10);
      backend.info = OriginResourceInfo(
        candidateSizes: const [size, 10],
        freeBytes: 10000 * _mb,
        leftovers: [OriginLeftover(copy.path, size)],
      );
      backend.script.add((_) async => copy);
      final r = await exporter.export(_video('v'),
          timeout: const Duration(seconds: 10), foreground: false);

      expect(r.file?.path, copy.path);
    });

    test('the handoff still exports a small video', () async {
      backend.info = const OriginResourceInfo(
          candidateSizes: [10], freeBytes: 10000 * _mb);
      backend.script.add((_) async => fileOf('small.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(seconds: 10), foreground: false);

      expect(r.file, isNotNull);
    });
  });

  group('length check', () {
    test('a truncated cached export is discarded and exported again', () async {
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script
        ..add((_) async => fileOf('cached.mov', 4))
        ..add((_) async => fileOf('fresh.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.file!.path, endsWith('fresh.mov'));
      expect(backend.discarded.single, endsWith('cached.mov'));
      expect(backend.loads.length, 2);
    });

    test('truncated twice: truncated_export, never returned for upload',
        () async {
      backend.info = const OriginResourceInfo(candidateSizes: [10]);
      backend.script.add((_) async => fileOf('short.mov', 4));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);

      expect(r.file, isNull);
      expect(r.issueCode, 'truncated_export');
      expect(r.bytes, 10);
      expect(r.detail, contains('4'));
      expect(backend.loads.length, 2);
    });

    test('any candidate resource size is accepted', () async {
      // An edited video: photo_manager may fall back from the rendered
      // full-size resource to the original one.
      backend.info = const OriginResourceInfo(candidateSizes: [20, 10]);
      backend.script.add((_) async => fileOf('orig.mov', 10));
      final r = await exporter.export(_video('v'),
          timeout: const Duration(minutes: 20), foreground: true);
      expect(r.file, isNotNull);
    });
  });

  test('export errors are mapped to ledger codes', () async {
    backend.info = const OriginResourceInfo(candidateSizes: [10]);
    backend.script.add((_) async => throw PlatformException(
        code: 'NSCocoaErrorDomain (640)', message: 'disk full'));
    final r = await exporter.export(_video('v'),
        timeout: const Duration(minutes: 20), foreground: true);
    expect(r.issueCode, 'no_space');
    expect(r.detail, contains('640'));
  });

  test('a failed iCloud download is icloud_unavailable', () async {
    backend.local = false;
    backend.info = const OriginResourceInfo(candidateSizes: [10]);
    backend.script.add((_) async => throw PlatformException(
        code: 'PHPhotosErrorDomain (-1)', message: 'Failed to export'));
    final r = await exporter.export(_video('v'),
        timeout: const Duration(minutes: 20), foreground: true);
    expect(r.issueCode, 'icloud_unavailable');
  });

  test('OriginResourceInfo.fromMap reads the native probe', () {
    final info = OriginResourceInfo.fromMap({
      'found': true,
      'freeBytes': 3000000000,
      'candidateSizes': [2012560604, 100],
    })!;
    expect(info.freeBytes, 3000000000);
    expect(info.candidateSizes, [2012560604, 100]);
    expect(info.expectedSize, 2012560604);
    expect(OriginResourceInfo.fromMap(null), isNull);
    expect(
        OriginResourceInfo.fromMap({'found': false, 'freeBytes': 5})!
            .candidateSizes,
        isEmpty);
  });

  test('OriginResourceInfo.fromMap reads the app\'s leftover copies', () {
    final info = OriginResourceInfo.fromMap({
      'found': true,
      'freeBytes': 1000,
      'candidateSizes': [2012560604, 100],
      'leftovers': [
        {'path': '/x/tmp/.video/a_1_o_IMG.MOV', 'size': 1006280302},
        {'path': '/x/tmp/.video/a_2_o_IMG.MOV', 'size': 2012560604},
        {'path': 7, 'size': 1},
        'junk',
      ],
    })!;
    expect(info.leftovers.map((l) => l.path), [
      '/x/tmp/.video/a_1_o_IMG.MOV',
      '/x/tmp/.video/a_2_o_IMG.MOV',
    ]);
    expect(info.leftoverBytes, 1006280302 + 2012560604);
    expect(info.hasCompleteCopy, isTrue);

    final partialOnly = OriginResourceInfo.fromMap({
      'candidateSizes': [2012560604],
      'leftovers': [
        {'path': '/x/tmp/.video/a_1_o_IMG.MOV', 'size': 1006280302},
      ],
    })!;
    expect(partialOnly.hasCompleteCopy, isFalse);
    expect(OriginResourceInfo.fromMap({})!.leftovers, isEmpty);
  });
}
