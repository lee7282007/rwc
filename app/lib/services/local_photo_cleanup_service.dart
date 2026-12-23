class LocalPhotoCleanupResult {
  final Set<String> deletableAssetIds;
  final int totalLocalCount;
  final int backedUpCount;

  const LocalPhotoCleanupResult({
    required this.deletableAssetIds,
    required this.totalLocalCount,
    required this.backedUpCount,
  });

  /// Whether there is anything safe to delete. Only assets the server has
  /// confirmed land in [deletableAssetIds], so a few not-yet-uploaded photos
  /// shouldn't block reclaiming space for the thousands that are done — they
  /// just stay on the phone until their turn comes.
  bool get canClear => backedUpCount > 0;

  /// Local photos that are staying put because the server hasn't confirmed them.
  int get missingCount => totalLocalCount - backedUpCount;
}

LocalPhotoCleanupResult evaluateLocalPhotoCleanup({
  required Set<String> localAssetIds,
  required Iterable<String> serverClientAssetIds,
}) {
  final serverIds = serverClientAssetIds
      .where((id) => id.isNotEmpty)
      .where(localAssetIds.contains)
      .toSet();

  return LocalPhotoCleanupResult(
    deletableAssetIds: serverIds,
    totalLocalCount: localAssetIds.length,
    backedUpCount: serverIds.length,
  );
}
