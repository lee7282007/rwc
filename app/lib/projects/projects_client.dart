import 'package:dio/dio.dart';

import '../agents/agent_client.dart';
import '../agents/agent_models.dart';
import '../mesh/mesh_client.dart';
import '../services/connection_service.dart';
import '../services/node_credentials.dart';
import 'kept_agents.dart';
import 'project_models.dart';

/// What the 项目 page needs from this computer's node. Other hosts are
/// reached through this node's /api/dispatch/hosts/:node proxy, so the
/// desktop only ever talks to its own node.
/// A conversation the 主节点 keeps, and the host it was on.
typedef KeptThread = ({String host, String project, AgentThread thread});

abstract class ProjectsApi {
  /// The 项目名册, read from [primary] (the 主节点): this node's own on the
  /// 主节点, through 主机互联 on a 子节点.
  Future<List<RegistryProject>> registry(ProjectHost primary);
  Future<List<ProjectHost>> hosts();
  Future<HostFolders> folders(ProjectHost host);
  AgentsStore agents(ProjectHost host);

  /// Every host's conversations as [primary] keeps them: what the lists
  /// show for a host that is offline.
  Future<List<KeptThread>> keptThreads(ProjectHost primary);

  /// A conversation [primary] keeps for [host], to read and to go on with
  /// elsewhere.
  AgentsStore kept(ProjectHost primary, String host);

  /// Claude 账号: each host logs in its own account.
  Future<ClaudeLogin> claudeLogin(ProjectHost host);
  Future<ClaudeLoginPending> startClaudeLogin(ProjectHost host);
  Future<ClaudeLogin> finishClaudeLogin(
    ProjectHost host,
    String id,
    String code,
    String label,
  );
  Future<void> cancelClaudeLogin(ProjectHost host, String id);
  Future<ClaudeLogin> logoutClaude(ProjectHost host);

  /// Asks the host's Claude Code for its account's quota now.
  Future<AgentHost> refreshQuota(ProjectHost host);

  /// Pulls the project folder [cwd] on [host] from the 主节点 now, before a
  /// conversation starts there; returns what changed, '' for nothing.
  Future<String> prepareProject(ProjectHost host, String cwd);

  /// Makes a new project on [primary] (the 主节点), in its project root in
  /// the backup folder, and adds it to the 项目名册.
  Future<RegistryProject> newProject(ProjectHost primary, String title);

  /// Has [host] pull the 项目名册 from the 主节点 now, so a project made a
  /// moment ago gets its folder there; returns the host's folders.
  Future<HostFolders> pullProjects(ProjectHost host);

  /// A short title for a new conversation that starts with [text], from
  /// [host]'s Claude Code: the host the conversation runs on.
  Future<String> summarizeTitle(ProjectHost host, String text);

  /// Gives project [name] in the 项目名册 on [primary] the title [title],
  /// leaving the rest of its entry as it is.
  Future<RegistryProject> retitleProject(
      ProjectHost primary, String name, String title);

  /// Archives project [name] on [primary], or brings it back, leaving the
  /// rest of its entry as it is.
  Future<RegistryProject> archiveProject(
      ProjectHost primary, String name, bool archived);
}

class ProjectsClient implements ProjectsApi {
  ProjectsClient(this.serverUrl, {this.localToken})
      : deviceId = null,
        paired = false,
        _dio = _newDio(serverUrl, localToken: localToken);

  /// The phone's: its paired node, with the account's token, over the relay
  /// when away from home.
  ProjectsClient.paired(this.serverUrl, {this.deviceId})
      : localToken = null,
        paired = true,
        _dio = _newDio(serverUrl, paired: true, deviceId: deviceId);

  final String serverUrl;
  final String? localToken;
  final String? deviceId;
  final bool paired;
  final Dio _dio;

  static Dio _newDio(
    String baseUrl, {
    String? localToken,
    bool paired = false,
    String? deviceId,
  }) {
    final dio = Dio(
      BaseOptions(
        baseUrl: baseUrl,
        connectTimeout: const Duration(seconds: 10),
        // Conversation long polls hold for up to 25 s.
        receiveTimeout: const Duration(seconds: 45),
        // A redirect here could land on this computer's own /api/agents and
        // show its conversations under another host: fail instead.
        followRedirects: false,
        headers: {
          if (localToken != null && localToken.isNotEmpty)
            'X-Local-Token': localToken,
          if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
        },
      ),
    );
    if (paired) {
      dio.interceptors
          .add(InterceptorsWrapper(onRequest: (options, handler) async {
        final token = await NodeCredentials.token();
        if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
          options.headers['Authorization'] = 'Bearer $token';
        }
        handler.next(options);
      }));
    }
    return dio;
  }

  static String _prefix(ProjectHost h) =>
      h.self ? '' : '/api/dispatch/hosts/${Uri.encodeComponent(h.nodeId)}';

  Future<Map<String, dynamic>> _get(String path) => _send(() => _dio.get(path));

  Future<Map<String, dynamic>> _send(Future<Response> Function() req) async {
    try {
      final resp = await req();
      return (resp.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      throw agentsError(e);
    }
  }

  @override
  Future<List<RegistryProject>> registry(ProjectHost primary) async =>
      parseRegistry(
          await _get('${_prefix(primary)}/api/agents/project-registry'));

  @override
  Future<List<ProjectHost>> hosts() async {
    if (paired) {
      // 主机互联's own status is not relayed; this list is, without the
      // hosts' addresses.
      final body = await _get('/api/agents/hosts');
      return [
        for (final h in (body['hosts'] as List<dynamic>? ?? const []))
          if (h is Map)
            ProjectHost(
              nodeId: h['node_id']?.toString() ?? '',
              name: h['name']?.toString() ?? '',
              role: h['role']?.toString() ?? 'secondary',
              online: h['online'] == true,
              self: h['self'] == true,
            ),
      ];
    }
    final st = await MeshNodeClient(serverUrl, localToken: localToken).status();
    return [
      ProjectHost(
        nodeId: '',
        name: st.name.isEmpty ? '这台电脑' : st.name,
        role: st.role,
        online: true,
        self: true,
      ),
      for (final p in st.peers)
        ProjectHost(
          nodeId: p.nodeId,
          name: p.name,
          role: p.role,
          online: p.online,
        ),
    ];
  }

  @override
  Future<HostFolders> folders(ProjectHost host) async => HostFolders.fromJson(
        await _get('${_prefix(host)}/api/agents/project-folders'),
      );

  static String _login(ProjectHost h) =>
      '${_prefix(h)}/api/agents/claude-login';

  @override
  Future<ClaudeLogin> claudeLogin(ProjectHost host) async =>
      ClaudeLogin.fromJson(await _get(_login(host)));

  @override
  Future<ClaudeLoginPending> startClaudeLogin(ProjectHost host) async =>
      ClaudeLoginPending.fromJson(
        await _send(() => _dio.post('${_login(host)}/start')),
      );

  @override
  Future<ClaudeLogin> finishClaudeLogin(
    ProjectHost host,
    String id,
    String code,
    String label,
  ) async =>
      ClaudeLogin.fromJson(
        await _send(
          () => _dio.post(
            '${_login(host)}/finish',
            data: {'id': id, 'code': code, 'label': label},
          ),
        ),
      );

  @override
  Future<void> cancelClaudeLogin(ProjectHost host, String id) =>
      _send(() => _dio.post('${_login(host)}/cancel', data: {'id': id}));

  @override
  Future<ClaudeLogin> logoutClaude(ProjectHost host) async =>
      ClaudeLogin.fromJson(await _send(() => _dio.delete(_login(host))));

  @override
  Future<AgentHost> refreshQuota(ProjectHost host) async {
    final body = await _send(
      () => _dio.post(
        '${_prefix(host)}/api/agents/quota/refresh',
        options: Options(receiveTimeout: const Duration(minutes: 3)),
      ),
    );
    return AgentHost.fromJson((body['host'] as Map).cast());
  }

  @override
  Future<RegistryProject> newProject(ProjectHost primary, String title) async {
    final body = await _send(
      () => _dio.post(
        '${_prefix(primary)}/api/agents/project-new',
        data: {'title': title},
      ),
    );
    return RegistryProject.fromJson((body['project'] as Map).cast());
  }

  @override
  Future<String> summarizeTitle(ProjectHost host, String text) async {
    final body = await _send(
      () => _dio.post(
        '${_prefix(host)}/api/agents/project-title',
        data: {'text': text},
        options: Options(receiveTimeout: const Duration(minutes: 2)),
      ),
    );
    return body['title']?.toString() ?? '';
  }

  @override
  Future<RegistryProject> retitleProject(
          ProjectHost primary, String name, String title) =>
      _changeProject(primary, name, {'title': title});

  @override
  Future<RegistryProject> archiveProject(
          ProjectHost primary, String name, bool archived) =>
      _changeProject(primary, name, {'archived': archived});

  Future<RegistryProject> _changeProject(
      ProjectHost primary, String name, Map<String, dynamic> change) async {
    final reg = await _get('${_prefix(primary)}/api/agents/project-registry');
    Map<String, dynamic>? entry;
    for (final p in (reg['projects'] as List<dynamic>? ?? const [])) {
      if (p is Map && p['name'] == name) entry = p.cast<String, dynamic>();
    }
    if (entry == null) {
      throw AgentsException('not_found', '项目名册里没有 $name');
    }
    final body = await _send(
      () => _dio.put(
        '${_prefix(primary)}/api/agents/project-registry/'
        '${Uri.encodeComponent(name)}',
        data: {...entry!, ...change}..remove('memory'),
      ),
    );
    return RegistryProject.fromJson(body);
  }

  @override
  Future<HostFolders> pullProjects(ProjectHost host) async =>
      HostFolders.fromJson(
        await _send(
            () => _dio.post('${_prefix(host)}/api/agents/project-pull')),
      );

  @override
  Future<String> prepareProject(ProjectHost host, String cwd) async {
    // A first pull of a big project takes a while over 主机互联.
    final body = await _send(
      () => _dio.post(
        '${_prefix(host)}/api/agents/project-prepare',
        data: {'cwd': cwd},
        options: Options(receiveTimeout: const Duration(hours: 2)),
      ),
    );
    return body['note']?.toString() ?? '';
  }

  @override
  Future<List<KeptThread>> keptThreads(ProjectHost primary) async {
    final body = await _get('${_prefix(primary)}/api/agents/store');
    return [
      for (final e in (body['threads'] as List<dynamic>? ?? const []))
        if (e is Map)
          (
            host: e['host']?.toString() ?? '',
            project: e['project']?.toString() ?? '',
            thread: AgentThread.fromJson((e['thread'] as Map).cast()),
          ),
    ];
  }

  @override
  AgentsStore kept(ProjectHost primary, String host) =>
      KeptAgents(_dio, _prefix(primary), host);

  @override
  AgentsStore agents(ProjectHost host) =>
      AgentsClient.withDio(_newDio('$serverUrl${_prefix(host)}',
          localToken: localToken, paired: paired, deviceId: deviceId));
}

/// The phone's 项目, on its paired node; null before it is paired.
Future<ProjectsApi?> pairedProjectsApi() async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) return null;
  return ProjectsClient.paired(url, deviceId: await conn.getDeviceId());
}
