import 'package:intl/intl.dart';
import 'package:photo_manager/photo_manager.dart';
import 'photo.dart';

enum PhotoSource { localOnly, synced, remoteOnly }

class TimelinePhoto {
  final AssetEntity? localAsset;
  final Photo? serverPhoto;
  final PhotoSource source;

  TimelinePhoto({this.localAsset, this.serverPhoto, required this.source});

  DateTime get displayDate =>
      localAsset?.createDateTime ?? serverPhoto!.displayDate;

  String? get title => localAsset?.title ?? serverPhoto?.filename;

  int get width => localAsset?.width ?? serverPhoto?.width ?? 0;

  /// Bytes on disk, from the server's record. A local asset's size isn't
  /// available without reading the file, so photos the node hasn't stored yet
  /// sort as 0 — they can't be freed by deleting anyway.
  int get sizeBytes => serverPhoto?.size ?? 0;

  int get height => localAsset?.height ?? serverPhoto?.height ?? 0;

  bool get isVideo =>
      localAsset?.type == AssetType.video ||
      (serverPhoto?.mimeType.toLowerCase().startsWith('video/') ?? false);

  /// Merge local assets and server photos into a unified timeline.
  ///
  /// Matching is done by comparing taken_at timestamps (to the second).
  /// - Matched pairs → synced (display local version + cloud badge)
  /// - Unmatched local → localOnly
  /// - Unmatched server → remoteOnly
  static List<TimelinePhoto> mergeTimeline(
    List<AssetEntity> localAssets,
    List<Photo> serverPhotos,
    Set<String> backedUpIds,
  ) {
    final dateFormat = DateFormat('yyyy-MM-dd HH:mm:ss');

    // Build lookups from server photos. Prefer clientAssetId because cached
    // local backup IDs can get stale when the server database is reset.
    final serverByAssetId = <String, Photo>{};
    final serverByTime = <String, Photo>{};
    final usedServerPhotos = <String>{};

    for (final sp in serverPhotos) {
      // Someone else's photo taken in the same second is not this phone's
      // photo backed up.
      if (sp.isOthers) continue;
      if (sp.clientAssetId.isNotEmpty) {
        serverByAssetId.putIfAbsent(sp.clientAssetId, () => sp);
      }
      final key = dateFormat.format(sp.displayDate.toLocal());
      // If multiple server photos share a timestamp, first one wins
      serverByTime.putIfAbsent(key, () => sp);
    }

    final result = <TimelinePhoto>[];

    // Process local assets
    for (final asset in localAssets) {
      final key = dateFormat.format(asset.createDateTime);
      final matchedServer = serverByAssetId[asset.id] ?? serverByTime[key];

      if (matchedServer != null &&
          !usedServerPhotos.contains(matchedServer.id)) {
        // Matched: local + server
        usedServerPhotos.add(matchedServer.id);
        result.add(TimelinePhoto(
          localAsset: asset,
          serverPhoto: matchedServer,
          source: PhotoSource.synced,
        ));
      } else {
        result.add(TimelinePhoto(
          localAsset: asset,
          source: PhotoSource.localOnly,
        ));
      }
    }

    // Add remaining server photos not matched to any local asset
    for (final sp in serverPhotos) {
      if (!usedServerPhotos.contains(sp.id)) {
        result.add(TimelinePhoto(
          serverPhoto: sp,
          source: PhotoSource.remoteOnly,
        ));
      }
    }

    // Sort by date descending (newest first)
    result.sort((a, b) => b.displayDate.compareTo(a.displayDate));

    return result;
  }
}
