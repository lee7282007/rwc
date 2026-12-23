// 应用: small web pages that take a tab. The node stores them (/api/apps)
// and AI tools write them over MCP; the phone downloads a version, serves it
// to a WebView from loopback and answers its window.rwc calls.
// See docs/superpowers/specs/2026-11-07-app-platform-design.md.

/// The bridge version this phone speaks; the node's apps.API.
const int appBridgeApi = 1;

/// The phone's own tabs, as a layout names them. 我的 is always last and is
/// never in a layout.
const String workTab = 'builtin:work';
const String photosTab = 'builtin:photos';
const String audioTab = 'builtin:audio';
const String meTab = 'builtin:me';
const String docsTab = 'builtin:docs';
const List<String> builtinTabs = [workTab, photosTab, audioTab, docsTab];
const List<String> defaultTabs = [workTab, photosTab, audioTab, docsTab];

/// "app:local.vocab" → "local.vocab"; null for a builtin tab.
String? appIdOfTab(String tab) =>
    tab.startsWith('app:') ? tab.substring(4) : null;

/// What the owner is asked to agree to, said plainly.
String describeGrant(String grant) {
  if (grant.startsWith('net:')) return '访问 ${grant.substring(4)}';
  return switch (grant) {
    'memo.read' => '读你的备忘录',
    'memo.write' => '往你的备忘录里加待办',
    _ => grant,
  };
}

List<String> _strings(Object? v) =>
    [for (final x in (v as List<dynamic>? ?? const [])) x.toString()];

class AppManifest {
  final String id;
  final String name;
  final String version;
  final String entry;
  final String icon;
  final String description;
  final String author;
  final List<String> permissions;
  final List<String> network;

  const AppManifest({
    required this.id,
    required this.name,
    required this.version,
    this.entry = 'index.html',
    this.icon = '',
    this.description = '',
    this.author = '',
    this.permissions = const [],
    this.network = const [],
  });

  factory AppManifest.fromJson(Map<String, dynamic> j) => AppManifest(
        id: j['id'] as String? ?? '',
        name: j['name'] as String? ?? '',
        version: j['version'] as String? ?? '',
        entry: (j['entry'] as String?)?.isNotEmpty == true
            ? j['entry'] as String
            : 'index.html',
        icon: j['icon'] as String? ?? '',
        description: j['description'] as String? ?? '',
        author: j['author'] as String? ?? '',
        permissions: _strings(j['permissions']),
        network: _strings(j['network']),
      );

  Map<String, dynamic> toJson() => {
        'id': id,
        'name': name,
        'version': version,
        'entry': entry,
        'icon': icon,
        'description': description,
        'author': author,
        'permissions': permissions,
        'network': network,
      };
}

/// A version that waits on the owner's agreement.
class AppPending {
  final int rev;
  final AppManifest manifest;
  final List<String> needs;
  final String createdBy;

  const AppPending({
    required this.rev,
    required this.manifest,
    required this.needs,
    this.createdBy = '',
  });

  factory AppPending.fromJson(Map<String, dynamic> j) => AppPending(
        rev: (j['rev'] as num?)?.toInt() ?? 0,
        manifest: AppManifest.fromJson(
            (j['manifest'] as Map? ?? const {}).cast<String, dynamic>()),
        needs: _strings(j['needs']),
        createdBy: j['created_by'] as String? ?? '',
      );

  Map<String, dynamic> toJson() => {
        'rev': rev,
        'manifest': manifest.toJson(),
        'needs': needs,
        'created_by': createdBy,
      };
}

class InstalledApp {
  final String id;
  final String source;
  final bool enabled;

  /// The version the phone runs; 0 while none has been agreed to.
  final int rev;
  final int latestRev;
  final AppManifest? manifest;
  final List<String> granted;
  final AppPending? pending;

  const InstalledApp({
    required this.id,
    this.source = 'local',
    this.enabled = true,
    this.rev = 0,
    this.latestRev = 0,
    this.manifest,
    this.granted = const [],
    this.pending,
  });

  /// It has a version to run, and is on.
  bool get runnable => enabled && rev > 0 && manifest != null;

  /// The name to show: the running version's, else the waiting one's.
  String get name => manifest?.name ?? pending?.manifest.name ?? id;

  factory InstalledApp.fromJson(Map<String, dynamic> j) => InstalledApp(
        id: j['id'] as String? ?? '',
        source: j['source'] as String? ?? 'local',
        enabled: j['enabled'] as bool? ?? true,
        rev: (j['rev'] as num?)?.toInt() ?? 0,
        latestRev: (j['latest_rev'] as num?)?.toInt() ?? 0,
        manifest: j['manifest'] is Map
            ? AppManifest.fromJson((j['manifest'] as Map).cast())
            : null,
        granted: _strings(j['granted']),
        pending: j['pending'] is Map
            ? AppPending.fromJson((j['pending'] as Map).cast())
            : null,
      );

  Map<String, dynamic> toJson() => {
        'id': id,
        'source': source,
        'enabled': enabled,
        'rev': rev,
        'latest_rev': latestRev,
        if (manifest != null) 'manifest': manifest!.toJson(),
        'granted': granted,
        if (pending != null) 'pending': pending!.toJson(),
      };
}

class AppFileEntry {
  final String path;
  final String sha256;
  final int size;

  const AppFileEntry(
      {required this.path, required this.sha256, required this.size});

  factory AppFileEntry.fromJson(Map<String, dynamic> j) => AppFileEntry(
        path: j['path'] as String? ?? '',
        sha256: j['sha256'] as String? ?? '',
        size: (j['size'] as num?)?.toInt() ?? 0,
      );
}

/// The owner's apps and tab layout, as last read from the node.
class AppsSnapshot {
  final List<InstalledApp> apps;
  final List<String> tabs;

  const AppsSnapshot({this.apps = const [], this.tabs = defaultTabs});

  InstalledApp? app(String id) {
    for (final a in apps) {
      if (a.id == id) return a;
    }
    return null;
  }

  factory AppsSnapshot.fromJson(Map<String, dynamic> j) => AppsSnapshot(
        apps: [
          for (final a in (j['apps'] as List<dynamic>? ?? const []))
            InstalledApp.fromJson((a as Map).cast())
        ],
        tabs: _strings(j['tabs']),
      );

  Map<String, dynamic> toJson() => {
        'apps': [for (final a in apps) a.toJson()],
        'tabs': tabs,
      };
}

/// The tabs to show, 我的 last: the layout's builtin tabs and the apps in
/// it that are installed and on. An app whose version waits on the owner
/// keeps its tab (the tab asks). An empty result falls back to the default.
List<String> resolveTabs(AppsSnapshot? s) {
  final out = <String>[];
  for (final t in s?.tabs ?? defaultTabs) {
    if (out.contains(t)) continue;
    final id = appIdOfTab(t);
    if (id == null) {
      if (builtinTabs.contains(t)) out.add(t);
      continue;
    }
    final app = s?.app(id);
    if (app != null && app.enabled && (app.rev > 0 || app.pending != null)) {
      out.add(t);
    }
  }
  if (out.isEmpty) out.addAll(defaultTabs);
  return [...out.take(4), meTab];
}
