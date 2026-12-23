import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/thumb_cache.dart';

/// Builds a response in the node's wire format, so the decoder is tested
/// against bytes rather than against itself.
Uint8List encodeBatch(Map<String, List<int>?> entries) {
  final out = <int>[];
  out.addAll(utf8.encode(thumbBatchMagic));
  out.add(thumbBatchVersion);
  entries.forEach((id, data) {
    final idBytes = utf8.encode(id);
    out.add((idBytes.length >> 8) & 0xFF);
    out.add(idBytes.length & 0xFF);
    out.addAll(idBytes);
    final len = data?.length ?? 0;
    out.add((len >> 24) & 0xFF);
    out.add((len >> 16) & 0xFF);
    out.add((len >> 8) & 0xFF);
    out.add(len & 0xFF);
    if (data != null) out.addAll(data);
  });
  return Uint8List.fromList(out);
}

void main() {
  group('decodeThumbBatch', () {
    test('reads back every entry, including a Live Photo id', () {
      final body = encodeBatch({
        'a-1': [1, 2, 3],
        'b-2#live': [9],
      });

      final got = decodeThumbBatch(body);

      expect(got.keys, ['a-1', 'b-2#live']);
      expect(got['a-1'], [1, 2, 3]);
      expect(got['b-2#live'], [9]);
    });

    test('an empty entry means the node has no thumbnail, not a gap', () {
      final got = decodeThumbBatch(encodeBatch({'gone': null}));

      expect(got.containsKey('gone'), isTrue);
      expect(got['gone'], isNull);
    });

    test('rejects a body that is not a batch', () {
      expect(() => decodeThumbBatch(Uint8List.fromList(utf8.encode('<html>'))),
          throwsFormatException);
    });

    test('rejects a truncated body rather than returning half a thumbnail', () {
      final full = encodeBatch({
        'a': [1, 2, 3, 4, 5, 6, 7, 8]
      });
      expect(() => decodeThumbBatch(full.sublist(0, full.length - 3)),
          throwsFormatException);
    });
  });

  group('RemoteThumbCache', () {
    test('collects concurrent requests into a single batch', () async {
      final batches = <List<String>>[];
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        batches.add(ids);
        return {
          for (final id in ids) id: Uint8List.fromList([id.length])
        };
      });

      final results = await Future.wait([
        cache.get('one'),
        cache.get('two'),
        cache.get('three'),
      ]);

      expect(batches.length, 1,
          reason: 'each extra round-trip costs ~0.5s over the relay');
      expect(batches.single.toSet(), {'one', 'two', 'three'});
      expect(results.map((r) => r!.first), [3, 3, 5]);
    });

    test('serves a repeat request from memory without asking again', () async {
      var calls = 0;
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        calls++;
        return {
          for (final id in ids) id: Uint8List.fromList([7])
        };
      });

      await cache.get('x');
      final second = await cache.get('x');

      expect(calls, 1);
      expect(second, [7]);
      expect(cache.peek('x'), [7]);
    });

    test('remembers that a thumbnail is missing instead of re-asking',
        () async {
      var calls = 0;
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        calls++;
        return {for (final id in ids) id: null};
      });

      expect(await cache.get('nope'), isNull);
      expect(await cache.get('nope'), isNull);

      expect(calls, 1);
      expect(cache.knownMissing('nope'), isTrue);
    });

    test('a failed batch is not remembered as missing', () async {
      var calls = 0;
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        calls++;
        if (calls == 1) throw StateError('relay down');
        return {
          for (final id in ids) id: Uint8List.fromList([1])
        };
      });

      expect(await cache.get('later'), isNull);
      expect(cache.knownMissing('later'), isFalse,
          reason: 'a dropped connection is not an answer about the photo');

      expect(await cache.get('later'), [1]);
      expect(calls, 2);
    });

    test('sends the newest ids first, because those are the tiles on screen',
        () async {
      final batches = <List<String>>[];
      final gate = Completer<void>();
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        batches.add(ids);
        if (batches.length == 1) await gate.future;
        return {
          for (final id in ids) id: Uint8List.fromList([0])
        };
      });

      // Fill the first batch, then queue more while it is in flight.
      final pending = <Future<Uint8List?>>[];
      for (var i = 0; i < RemoteThumbCache.batchSize; i++) {
        pending.add(cache.get('first-$i'));
      }
      await Future<void>.delayed(Duration.zero);
      for (var i = 0; i < 3; i++) {
        pending.add(cache.get('later-$i'));
      }
      gate.complete();
      await Future.wait(pending);

      expect(batches.length, 2);
      expect(batches[1], ['later-2', 'later-1', 'later-0']);
    });

    test('drops the oldest waiters rather than starving the visible screen',
        () async {
      final gate = Completer<void>();
      final cache = RemoteThumbCache.forTest(fetcher: (ids) async {
        await gate.future;
        return {
          for (final id in ids) id: Uint8List.fromList([0])
        };
      });

      final futures = <Future<Uint8List?>>[];
      // Two batches saturate the in-flight limit; everything after this queues.
      final queued =
          RemoteThumbCache.batchSize * RemoteThumbCache.maxBatchesInFlight +
              RemoteThumbCache.pendingLimit +
              5;
      for (var i = 0; i < queued; i++) {
        futures.add(cache.get('id-$i'));
        if (i % 25 == 0) await Future<void>.delayed(Duration.zero);
      }

      // The earliest overflow entries resolve to null immediately — they were
      // dropped — without waiting for the gate.
      expect(
          await futures[RemoteThumbCache.batchSize].timeout(
            const Duration(seconds: 1),
          ),
          isNull);

      gate.complete();
      await Future.wait(futures);
    });
  });
}
