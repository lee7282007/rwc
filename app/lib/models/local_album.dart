import 'dart:convert';

class LocalAlbumInfo {
  final String id;
  final String name;

  const LocalAlbumInfo({
    required this.id,
    required this.name,
  });

  Map<String, String> toJson() => {
        'id': id,
        'name': name,
      };
}

String localAlbumsUploadField(List<LocalAlbumInfo> albums) {
  if (albums.isEmpty) return '[]';
  return jsonEncode(albums.map((album) => album.toJson()).toList());
}
