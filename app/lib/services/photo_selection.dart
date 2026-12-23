import '../models/timeline_photo.dart';

/// What a set of selected photos means for the "free up space" action.
class SelectionSummary {
  /// Photos that are on this phone and confirmed stored on the node — the only
  /// ones it is safe to delete locally.
  final List<TimelinePhoto> deletable;

  /// Selected photos that are on this phone but the node hasn't confirmed.
  /// These are the only ones worth warning about: they stay on the phone
  /// because deleting them could lose them.
  final List<TimelinePhoto> notBackedUp;

  /// Selected photos that aren't on this phone at all — already freed, and
  /// living only on the node. Nothing to delete and nothing to warn about.
  final List<TimelinePhoto> notOnPhone;

  /// Selected personal documents — ID cards, passports, licences, bank cards.
  /// Backed up like anything else, but kept on the phone: the whole point of
  /// having them is to show them on demand.
  final List<TimelinePhoto> protectedDocs;

  /// Bytes freed on the phone if [deletable] are removed.
  final int freedBytes;

  /// How many of [deletable] are burst extras pulled in by their representative
  /// — worth saying in the confirmation, since they were never shown as tiles.
  final int burstExtraCount;

  const SelectionSummary({
    required this.deletable,
    required this.notBackedUp,
    required this.notOnPhone,
    required this.freedBytes,
    this.protectedDocs = const [],
    this.burstExtraCount = 0,
  });

  bool get hasDeletable => deletable.isNotEmpty;
}

/// The node's ids of the [selected] photos this account can put in an album:
/// its own, and stored there.
///
/// The timeline pairs a phone photo with a stored one by asset id, or failing
/// that by the second it was taken. The second alone could share some other
/// picture from that moment, so a pair made that way must also agree in size.
List<String> shareablePhotoIds(Iterable<TimelinePhoto> selected) {
  final ids = <String>{};
  for (final photo in selected) {
    final stored = photo.serverPhoto;
    if (stored == null || stored.isOthers) continue;
    final local = photo.localAsset;
    if (local != null && stored.clientAssetId != local.id) {
      final sides = {stored.width, stored.height};
      if (!sides.contains(local.width) || !sides.contains(local.height)) {
        continue;
      }
    }
    ids.add(stored.id);
  }
  return ids.toList();
}

/// Work out which of [selected] can be freed from the phone.
///
/// The rule is the same one the old bulk cleanup used: delete only what the
/// node has confirmed. Deciding it here — rather than in the widget — keeps the
/// "never delete an unbacked-up photo" guarantee under test.
///
/// [burstExtras] maps a representative's local id to the extras it covers.
/// Deleting a stored representative frees those too: they were never uploaded
/// on purpose, and the representative is the copy that stands for them.
///
/// [protectedIds] are local ids recognised as personal documents. They are
/// never deletable, and a protected representative keeps its burst extras too —
/// they are the same document.
SelectionSummary summarizeSelection(
  Iterable<TimelinePhoto> selected, {
  required Set<String> backedUpAssetIds,
  Map<String, List<TimelinePhoto>> burstExtras = const {},
  Set<String> protectedIds = const {},
}) {
  final deletable = <TimelinePhoto>[];
  final notBackedUp = <TimelinePhoto>[];
  final notOnPhone = <TimelinePhoto>[];
  final protectedDocs = <TimelinePhoto>[];
  final seen = <String>{};
  var freed = 0;
  var extras = 0;

  for (final photo in selected) {
    final localId = photo.localAsset?.id;
    // Already freed from the phone — it lives only on the node. Not a warning:
    // it is backed up, and there is nothing here left to delete.
    if (localId == null || localId.isEmpty) {
      notOnPhone.add(photo);
      continue;
    }
    if (!backedUpAssetIds.contains(localId)) {
      notBackedUp.add(photo);
      continue;
    }
    if (!seen.add(localId)) continue;
    if (protectedIds.contains(localId)) {
      protectedDocs.add(photo);
      continue;
    }
    deletable.add(photo);
    freed += photo.sizeBytes;
    for (final extra in burstExtras[localId] ?? const <TimelinePhoto>[]) {
      final extraId = extra.localAsset?.id;
      if (extraId == null || !seen.add(extraId)) continue;
      if (protectedIds.contains(extraId)) continue;
      deletable.add(extra);
      freed += extra.sizeBytes;
      extras++;
    }
  }

  return SelectionSummary(
    deletable: deletable,
    notBackedUp: notBackedUp,
    notOnPhone: notOnPhone,
    freedBytes: freed,
    protectedDocs: protectedDocs,
    burstExtraCount: extras,
  );
}

/// Human-readable byte size, e.g. "1.2 GB".
String formatBytes(int bytes) {
  if (bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  var value = bytes.toDouble();
  var unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  final decimals = value >= 100 || unit == 0 ? 0 : 1;
  return '${value.toStringAsFixed(decimals)} ${units[unit]}';
}
