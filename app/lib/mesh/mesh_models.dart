// 主机互联: every rwc host of the account in one private network.

import 'dart:io' show Platform;

/// What 远程桌面's component is called on this computer: rwc's own
/// build of RustDesk on a Mac and on Windows, RustDesk's release on Linux.
String get remoteDeskName => _ownDesk ? '任我存远程桌面' : 'RustDesk（开源软件）';

/// The same, short: in titles and buttons.
String get remoteDeskShort => _ownDesk ? '任我存远程桌面' : 'RustDesk';

bool get _ownDesk => Platform.isMacOS || Platform.isWindows;

/// One other host, as this computer's node sees it.
class MeshPeer {
  final String nodeId;
  final String name; // mac-mini.pb
  final String ip4;
  final String os;
  final bool online;
  final bool ssh;

  /// rustdesk when it lets the account's hosts see its screen, else ''.
  final String desktop;

  /// direct, relay or '' (no way through right now).
  final String path;
  final String addr;
  final double latencyMs;

  /// primary (主节点: main backup, databases, analysis) or secondary (子节点).
  final String role;

  bool get isPrimary => role == 'primary';

  const MeshPeer({
    this.role = 'secondary',
    required this.nodeId,
    required this.name,
    required this.ip4,
    this.os = '',
    this.online = false,
    this.ssh = false,
    this.desktop = '',
    this.path = '',
    this.addr = '',
    this.latencyMs = 0,
  });

  factory MeshPeer.fromJson(Map<String, dynamic> j) => MeshPeer(
        nodeId: j['node_id']?.toString() ?? '',
        name: j['name']?.toString() ?? '',
        ip4: j['ip4']?.toString() ?? '',
        os: j['os']?.toString() ?? '',
        online: j['online'] == true,
        ssh: j['ssh'] == true,
        desktop: j['desktop']?.toString() ?? '',
        path: j['path']?.toString() ?? '',
        addr: j['addr']?.toString() ?? '',
        latencyMs: (j['latency_ms'] as num?)?.toDouble() ?? 0,
        role: j['role']?.toString() ?? 'secondary',
      );

  /// 直连 12ms / 中转 / 在线 / 离线
  String get routeLabel {
    if (path == 'direct') {
      return latencyMs > 0 ? '直连 ${latencyMs.round()}ms' : '直连';
    }
    if (path == 'relay') return '中转';
    return online ? '在线' : '离线';
  }
}

/// What the owner chose for this computer.
class MeshSettings {
  final bool enabled;
  final bool ssh;
  final List<int> ports;

  /// The account's other hosts may reach this computer's screen sharing.
  final bool desktop;

  /// The owner has been asked about SSH once already.
  final bool sshAsked;

  /// The owner has been asked about 远程桌面 once already.
  final bool desktopAsked;

  const MeshSettings(
      {this.enabled = false,
      this.ssh = false,
      this.ports = const [],
      this.desktop = false,
      this.sshAsked = false,
      this.desktopAsked = false});

  factory MeshSettings.fromJson(Map<String, dynamic>? j) => MeshSettings(
        enabled: j?['enabled'] == true,
        ssh: j?['ssh'] == true,
        desktop: j?['desktop'] == true,
        sshAsked: j?['ssh_asked'] == true,
        desktopAsked: j?['desktop_asked'] == true,
        ports: [
          for (final p in (j?['ports'] as List<dynamic>? ?? const []))
            if (p is num) p.toInt()
        ],
      );

  Map<String, dynamic> toJson() => {
        'enabled': enabled,
        'ssh': ssh,
        'ports': ports,
        'desktop': desktop,
        'ssh_asked': sshAsked,
        'desktop_asked': desktopAsked
      };

  MeshSettings copyWith(
          {bool? enabled,
          bool? ssh,
          List<int>? ports,
          bool? desktop,
          bool? sshAsked,
          bool? desktopAsked}) =>
      MeshSettings(
          enabled: enabled ?? this.enabled,
          ssh: ssh ?? this.ssh,
          ports: ports ?? this.ports,
          desktop: desktop ?? this.desktop,
          sshAsked: sshAsked ?? this.sshAsked,
          desktopAsked: desktopAsked ?? this.desktopAsked);
}

/// This computer's side of 远程桌面: whether the system's own screen
/// sharing is switched on for the other hosts to reach.
class MeshDesktopInfo {
  final bool allowed;

  /// rustdesk
  final String kind;
  final bool listening;

  /// Where to switch the system's screen sharing on.
  final String hint;

  const MeshDesktopInfo(
      {this.allowed = false,
      this.kind = 'rustdesk',
      this.listening = false,
      this.hint = ''});

  factory MeshDesktopInfo.fromJson(Map<String, dynamic> j) => MeshDesktopInfo(
        allowed: j['allowed'] == true,
        kind: j['kind']?.toString() ?? 'rustdesk',
        listening: j['listening'] == true,
        hint: j['hint']?.toString() ?? '',
      );
}

/// Another host's screen, offered on a 127.0.0.1 port of this computer.
class MeshDesktopSession {
  final String host; // mac-mini.pb

  /// rustdesk
  final String kind;
  final String address; // 127.0.0.1:53211
  final String url;

  /// For rustdesk: the far side's password, and RustDesk on this computer
  /// to open it with ("" when it is not installed here).
  final String password;
  final String viewer;

  const MeshDesktopSession(
      {required this.host,
      required this.kind,
      required this.address,
      required this.url,
      this.password = '',
      this.viewer = ''});

  factory MeshDesktopSession.fromJson(Map<String, dynamic> j) =>
      MeshDesktopSession(
        host: j['host']?.toString() ?? '',
        kind: j['kind']?.toString() ?? 'rustdesk',
        address: j['address']?.toString() ?? '',
        url: j['url']?.toString() ?? '',
        password: j['password']?.toString() ?? '',
        viewer: j['viewer']?.toString() ?? '',
      );
}

/// RustDesk on this computer, which carries 远程桌面's picture.
class MeshRustDesk {
  final String version;
  final bool installed;
  final String path;

  /// Set up for the account's other hosts to connect.
  final bool serving;

  /// Its direct access port answers.
  final bool listening;

  /// What the owner still has to allow by hand (a Mac's screen and
  /// keyboard permissions); "" when nothing.
  final String permissions;

  const MeshRustDesk(
      {this.version = '',
      this.installed = false,
      this.path = '',
      this.serving = false,
      this.listening = false,
      this.permissions = ''});

  factory MeshRustDesk.fromJson(Map<String, dynamic> j) => MeshRustDesk(
        version: j['version']?.toString() ?? '',
        installed: j['installed'] == true,
        path: j['path']?.toString() ?? '',
        serving: j['serving'] == true,
        listening: j['listening'] == true,
        permissions: j['permissions']?.toString() ?? '',
      );

  /// Ready for the other hosts: set up, and running.
  bool get ready => serving && listening;
}

/// This computer's place in the network.
class MeshStatus {
  /// off, starting, running, error
  final String state;
  final String error;
  final String name;
  final String ip4;
  final bool relay;
  final MeshSettings settings;
  final List<MeshPeer> peers;

  /// This computer: primary (主节点) or secondary (子节点).
  final String role;

  bool get isPrimary => role == 'primary';

  /// Whether the account has chosen a 主节点 at all.
  bool get hasPrimary => isPrimary || peers.any((p) => p.isPrimary);

  const MeshStatus({
    this.state = 'off',
    this.error = '',
    this.name = '',
    this.ip4 = '',
    this.relay = false,
    this.settings = const MeshSettings(),
    this.peers = const [],
    this.role = 'secondary',
  });

  factory MeshStatus.fromJson(Map<String, dynamic> j) => MeshStatus(
        state: j['state']?.toString() ?? 'off',
        error: j['error']?.toString() ?? '',
        name: j['name']?.toString() ?? '',
        ip4: j['ip4']?.toString() ?? '',
        relay: j['relay'] == true,
        role: j['role']?.toString() ?? 'secondary',
        settings: MeshSettings.fromJson((j['settings'] as Map?)?.cast()),
        peers: [
          for (final p in (j['peers'] as List<dynamic>? ?? const []))
            if (p is Map) MeshPeer.fromJson(p.cast())
        ],
      );

  bool get running => state == 'running';
}

/// A server asking to join, shown before the owner approves it.
class MeshJoinRequest {
  final String code;
  final String hostname;
  final String os;
  final String ip;

  const MeshJoinRequest(
      {required this.code, required this.hostname, this.os = '', this.ip = ''});

  factory MeshJoinRequest.fromJson(Map<String, dynamic> j) => MeshJoinRequest(
        code: j['code']?.toString() ?? '',
        hostname: j['hostname']?.toString() ?? '',
        os: j['os']?.toString() ?? '',
        ip: j['ip']?.toString() ?? '',
      );
}

String meshOsLabel(String os) {
  switch (os) {
    case 'darwin':
      return 'Mac';
    case 'windows':
      return 'Windows';
    case 'linux':
      return 'Linux';
    default:
      return os;
  }
}
