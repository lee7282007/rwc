class Photo {
  final String id;
  final String filename;
  final String mimeType;
  final int size;
  final int width;
  final int height;
  final DateTime? takenAt;
  final DateTime createdAt;
  final String checksum;
  final bool hasThumb;
  final String deviceId;
  final String clientAssetId;

  /// Photo id of this still's motion clip, when it is a Live Photo. Empty
  /// otherwise. Playing it reproduces the Live Photo effect.
  final String livePhotoId;

  /// Set when the node groups this photo into a burst: the id of the shot
  /// that stands for the run (this photo's own id when it is that shot).
  final String burstRepId;

  /// Size of the burst, on the representative only.
  final int burstCount;

  /// Whose photo it is, when it is not this account's own: shared with it, or
  /// seen in the 全部用户 view. Empty for one's own.
  final String ownerName;

  Photo({
    required this.id,
    required this.filename,
    required this.mimeType,
    required this.size,
    required this.width,
    required this.height,
    this.takenAt,
    required this.createdAt,
    required this.checksum,
    required this.hasThumb,
    this.deviceId = '',
    this.clientAssetId = '',
    this.livePhotoId = '',
    this.burstRepId = '',
    this.burstCount = 0,
    this.ownerName = '',
  });

  /// Someone else's photo: to look at, not to share on or count as a backup.
  bool get isOthers => ownerName.isNotEmpty;

  /// One of a burst the node grouped, standing behind another shot.
  bool get isBurstExtra => burstRepId.isNotEmpty && burstRepId != id;

  /// The shot the node keeps in front of a stored burst.
  bool get isBurstRepresentative => burstRepId == id;

  /// Whether this still has a motion clip to play.
  bool get isLivePhoto => livePhotoId.isNotEmpty;

  DateTime get displayDate => takenAt ?? createdAt;

  bool get isVideo => mimeType.toLowerCase().startsWith('video/');

  factory Photo.fromJson(Map<String, dynamic> json) {
    return Photo(
      id: json['id'] as String,
      filename: json['filename'] as String,
      mimeType: json['mime_type'] as String,
      size: json['size'] as int,
      width: (json['width'] as int?) ?? 0,
      height: (json['height'] as int?) ?? 0,
      takenAt: json['taken_at'] != null
          ? DateTime.tryParse(json['taken_at'] as String)
          : null,
      createdAt: DateTime.parse(json['created_at'] as String),
      checksum: json['checksum'] as String,
      hasThumb: json['has_thumb'] as bool? ?? false,
      deviceId: (json['device_id'] as String?) ?? '',
      clientAssetId: (json['client_asset_id'] as String?) ?? '',
      livePhotoId: (json['live_photo_id'] as String?) ?? '',
      burstRepId: (json['burst_rep_id'] as String?) ?? '',
      burstCount: (json['burst_count'] as int?) ?? 0,
      ownerName: (json['owner_name'] as String?) ?? '',
    );
  }
}

/// A cluster of photos taken near each other, for the map view.
class Place {
  final double latitude;
  final double longitude;
  final int count;
  final String coverPhotoId;
  final double minLatitude;
  final double maxLatitude;
  final double minLongitude;
  final double maxLongitude;

  const Place({
    required this.latitude,
    required this.longitude,
    required this.count,
    required this.coverPhotoId,
    required this.minLatitude,
    required this.maxLatitude,
    required this.minLongitude,
    required this.maxLongitude,
  });

  factory Place.fromJson(Map<String, dynamic> j) {
    double d(String k) => (j[k] as num?)?.toDouble() ?? 0;
    return Place(
      latitude: d('latitude'),
      longitude: d('longitude'),
      count: (j['count'] as num?)?.toInt() ?? 0,
      coverPhotoId: (j['cover_photo_id'] as String?) ?? '',
      minLatitude: d('min_latitude'),
      maxLatitude: d('max_latitude'),
      minLongitude: d('min_longitude'),
      maxLongitude: d('max_longitude'),
    );
  }
}

/// Result of a places query: the clusters plus how many photos are geotagged.
class PlacesResult {
  final List<Place> places;
  final int locatedTotal;
  const PlacesResult({required this.places, required this.locatedTotal});
}
