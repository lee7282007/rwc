import 'dart:async';
import 'dart:collection';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:http/http.dart' as http;
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';

/// Thumbnails for photos that live only on the node.
///
/// Fetching one tile at a time is unusable over the relay: a round-trip costs
/// about half a second whatever it carries, so a screen of 40 remote tiles took
/// ~14 seconds and the grid just showed grey squares. That is what a user sees
/// after freeing space on the phone — every photo they deleted locally becomes
/// a remote tile.
///
/// So requests are collected for a moment and sent as one batch, and what comes
/// back is kept on disk. `cached_network_image` could not do either: it fetches
/// per URL, and its default cache holds 200 objects, which a 20,000-photo
/// library evicts in a single scroll.
class RemoteThumbCache {
  RemoteThumbCache._() : batchWindow = const Duration(milliseconds: 40);

  static final RemoteThumbCache instance = RemoteThumbCache._();

  /// Test seam: swap in a fetcher instead of talking to a node. Disk access is
  /// already marked done, so a test never reaches for a platform directory.
  RemoteThumbCache.forTest({
    required ThumbBatchFetcher fetcher,
    this.batchWindow = Duration.zero,
    ThumbDiskStore? disk,
  })  : _fetcher = fetcher,
        _disk = disk,
        _diskReady = true;

  ThumbBatchFetcher? _fetcher;
  ThumbDiskStore? _disk;
  bool _diskReady = false;

  /// How long to collect ids before sending a batch. Long enough for a grid to
  /// build a screen of tiles, short enough not to be felt.
  final Duration batchWindow;

  String? _baseUrl;
  Map<String, String> _headers = const {};

  /// Decoded thumbnails, most-recently-used last. A null value is a remembered
  /// "the node has no thumbnail for this", so it isn't asked for again.
  final LinkedHashMap<String, Uint8List?> _memory = LinkedHashMap();

  /// Ids waiting for a batch, oldest first.
  final LinkedHashMap<String, Completer<Uint8List?>> _pending = LinkedHashMap();

  Timer? _flushTimer;
  int _batchesInFlight = 0;

  /// A screen of grid tiles is ~40; 100 covers a fast scroll in one round-trip.
  static const int batchSize = 100;
  static const int maxBatchesInFlight = 2;

  /// Roughly 15 MB of 256px JPEGs — enough for several screens of scrollback
  /// without a decode.
  static const int memoryLimit = 1200;

  /// Beyond this the oldest waiters are dropped: they are tiles the user has
  /// already scrolled past, and holding them would starve what's on screen.
  static const int pendingLimit = 400;

  /// Returns the thumbnail for [photoId], or null when the node has none.
  ///
  /// [baseUrl] and [headers] describe the node to ask; the most recent pair
  /// wins, so a reconnection to a different address is picked up.
  Future<Uint8List?> get(
    String photoId, {
    String? baseUrl,
    Map<String, String>? headers,
  }) async {
    if (baseUrl != null && baseUrl.isNotEmpty) _baseUrl = baseUrl;
    if (headers != null) _headers = headers;

    if (_memory.containsKey(photoId)) return _touch(photoId);

    final waiting = _pending[photoId];
    if (waiting != null) return waiting.future;

    final fromDisk = await _readDisk(photoId);
    if (fromDisk != null) {
      _remember(photoId, fromDisk);
      return fromDisk;
    }
    // Re-check: an in-flight batch may have landed while disk I/O ran.
    if (_memory.containsKey(photoId)) return _touch(photoId);
    final raced = _pending[photoId];
    if (raced != null) return raced.future;

    final completer = Completer<Uint8List?>();
    _pending[photoId] = completer;
    _trimPending();
    _scheduleFlush();
    return completer.future;
  }

  /// Synchronous lookup, for painting a cached tile on its first frame instead
  /// of flashing grey. Returns null when nothing is in memory yet.
  Uint8List? peek(String photoId) => _memory[photoId];

  /// True once the node has told us it has no thumbnail for [photoId].
  bool knownMissing(String photoId) =>
      _memory.containsKey(photoId) && _memory[photoId] == null;

  void _scheduleFlush() {
    if (_flushTimer != null) return;
    if (_batchesInFlight >= maxBatchesInFlight) return;
    if (batchWindow == Duration.zero) {
      scheduleMicrotask(_flush);
      return;
    }
    _flushTimer = Timer(batchWindow, () {
      _flushTimer = null;
      _flush();
    });
  }

  Future<void> _flush() async {
    if (_pending.isEmpty) return;
    if (_batchesInFlight >= maxBatchesInFlight) return;

    // Newest first: those are the tiles on screen right now. The user scrolled
    // the older ones away while this request was being assembled.
    final ids = _pending.keys.toList().reversed.take(batchSize).toList();
    final waiters = <String, Completer<Uint8List?>>{};
    for (final id in ids) {
      final c = _pending.remove(id);
      if (c != null) waiters[id] = c;
    }
    if (waiters.isEmpty) return;

    _batchesInFlight++;
    try {
      final fetched = await _fetch(waiters.keys.toList());
      for (final entry in waiters.entries) {
        final data = fetched[entry.key];
        _remember(entry.key, data);
        if (data != null) unawaited(_writeDisk(entry.key, data));
        entry.value.complete(data);
      }
    } catch (_) {
      // A failed batch is not a missing thumbnail: leave it out of memory so
      // the tile asks again when it next scrolls into view.
      for (final c in waiters.values) {
        c.complete(null);
      }
    } finally {
      _batchesInFlight--;
      if (_pending.isNotEmpty) _scheduleFlush();
    }
  }

  Future<Map<String, Uint8List?>> _fetch(List<String> ids) {
    final fetcher = _fetcher;
    if (fetcher != null) return fetcher(ids);

    final base = _baseUrl;
    if (base == null || base.isEmpty) {
      throw StateError('no node address for thumbnails');
    }
    return _fetchOverHttp(base, _headers, ids);
  }

  void _remember(String photoId, Uint8List? data) {
    _memory.remove(photoId);
    _memory[photoId] = data;
    while (_memory.length > memoryLimit) {
      _memory.remove(_memory.keys.first);
    }
  }

  Uint8List? _touch(String photoId) {
    final data = _memory.remove(photoId);
    _memory[photoId] = data;
    return data;
  }

  void _trimPending() {
    while (_pending.length > pendingLimit) {
      final oldest = _pending.keys.first;
      _pending.remove(oldest)?.complete(null);
    }
  }

  // ── Disk ──

  Future<void> _ensureDisk() async {
    if (_diskReady) return;
    _diskReady = true;
    if (_disk != null) return;
    try {
      final dir = await getApplicationSupportDirectory();
      _disk = ThumbDiskStore(Directory(p.join(dir.path, 'thumb_cache')));
      await _disk!.prepare();
    } catch (_) {
      _disk = null; // No disk cache is a slowdown, not a failure.
    }
  }

  Future<Uint8List?> _readDisk(String photoId) async {
    await _ensureDisk();
    return _disk?.read(photoId);
  }

  Future<void> _writeDisk(String photoId, Uint8List data) async {
    await _ensureDisk();
    await _disk?.write(photoId, data);
  }

  /// Drops everything, for tests and for switching nodes.
  void clear() {
    _flushTimer?.cancel();
    _flushTimer = null;
    _memory.clear();
    for (final c in _pending.values) {
      c.complete(null);
    }
    _pending.clear();
  }
}

typedef ThumbBatchFetcher = Future<Map<String, Uint8List?>> Function(
    List<String> ids);

// ── Wire format ──

const String thumbBatchMagic = 'PBTB';
const int thumbBatchVersion = 1;

/// Decodes the node's batch response.
///
/// `"PBTB" | version | repeated: uint16 idLen | id | uint32 dataLen | jpeg`
///
/// An entry with no bytes means the node has no thumbnail for that id — a real
/// answer, not a gap, so the caller can stop asking.
Map<String, Uint8List?> decodeThumbBatch(Uint8List body) {
  if (body.length < 5) {
    throw const FormatException('thumb batch truncated');
  }
  if (String.fromCharCodes(body.sublist(0, 4)) != thumbBatchMagic) {
    throw const FormatException('not a thumb batch');
  }
  if (body[4] != thumbBatchVersion) {
    throw FormatException('unsupported thumb batch version ${body[4]}');
  }

  final view = ByteData.sublistView(body);
  final out = <String, Uint8List?>{};
  var offset = 5;
  while (offset < body.length) {
    if (offset + 2 > body.length) {
      throw const FormatException('thumb batch truncated');
    }
    final idLen = view.getUint16(offset);
    offset += 2;
    if (offset + idLen + 4 > body.length) {
      throw const FormatException('thumb batch truncated');
    }
    final id = utf8.decode(body.sublist(offset, offset + idLen));
    offset += idLen;
    final dataLen = view.getUint32(offset);
    offset += 4;
    if (offset + dataLen > body.length) {
      throw const FormatException('thumb batch truncated');
    }
    // Copy rather than view: a view would keep the whole multi-hundred-KB
    // response alive for as long as any one thumbnail is on screen.
    out[id] = dataLen == 0
        ? null
        : Uint8List.fromList(body.sublist(offset, offset + dataLen));
    offset += dataLen;
  }
  return out;
}

Future<Map<String, Uint8List?>> _fetchOverHttp(
  String baseUrl,
  Map<String, String> headers,
  List<String> ids,
) async {
  final resp = await http
      .post(
        Uri.parse('$baseUrl/api/photos/thumbs'),
        headers: {...headers, 'Content-Type': 'application/json'},
        body: jsonEncode({'ids': ids, 'size': 'small'}),
      )
      .timeout(const Duration(seconds: 45));
  if (resp.statusCode != 200) {
    throw HttpException('thumb batch failed: ${resp.statusCode}');
  }
  return decodeThumbBatch(resp.bodyBytes);
}

/// The on-disk half of the cache: one JPEG per photo.
///
/// Sized for a whole library — 20,000 grid thumbnails is about 180 MB, and
/// holding them is the difference between a grid that paints instantly and one
/// that re-downloads on every scroll.
class ThumbDiskStore {
  ThumbDiskStore(this.dir, {this.maxBytes = 500 * 1024 * 1024});

  final Directory dir;
  final int maxBytes;

  Future<void> prepare() async {
    await dir.create(recursive: true);
    unawaited(_prune());
  }

  File _fileFor(String photoId) {
    // Ids are UUIDs, sometimes with a "#live" suffix. Encode anything else so a
    // surprising id can never escape the directory.
    final safe = photoId.replaceAll(RegExp(r'[^A-Za-z0-9_-]'), '_');
    return File(p.join(dir.path, '$safe.jpg'));
  }

  Future<Uint8List?> read(String photoId) async {
    try {
      final f = _fileFor(photoId);
      if (!await f.exists()) return null;
      return await f.readAsBytes();
    } catch (_) {
      return null;
    }
  }

  Future<void> write(String photoId, Uint8List data) async {
    try {
      await _fileFor(photoId).writeAsBytes(data, flush: false);
    } catch (_) {
      // Out of space or a sandbox refusal: the memory cache still works.
    }
  }

  /// Trims the oldest files when the cache outgrows [maxBytes]. Runs once at
  /// startup — often enough for a cache that only grows by browsing.
  Future<void> _prune() async {
    try {
      final files = <File>[];
      var total = 0;
      await for (final entry in dir.list()) {
        if (entry is! File) continue;
        files.add(entry);
        total += await entry.length();
      }
      if (total <= maxBytes) return;

      final stats = <File, DateTime>{};
      for (final f in files) {
        stats[f] = (await f.stat()).modified;
      }
      files.sort((a, b) => stats[a]!.compareTo(stats[b]!));

      final target = (maxBytes * 0.8).round();
      for (final f in files) {
        if (total <= target) break;
        total -= await f.length();
        await f.delete();
      }
    } catch (_) {
      // Pruning is housekeeping; failing it must never break browsing.
    }
  }
}
