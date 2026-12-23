import 'dart:typed_data';

import 'package:dio/dio.dart';

import '../agents/agent_client.dart';
import '../agents/agent_files.dart';
import '../agents/agent_models.dart';

/// A conversation as the 主节点 keeps it while its host is offline: it
/// reads, and it can go on on another host (moveTo); nothing else, since
/// nothing runs it now.
class KeptAgents implements AgentsStore {
  KeptAgents(this._dio, this.prefix, this.host);

  final Dio _dio;

  /// The 主节点's path prefix ('' for this computer).
  final String prefix;

  /// The host it was on.
  final String host;

  static const _away = AgentsException('offline', '这台电脑不在线：在下面选一台在线的电脑接着做');

  String _at(String id) =>
      '$prefix/api/agents/store/${Uri.encodeComponent(host)}/${Uri.encodeComponent(id)}';

  Future<Map<String, dynamic>> _do(
      Future<Response<dynamic>> Function() call) async {
    try {
      final r = await call();
      return (r.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      throw agentsError(e);
    }
  }

  @override
  Future<AgentView> view(String id,
      {int after = 0, int pv = -1, int wait = 0}) async {
    // Nothing changes it while it is kept, but a move: look again now and
    // then rather than holding a request open.
    if (wait > 0) await Future<void>.delayed(const Duration(seconds: 4));
    final v = AgentView.fromJson(
        await _do(() => _dio.get(_at(id), queryParameters: {'after': after})));
    return AgentView(
        thread: v.thread.kept(v.thread.project),
        events: v.events,
        partial: v.partial);
  }

  @override
  Future<void> moveTo(String id, String to) async {
    await _do(() => _dio.post('${_at(id)}/move', data: {'host': to}));
  }

  @override
  Future<List<AgentCommand>> commands(String id) async => const [];

  @override
  Future<List<String>> paths(String id, String query) async => const [];

  @override
  Future<Uint8List> file(String id, String name) => throw _away;

  @override
  dynamic noSuchMethod(Invocation invocation) {
    if (invocation.isMethod) return Future<Never>.error(_away);
    return super.noSuchMethod(invocation);
  }
}
