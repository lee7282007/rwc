import 'node_user.dart';

class SharedAlbum {
  final String id;
  final String name;
  final String coverPhotoId;
  final String createdBy;
  final String createdByName;
  final DateTime createdAt;
  final DateTime updatedAt;
  final int photoCount;

  /// Whose album it is, when it is not this account's own.
  final String ownerName;

  /// Every user of the node sees it, those who join later included.
  final bool forEveryone;

  /// What this account may do here. Null from a node too old to say; such a
  /// node decides for itself, so nothing is hidden.
  final AlbumRole? myRole;

  SharedAlbum({
    required this.id,
    required this.name,
    required this.coverPhotoId,
    required this.createdBy,
    required this.createdByName,
    required this.createdAt,
    required this.updatedAt,
    required this.photoCount,
    this.ownerName = '',
    this.forEveryone = false,
    this.myRole,
  });

  /// Rename, delete, share, take out anyone's photo.
  bool get canManage => myRole == null || myRole == AlbumRole.owner;

  bool get canAdd => myRole != AlbumRole.viewer;

  /// Whose it is and who sees it, for the line under its name; '' for an
  /// album of one's own that is not everyone's.
  String get sharingLabel => [
        if (ownerName.isNotEmpty) '来自 $ownerName',
        if (forEveryone) '所有用户可见',
      ].join(' · ');

  factory SharedAlbum.fromJson(Map<String, dynamic> json) {
    return SharedAlbum(
      id: json['id'] as String,
      name: json['name'] as String,
      coverPhotoId: (json['cover_photo_id'] as String?) ?? '',
      createdBy: (json['created_by'] as String?) ?? '',
      createdByName: (json['created_by_name'] as String?) ?? '',
      createdAt: DateTime.parse(json['created_at'] as String),
      updatedAt: DateTime.parse(json['updated_at'] as String),
      photoCount: (json['photo_count'] as int?) ?? 0,
      ownerName: (json['owner_name'] as String?) ?? '',
      forEveryone: json['audience'] == 'all',
      myRole: AlbumRole.parse(json['my_role'] as String?),
    );
  }
}
