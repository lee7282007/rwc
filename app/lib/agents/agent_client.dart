import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:uuid/uuid.dart';

import '../services/connection_service.dart';
import '../services/node_credentials.dart';
import 'agent_files.dart';
import 'agent_models.dart';

/// A refused agent request: code is the node's (operate_disabled, not_owner,
/// unauthorized, not_live, no_such_request, provider_missing, bad_request,
/// not_found), or offline / unsupported on the phone's side.
class AgentsException implements Exception {
  final String code;
  final String message;
  const AgentsException(this.code, this.message);

  @override
  String toString() => message;
}

/// The node's /api/agents.
abstract class AgentsStore {
  /// With [wait] > 0, answers once something changed after [since].
  Future<AgentsSnapshot> snapshot({int since = -1, int wait = 0});
  Future<List<AgentProject>> projects();
  Future<AgentThread> create(
      {required String cwd,
      required String text,
      String mode = 'auto',
      String model = '',
      String effort = '',
      List<AgentAttachment> files = const []});

  /// How hard conversation [id] thinks from its next turn ('' is the
  /// default).
  Future<AgentThread> setEffort(String id, String effort);

  /// Puts conversation [id] on [model] ('' is Claude Code's default), from
  /// its next turn.
  Future<AgentThread> setModel(String id, String model);

  /// Hands conversation [id] to [host] to go on there; it says how that
  /// went, and points at the new one when it is there.
  Future<void> moveTo(String id, String host);

  /// Entries after [after]; with [wait] > 0, waits for one, or for the
  /// streaming text to move past [pv].
  Future<AgentView> view(String id, {int after = 0, int pv = -1, int wait = 0});
  Future<AgentThread> send(String id, String text,
      {List<AgentAttachment> files = const []});

  /// A file sent in conversation [id].
  Future<Uint8List> file(String id, String name);

  /// The slash commands conversation [id]'s Claude Code offers.
  Future<List<AgentCommand>> commands(String id);

  /// The files and folders of conversation [id]'s project that go with
  /// [query], best first; folders end in /.
  Future<List<String>> paths(String id, String query);
  Future<AgentThread> interrupt(String id);
  Future<AgentThread> respond(String id, String requestId,
      {required bool allow, String message = '', bool always = false});
  Future<AgentThread> setMode(String id, String mode);
  Future<AgentThread> rename(String id, String title);
  Future<AgentThread> stop(String id);

  /// Files the conversation away, or brings it back; a running one is
  /// stopped first.
  Future<AgentThread> archive(String id, bool archived);

  /// Removes the conversation from rwc (stopping it first).
  Future<void> delete(String id);

  /// What turn [cp] changed; [againstCurrent], what going back to
  /// checkpoint [cp] would change now.
  Future<AgentCheckpointDiff> checkpointDiff(String id, int cp,
      {bool againstCurrent = false});

  /// Goes back to checkpoint [cp]: the files, the conversation, or both.
  Future<AgentThread> rewind(String id, int cp,
      {required bool files, required bool conversation});

  /// Takes the rewind at [seq] back.
  Future<AgentThread> undoRewind(String id, int seq);

  /// Claude Code conversations on the computer started outside rwc.
  Future<List<AgentDiskSession>> sessions();

  /// One of them; with [wait] > 0, waits for its transcript to move past
  /// [since] bytes.
  Future<AgentSessionView> session(String id, {int since = -1, int wait = 0});

  /// Carries one on in rwc: the thread that resumes it on the computer.
  /// Refused with active_elsewhere while it is still being written, unless
  /// [force].
  Future<AgentThread> continueSession(String id, {bool force = false});
}

String newCommandId() => const Uuid().v4();

/// A store whose connections can be dropped and opened afresh. When the app
/// goes to the background iOS cuts its connections without telling it; the
/// next request would go out on that dead pooled connection and hang until
/// it timed out (45 s), which showed as 「连不上这台电脑」 for about a minute
/// after coming back.
abstract interface class AgentsConnections {
  void resetConnections();
}

class AgentsClient implements AgentsStore, AgentsConnections {
  AgentsClient(String serverUrl, {String? deviceId})
      : _dio = Dio(BaseOptions(
          baseUrl: serverUrl,
          connectTimeout: const Duration(seconds: 10),
          // Long polls hold for up to 25 s.
          receiveTimeout: const Duration(seconds: 45),
          headers: {
            if (deviceId != null && deviceId.isNotEmpty)
              'X-Device-ID': deviceId,
          },
        )) {
    _dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      final token = await NodeCredentials.token();
      if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
        options.headers['Authorization'] = 'Bearer $token';
      }
      handler.next(options);
    }));
  }

  AgentsClient.withDio(this._dio);

  final Dio _dio;

  static String _seg(String id) => Uri.encodeComponent(id);

  @override
  void resetConnections() {
    final old = _dio.httpClientAdapter;
    _dio.httpClientAdapter = HttpClientAdapter();
    old.close(force: true);
  }

  Future<Map<String, dynamic>> _do(
      Future<Response<dynamic>> Function() call) async {
    try {
      final resp = await call();
      return (resp.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      throw agentsError(e);
    }
  }

  @override
  Future<AgentsSnapshot> snapshot({int since = -1, int wait = 0}) async =>
      AgentsSnapshot.fromJson(await _do(() => _dio.get('/api/agents',
              queryParameters: {
                if (wait > 0) 'wait': wait,
                if (wait > 0) 'since': since
              })));

  @override
  Future<List<AgentProject>> projects() async {
    final body = await _do(() => _dio.get('/api/agents/projects'));
    return [
      for (final p in (body['projects'] as List<dynamic>? ?? const []))
        if (p is Map) AgentProject.fromJson(p.cast())
    ];
  }

  static List<Map<String, String>> _files(List<AgentAttachment> files) => [
        for (final f in files) {'name': f.name, 'data': base64Encode(f.bytes)}
      ];

  /// Room for files to go over a slow connection.
  static Options? _sending(List<AgentAttachment> files) => files.isEmpty
      ? null
      : Options(
          sendTimeout: const Duration(minutes: 5),
          receiveTimeout: const Duration(minutes: 2));

  @override
  Future<AgentThread> create(
          {required String cwd,
          required String text,
          String mode = 'auto',
          String model = '',
          String effort = '',
          List<AgentAttachment> files = const []}) async =>
      AgentThread.fromJson(await _do(() => _dio.post('/api/agents/threads',
          data: {
            'command_id': newCommandId(),
            'cwd': cwd,
            'text': text,
            'mode': mode,
            if (model.isNotEmpty) 'model': model,
            if (effort.isNotEmpty) 'effort': effort,
            if (files.isNotEmpty) 'files': _files(files),
          },
          options: _sending(files))));

  @override
  Future<AgentView> view(String id,
          {int after = 0, int pv = -1, int wait = 0}) async =>
      AgentView.fromJson(await _do(() => _dio.get(
          '/api/agents/threads/${_seg(id)}',
          queryParameters: {
            'after': after,
            'pv': pv,
            if (wait > 0) 'wait': wait
          },
          // The node answers by the end of the wait: a connection that
          // has said nothing for longer is gone.
          options: wait > 0
              ? Options(receiveTimeout: Duration(seconds: wait + 8))
              : null)));

  @override
  Future<AgentThread> send(String id, String text,
      {List<AgentAttachment> files = const []}) async {
    // One id for every retry of this message, so a resend after a dropped
    // connection is not taken as a second message.
    final cmd = newCommandId();
    return AgentThread.fromJson(
        await _do(() => _dio.post('/api/agents/threads/${_seg(id)}/messages',
            data: {
              'command_id': cmd,
              'text': text,
              if (files.isNotEmpty) 'files': _files(files),
            },
            options: _sending(files))));
  }

  @override
  Future<Uint8List> file(String id, String name) async {
    try {
      final resp = await _dio.get<List<int>>(
          '/api/agents/threads/${_seg(id)}/files/${_seg(name)}',
          options: Options(responseType: ResponseType.bytes));
      return Uint8List.fromList(resp.data ?? const []);
    } on DioException catch (e) {
      throw agentsError(e);
    }
  }

  @override
  Future<List<AgentCommand>> commands(String id) async {
    final body =
        await _do(() => _dio.get('/api/agents/threads/${_seg(id)}/commands'));
    return [
      for (final c in (body['commands'] as List<dynamic>? ?? const []))
        if (c is Map) AgentCommand.fromJson(c.cast())
    ];
  }

  @override
  Future<List<String>> paths(String id, String query) async {
    final body = await _do(() => _dio.get(
        '/api/agents/threads/${_seg(id)}/paths',
        queryParameters: {'q': query}));
    return [
      for (final p in (body['paths'] as List<dynamic>? ?? const []))
        if (p is String) p
    ];
  }

  @override
  Future<AgentThread> interrupt(String id) async => AgentThread.fromJson(
      await _do(() => _dio.post('/api/agents/threads/${_seg(id)}/interrupt')));

  @override
  Future<AgentThread> respond(String id, String requestId,
          {required bool allow,
          String message = '',
          bool always = false}) async =>
      AgentThread.fromJson(await _do(() => _dio.post(
              '/api/agents/threads/${_seg(id)}/requests/${_seg(requestId)}',
              data: {
                'allow': allow,
                'message': message,
                if (always) 'always': true
              })));

  @override
  Future<AgentThread> setMode(String id, String mode) async =>
      AgentThread.fromJson(await _do(() => _dio
          .put('/api/agents/threads/${_seg(id)}/mode', data: {'mode': mode})));

  @override
  Future<AgentThread> rename(String id, String title) async =>
      AgentThread.fromJson(await _do(() => _dio.put(
          '/api/agents/threads/${_seg(id)}/title',
          data: {'title': title})));

  @override
  Future<AgentThread> setEffort(String id, String effort) async =>
      AgentThread.fromJson(await _do(() => _dio.put(
          '/api/agents/threads/${_seg(id)}/effort',
          data: {'effort': effort})));

  @override
  Future<AgentThread> setModel(String id, String model) async =>
      AgentThread.fromJson(await _do(() => _dio.put(
          '/api/agents/threads/${_seg(id)}/model',
          data: {'model': model})));

  @override
  Future<void> moveTo(String id, String host) async {
    try {
      await _dio
          .post('/api/agents/threads/${_seg(id)}/move', data: {'host': host});
    } on DioException catch (e) {
      throw agentsError(e);
    }
  }

  @override
  Future<void> delete(String id) async {
    await _do(() => _dio.delete('/api/agents/threads/${_seg(id)}'));
  }

  @override
  Future<AgentThread> archive(String id, bool archived) async =>
      AgentThread.fromJson(await _do(() => _dio.put(
          '/api/agents/threads/${_seg(id)}/archived',
          data: {'archived': archived})));

  @override
  Future<AgentThread> stop(String id) async => AgentThread.fromJson(
      await _do(() => _dio.post('/api/agents/threads/${_seg(id)}/stop')));

  @override
  Future<AgentCheckpointDiff> checkpointDiff(String id, int cp,
          {bool againstCurrent = false}) async =>
      AgentCheckpointDiff.fromJson(await _do(() => _dio.get(
          '/api/agents/threads/${_seg(id)}/checkpoints/$cp/diff',
          queryParameters: {if (againstCurrent) 'against': 'current'},
          options: againstCurrent ? _slow : null)));

  /// Room for work on the folder on the node: a snapshot of it, putting it
  /// back, and pulling and pushing it around that, each up to a minute or
  /// more.
  static final Options _slow =
      Options(receiveTimeout: const Duration(minutes: 2));

  @override
  Future<AgentThread> rewind(String id, int cp,
      {required bool files, required bool conversation}) async {
    final cmd = newCommandId();
    return AgentThread.fromJson(
        await _do(() => _dio.post('/api/agents/threads/${_seg(id)}/rewind',
            data: {
              'command_id': cmd,
              'cp': cp,
              'files': files,
              'conversation': conversation,
            },
            options: _slow)));
  }

  @override
  Future<AgentThread> undoRewind(String id, int seq) async {
    final cmd = newCommandId();
    return AgentThread.fromJson(await _do(() => _dio.post(
        '/api/agents/threads/${_seg(id)}/rewind/$seq/undo',
        data: {'command_id': cmd},
        options: _slow)));
  }

  @override
  Future<List<AgentDiskSession>> sessions() async {
    final body = await _do(() => _dio.get('/api/agents/sessions'));
    return [
      for (final s in (body['sessions'] as List<dynamic>? ?? const []))
        if (s is Map) AgentDiskSession.fromJson(s.cast())
    ];
  }

  @override
  Future<AgentSessionView> session(String id,
          {int since = -1, int wait = 0}) async =>
      AgentSessionView.fromJson(await _do(() => _dio
              .get('/api/agents/sessions/${_seg(id)}', queryParameters: {
            if (wait > 0) 'wait': wait,
            if (wait > 0) 'since': since
          })));

  @override
  Future<AgentThread> continueSession(String id, {bool force = false}) async =>
      AgentThread.fromJson(await _do(() => _dio.post(
          '/api/agents/sessions/${_seg(id)}/continue',
          data: {'force': force})));
}

AgentsException agentsError(DioException e) {
  final status = e.response?.statusCode;
  final data = e.response?.data;
  if (data is Map && data['error'] is String) {
    return AgentsException(
        data['code']?.toString() ?? 'internal', data['error'] as String);
  }
  // A route the node does not know: its rwc is older than this
  // screen (AI itself may well work there). A thread it does not know
  // comes back with an error body, above.
  if (status == 404) {
    return const AgentsException(
        'unsupported', '这台电脑上的 rwc 版本太旧，还不支持这个操作，请先更新它');
  }
  if (status != null) return AgentsException('internal', '节点返回 $status');
  return const AgentsException('offline', '连不上这台电脑');
}

String agentsErrorText(Object e) =>
    e is AgentsException ? e.message : e.toString();

/// The paired node's AI, or null before pairing.
Future<AgentsStore?> pairedAgentsStore() async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) return null;
  return AgentsClient(url, deviceId: await conn.getDeviceId());
}
