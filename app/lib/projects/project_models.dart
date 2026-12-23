// 项目名册 as the desktop shows it: every project of the account, where its
// code lives, and where each host keeps its folder.

class ProjectCode {
  final String host;
  final String path;
  const ProjectCode({required this.host, required this.path});

  Map<String, dynamic> toJson() => {'host': host, 'path': path};

  factory ProjectCode.fromJson(Map<String, dynamic> j) => ProjectCode(
      host: j['host']?.toString() ?? '', path: j['path']?.toString() ?? '');
}

class RegistryProject {
  final String name;
  final String title;
  final List<ProjectCode> code;

  /// Host name (xxx.pb) or "*" → how to work on it from there.
  final Map<String, String> notes;
  final int memoryFiles;

  /// Filed away: left out of the list until brought back.
  final bool archived;

  const RegistryProject({
    required this.name,
    this.title = '',
    this.code = const [],
    this.notes = const {},
    this.memoryFiles = 0,
    this.archived = false,
  });

  String get label => title.isEmpty ? name : title;

  factory RegistryProject.fromJson(Map<String, dynamic> j) => RegistryProject(
        name: j['name']?.toString() ?? '',
        title: j['title']?.toString() ?? '',
        code: [
          for (final c in (j['code'] as List<dynamic>? ?? const []))
            if (c is Map) ProjectCode.fromJson(c.cast())
        ],
        notes: {
          for (final e in ((j['notes'] as Map?) ?? const {}).entries)
            e.key.toString(): e.value.toString()
        },
        memoryFiles: j['memory'] is Map
            ? (j['memory'] as Map).length
            : (j['memory_files'] as num?)?.toInt() ?? 0,
        archived: j['archived'] == true,
      );

  /// As this computer keeps it between runs (projects_cache.dart); not for
  /// the 项目名册 itself, which has the memory files in it.
  Map<String, dynamic> toJson() => {
        'name': name,
        'title': title,
        'code': [for (final c in code) c.toJson()],
        'notes': notes,
        'memory_files': memoryFiles,
        'archived': archived,
      };
}

/// One host as the 项目 page offers it.
class ProjectHost {
  /// '' for this computer.
  final String nodeId;
  final String name;
  final String role;
  final bool online;
  final bool self;

  const ProjectHost({
    required this.nodeId,
    required this.name,
    this.role = 'secondary',
    this.online = false,
    this.self = false,
  });

  bool get isPrimary => role == 'primary';

  Map<String, dynamic> toJson() => {
        'node_id': nodeId,
        'name': name,
        'role': role,
        'online': online,
        'self': self,
      };

  factory ProjectHost.fromJson(Map<String, dynamic> j) => ProjectHost(
        nodeId: j['node_id']?.toString() ?? '',
        name: j['name']?.toString() ?? '',
        role: j['role']?.toString() ?? 'secondary',
        online: j['online'] == true,
        self: j['self'] == true,
      );
}

/// Where one host keeps project folders: name → folder.
class HostFolders {
  final String root;
  final Map<String, String> folders;
  const HostFolders({this.root = '', this.folders = const {}});

  Map<String, dynamic> toJson() => {'root': root, 'folders': folders};

  factory HostFolders.fromJson(Map<String, dynamic> j) => HostFolders(
        root: j['root']?.toString() ?? '',
        folders: {
          for (final e in ((j['folders'] as Map?) ?? const {}).entries)
            e.key.toString(): e.value.toString()
        },
      );
}

/// The Claude account rwc's conversations run on, on one host.
class ClaudeLogin {
  /// False when they use Claude Code's own login on that host.
  final bool hasToken;
  final String label;
  final DateTime? createdAt;
  final DateTime? expiresAt;
  final ClaudeLoginPending? pending;

  const ClaudeLogin({
    this.hasToken = false,
    this.label = '',
    this.createdAt,
    this.expiresAt,
    this.pending,
  });

  factory ClaudeLogin.fromJson(Map<String, dynamic> j) => ClaudeLogin(
        hasToken: j['has_token'] == true,
        label: j['label']?.toString() ?? '',
        createdAt:
            DateTime.tryParse(j['created_at']?.toString() ?? '')?.toLocal(),
        expiresAt:
            DateTime.tryParse(j['expires_at']?.toString() ?? '')?.toLocal(),
        pending: j['pending'] is Map
            ? ClaudeLoginPending.fromJson((j['pending'] as Map).cast())
            : null,
      );
}

/// A login waiting for the code from its link.
class ClaudeLoginPending {
  final String id;
  final String url;
  const ClaudeLoginPending({required this.id, required this.url});

  factory ClaudeLoginPending.fromJson(Map<String, dynamic> j) =>
      ClaudeLoginPending(
          id: j['id']?.toString() ?? '', url: j['url']?.toString() ?? '');
}

List<RegistryProject> parseRegistry(Map<String, dynamic> j) => [
      for (final p in (j['projects'] as List<dynamic>? ?? const []))
        if (p is Map) RegistryProject.fromJson(p.cast())
    ];
