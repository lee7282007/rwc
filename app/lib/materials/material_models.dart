// 素材区, as the node's /api/materials gives it. See the design doc
// docs/superpowers/specs/2026-12-23-materials-library-design.md.

DateTime? _time(Object? v) =>
    v is String && v.isNotEmpty ? DateTime.tryParse(v)?.toLocal() : null;

int _int(Object? v) => v is num ? v.toInt() : 0;

String _str(Object? v) => v is String ? v : '';

const materialImage = 'image';
const materialVideo = 'video';
const materialAudio = 'audio';

/// What the node takes, for the file picker (server/materials/kind.go).
const materialExtensions = [
  'jpg', 'jpeg', 'png', 'heic', 'heif', 'webp', 'gif', 'tif', 'tiff', //
  'bmp', 'svg', 'mp4', 'mov', 'm4v', 'mkv', 'webm', 'avi', 'wmv', 'flv',
  'mpg', 'mp3', 'wav', 'm4a', 'aac', 'flac', 'ogg', 'weba',
];

/// A picture, video or sound of the 素材区. (Flutter has a widget called
/// Material, hence the name.)
class MaterialItem {
  final int id;
  final String folder;
  final String name;
  final String ext;
  final String kind;
  final int size;
  final int mtimeMs;
  final int width;
  final int height;
  final int durationMs;

  /// pending, ready, failed or none.
  final String thumbStatus;
  final String relPath;
  final DateTime? deletedAt;

  const MaterialItem({
    required this.id,
    required this.folder,
    required this.name,
    this.ext = '',
    this.kind = materialImage,
    this.size = 0,
    this.mtimeMs = 0,
    this.width = 0,
    this.height = 0,
    this.durationMs = 0,
    this.thumbStatus = 'pending',
    this.relPath = '',
    this.deletedAt,
  });

  factory MaterialItem.fromJson(Map<String, dynamic> j) => MaterialItem(
        id: _int(j['id']),
        folder: _str(j['folder']),
        name: _str(j['name']),
        ext: _str(j['ext']),
        kind: _str(j['kind']),
        size: _int(j['size']),
        mtimeMs: _int(j['mtime_ms']),
        width: _int(j['width']),
        height: _int(j['height']),
        durationMs: _int(j['duration_ms']),
        thumbStatus: _str(j['thumb_status']),
        relPath: _str(j['rel_path']),
        deletedAt: _time(j['deleted_at']),
      );

  bool get isImage => kind == materialImage;
  bool get isAudio => kind == materialAudio;
  bool get thumbPending => thumbStatus == 'pending';
  bool get thumbReady => thumbStatus == 'ready';

  /// Where it sits, said plainly.
  String get place => folder.isEmpty ? '最外层' : folder;

  /// In the trash, and still there to put back. A file deleted in Finder is
  /// listed as deleted too, but rwc never had it.
  bool get restorable => relPath.startsWith('.material-trash/');
}

/// A folder with how many materials are right in it, and how many other
/// files, which rwc leaves alone.
class MaterialFolder {
  final String folder;
  final int count;
  final int skipped;

  const MaterialFolder(this.folder, this.count, [this.skipped = 0]);

  factory MaterialFolder.fromJson(Map<String, dynamic> j) =>
      MaterialFolder(_str(j['folder']), _int(j['count']), _int(j['skipped']));
}

/// A folder in the tree on the left.
class MaterialFolderNode {
  final String path;
  int own = 0;
  int ownSkipped = 0;

  /// With everything below it.
  int total = 0;
  int totalSkipped = 0;
  final List<MaterialFolderNode> children = [];

  MaterialFolderNode(this.path);

  String get name => path.split('/').last;
}

/// The folders as a tree. The root (path '') is 全部素材. A folder between
/// two others is there even when the node did not name it.
MaterialFolderNode materialTree(List<MaterialFolder> folders) {
  final root = MaterialFolderNode('');
  final at = {'': root};
  MaterialFolderNode node(String path) => at[path] ??= () {
        final cut = path.lastIndexOf('/');
        final n = MaterialFolderNode(path);
        node(cut < 0 ? '' : path.substring(0, cut)).children.add(n);
        return n;
      }();
  for (final f in folders) {
    node(f.folder)
      ..own = f.count
      ..ownSkipped = f.skipped;
  }
  void sum(MaterialFolderNode n) {
    n.total = n.own;
    n.totalSkipped = n.ownSkipped;
    for (final c in n.children) {
      sum(c);
      n.total += c.total;
      n.totalSkipped += c.totalSkipped;
    }
    n.children.sort((a, b) => a.name.compareTo(b.name));
  }

  sum(root);
  return root;
}

/// Whether [folder] is [parent] or below it; everything is below ''.
bool materialWithin(String folder, String parent) =>
    parent.isEmpty || folder == parent || folder.startsWith('$parent/');

/// 1:05, or 1:02:03.
String formatMediaLength(int ms) {
  final d = Duration(milliseconds: ms);
  String two(int n) => n.toString().padLeft(2, '0');
  final s = two(d.inSeconds.remainder(60));
  return d.inHours > 0
      ? '${d.inHours}:${two(d.inMinutes.remainder(60))}:$s'
      : '${d.inMinutes}:$s';
}
