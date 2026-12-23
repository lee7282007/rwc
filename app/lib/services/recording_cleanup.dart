import 'dart:io';

import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';

import '../models/recording.dart';
import 'recording_store.dart';

/// Frees the phone of meetings the node already holds: the audio, videos and
/// photos are deleted here, and the meeting stays in the list, playing from
/// the node.
///
/// Only what the node has confirmed goes: the audio once it is uploaded
/// (the node checks its checksum before filing it), and each video or photo
/// once the node has named it in its answer with the phone's checksum
/// ([Recording.safeToFree]).
class RecordingCleanup {
  RecordingCleanup(this._store);

  final RecordingStore _store;

  static const _autoKey = 'recordings.autoFreeAfterSync';

  /// 同步完自动清理: off unless the person turned it on.
  static Future<bool> autoFree() async =>
      (await SharedPreferences.getInstance()).getBool(_autoKey) ?? false;

  static Future<void> setAutoFree(bool on) async =>
      (await SharedPreferences.getInstance()).setBool(_autoKey, on);

  /// The phone's files of [r] that still exist.
  static List<File> _files(Recording r) => [
        for (final path in {
          r.path,
          for (final i in r.items) i.path,
        })
          if (path.isNotEmpty && File(path).existsSync()) File(path)
      ];

  /// Bytes [r] still takes on the phone.
  static int localBytes(Recording r) =>
      _files(r).fold(0, (n, f) => n + f.lengthSync());

  /// Meetings that could be freed now, and the bytes that would come back.
  (List<Recording>, int) freeable() {
    final list = [
      for (final r in _store.all)
        if (!r.freed && r.safeToFree && localBytes(r) > 0) r
    ];
    return (list, list.fold(0, (n, r) => n + localBytes(r)));
  }

  /// Deletes [r]'s files from the phone. Returns the bytes freed; 0 and
  /// nothing touched when the node has not confirmed everything.
  Future<int> free(Recording r) async {
    final latest = _store.byId(r.id) ?? r;
    if (!latest.safeToFree) return 0;
    var freed = 0;
    for (final f in _files(latest)) {
      try {
        final size = f.lengthSync();
        await f.delete();
        freed += size;
      } on FileSystemException {
        // Gone already, or locked by a player: the next pass tries again.
      }
    }
    await _removeEmptyMediaDir(latest);
    await _store.upsert(latest.copyWith(freed: true));
    return freed;
  }

  /// [free] for every meeting that can be freed; the bytes freed.
  Future<int> freeAll() async {
    var total = 0;
    for (final r in freeable().$1) {
      total += await free(r);
    }
    return total;
  }

  /// When 同步完自动清理 is on, frees whatever the node now holds.
  Future<int> freeAfterSync() async => await autoFree() ? freeAll() : 0;

  static Future<void> _removeEmptyMediaDir(Recording r) async {
    for (final dir in {for (final i in r.visualItems) p.dirname(i.path)}) {
      try {
        final d = Directory(dir);
        if (d.existsSync() && d.listSync().isEmpty) await d.delete();
      } on FileSystemException {
        // Not empty after all; leave it.
      }
    }
  }
}
