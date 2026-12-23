/// One account that uses this node, as GET /api/system/users lists them:
/// who an album can be shared with.
class NodeUser {
  const NodeUser(
      {required this.id,
      required this.name,
      this.isAdmin = false,
      this.isMe = false});

  final String id;
  final String name;
  final bool isAdmin;
  final bool isMe;

  factory NodeUser.fromJson(Map<String, dynamic> j) => NodeUser(
        id: j['user_id'] as String? ?? '',
        name: j['name'] as String? ?? '',
        isAdmin: j['admin'] as bool? ?? false,
        isMe: j['me'] as bool? ?? false,
      );
}

/// What someone may do in an album.
enum AlbumRole {
  viewer('可以看'),
  contributor('可以看和添加'),
  owner('相册主人');

  const AlbumRole(this.label);
  final String label;

  static AlbumRole? parse(String? s) => switch (s) {
        'owner' => owner,
        'contributor' || 'member' => contributor,
        'viewer' => viewer,
        _ => null,
      };
}

/// Someone's place on an album.
class AlbumMember {
  const AlbumMember(
      {required this.userId, required this.name, required this.role});

  final String userId;
  final String name;
  final AlbumRole role;

  factory AlbumMember.fromJson(Map<String, dynamic> j) => AlbumMember(
        userId: j['user_id'] as String? ?? '',
        name: j['name'] as String? ?? '',
        role: AlbumRole.parse(j['role'] as String?) ?? AlbumRole.viewer,
      );
}
