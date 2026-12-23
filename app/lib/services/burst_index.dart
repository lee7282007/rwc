import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:path_provider/path_provider.dart';
import 'package:photo_manager/photo_manager.dart';

import 'burst_detector.dart';
import 'image_signature.dart';

/// Produces a signature for a local asset, or null when it can't (videos,
/// unreadable thumbnails). Injectable so the index can be tested without the
/// photo library.
typedef SignatureProvider = Future<ImageSignature?> Function(AssetEntity asset);

/// Signature from the asset's own thumbnail — a 64px decode, not the original.
Future<ImageSignature?> thumbnailSignature(AssetEntity asset) async {
  if (asset.type != AssetType.image) return null;
  try {
    final bytes = await asset.thumbnailDataWithSize(const ThumbnailSize(64, 64),
        quality: 70);
    if (bytes == null) return null;
    return await signatureOfEncodedImage(bytes);
  } catch (_) {
    return null;
  }
}

/// Knows which local photos are bursts, and which shot in each burst is the
/// one worth keeping.
///
/// A quarter of this library was shot within two seconds of the previous
/// frame — skin-analysis apps and the like fire several captures at once —
/// and every one of them used to be uploaded and shown. The index hashes each
/// photo's thumbnail once, groups near-identical neighbours, and remembers the
/// result on disk so a library of twenty thousand is only hashed once.
///
/// The extras are not silently thrown away: a burst shows as one tile with a
/// count, any member can be marked "back this one up too", and the extras only
/// become deletable once the representative is confirmed stored.
class BurstIndex extends ChangeNotifier {
  BurstIndex({
    required SignatureProvider signatureOf,
    required File store,
    this.maxGap = const Duration(seconds: 5),
    this.maxDistance = 8,
  })  : _signatureOf = signatureOf,
        _store = store;

  /// The index backed by the app's support directory and real thumbnails.
  static Future<BurstIndex> open() async {
    final dir = await getApplicationSupportDirectory();
    final index = BurstIndex(
      signatureOf: thumbnailSignature,
      store: File('${dir.path}/burst_index.json'),
    );
    await index.load();
    return index;
  }

  final SignatureProvider _signatureOf;
  final File _store;
  final Duration maxGap;
  final int maxDistance;

  final Map<String, _Entry> _entries = {};
  final Set<String> _forced = {};
  Map<String, String> _coveredBy = {};
  Map<String, List<String>> _members = {};

  bool _loaded = false;
  bool _updating = false;
  List<AssetEntity>? _latest;

  /// Photos hashed so far; the UI shows this while a first pass runs.
  int get indexedCount => _entries.length;
  int get groupCount => _members.length;
  int get extraCount => _coveredBy.length;
  bool get isUpdating => _updating;

  /// True for a burst member that is not the representative and hasn't been
  /// asked for explicitly. These are skipped by backup and hidden in the grid.
  bool isExtra(String id) => _coveredBy.containsKey(id);

  /// The representative covering an extra, or null.
  String? representativeOf(String id) => _coveredBy[id];

  bool isRepresentative(String id) => _members.containsKey(id);

  /// Every member of the burst [id] represents, in capture order — empty when
  /// it isn't a representative.
  List<String> membersOf(String id) => _members[id] ?? const [];

  bool isForced(String id) => _forced.contains(id);

  Future<void> load() async {
    if (_loaded) return;
    _loaded = true;
    try {
      if (!await _store.exists()) return;
      final data =
          jsonDecode(await _store.readAsString()) as Map<String, dynamic>;
      final entries = data['entries'] as Map<String, dynamic>? ?? {};
      entries.forEach((id, raw) {
        final v = raw as List<dynamic>;
        _entries[id] = _Entry(
          hash: int.parse(v[0] as String, radix: 16),
          sharpness: (v[1] as num).toDouble(),
          takenAtSec: v[2] as int,
        );
      });
      _forced.addAll((data['forced'] as List<dynamic>? ?? []).cast<String>());
    } catch (_) {
      // A corrupt index just gets rebuilt from thumbnails.
      _entries.clear();
      _forced.clear();
    }
  }

  /// Hashes whatever [assets] the index hasn't seen, forgets what is no longer
  /// in the library, and regroups. Safe to call repeatedly; a call during a
  /// run queues one more pass with the newest list.
  Future<void> update(List<AssetEntity> assets) async {
    // Recorded before the first await, so whichever call was made last is the
    // list the running pass finishes on — regardless of how the calls
    // interleave around the file load.
    _latest = assets;
    if (_updating) return;
    _updating = true;
    try {
      await load();
      List<AssetEntity>? done;
      while (!identical(done, _latest)) {
        final current = _latest!;
        await _updateOnce(current);
        done = current;
      }
    } finally {
      _updating = false;
      notifyListeners();
    }
  }

  Future<void> _updateOnce(List<AssetEntity> assets) async {
    final present = {for (final a in assets) a.id: a};
    _entries.removeWhere((id, _) => !present.containsKey(id));
    _forced.removeWhere((id) => !present.containsKey(id));

    // Newest first: fresh shots are the ones a backup about to start will ask
    // about; the long tail of old photos can fill in behind.
    final missing = assets
        .where((a) => a.type == AssetType.image && !_entries.containsKey(a.id))
        .toList()
      ..sort((a, b) => b.createDateTime.compareTo(a.createDateTime));

    _regroup(present);
    var since = 0;
    for (final asset in missing) {
      final sig = await _signatureOf(asset);
      if (sig != null) {
        _entries[asset.id] = _Entry(
          hash: sig.hash,
          sharpness: sig.sharpness,
          takenAtSec: asset.createDateTime.millisecondsSinceEpoch ~/ 1000,
        );
      }
      // Let the grid catch up and the file hit disk every so often, so a
      // first pass over a big library shows progress and survives being
      // killed halfway.
      if (++since >= 200) {
        since = 0;
        _regroup(present);
        await _save();
        notifyListeners();
      }
    }
    _regroup(present);
    await _save();
  }

  void _regroup(Map<String, AssetEntity> present) {
    final candidates = <BurstCandidate>[
      for (final e in _entries.entries)
        if (present.containsKey(e.key))
          BurstCandidate(
            id: e.key,
            takenAt:
                DateTime.fromMillisecondsSinceEpoch(e.value.takenAtSec * 1000),
            signature: ImageSignature(e.value.hash, e.value.sharpness),
          ),
    ];
    final members = <String, List<String>>{};
    final covered = <String, String>{};
    for (final g
        in groupBursts(candidates, maxGap: maxGap, maxDistance: maxDistance)) {
      members[g.representative.id] = g.members.map((m) => m.id).toList();
      for (final extra in g.extras) {
        // Asked for explicitly: still a member, no longer covered.
        if (!_forced.contains(extra.id)) {
          covered[extra.id] = g.representative.id;
        }
      }
    }
    _members = members;
    _coveredBy = covered;
  }

  /// Marks an extra as wanted in its own right: backup will upload it and it
  /// stops being deletable on the representative's behalf.
  Future<void> forceBackup(String id) async {
    await load();
    if (!_forced.add(id)) return;
    _coveredBy.remove(id);
    await _save();
    notifyListeners();
  }

  Future<void> _save() async {
    try {
      final data = {
        'v': 1,
        'entries': {
          for (final e in _entries.entries)
            e.key: [
              e.value.hash.toRadixString(16),
              e.value.sharpness,
              e.value.takenAtSec,
            ],
        },
        'forced': _forced.toList(),
      };
      await _store.parent.create(recursive: true);
      await _store.writeAsString(jsonEncode(data), flush: true);
    } catch (_) {
      // Losing the cache costs a re-hash, nothing more.
    }
  }
}

class _Entry {
  final int hash;
  final double sharpness;
  final int takenAtSec;
  const _Entry(
      {required this.hash, required this.sharpness, required this.takenAtSec});
}
