import 'package:dio/dio.dart';

import '../models/memo.dart';
import 'node_credentials.dart';

/// The node's own words when the 备忘录 plugin is switched off there
/// (code plugin_off): they say where to switch it on, where "连不上" would
/// send the owner looking at the network.
String? memoPluginOffMessage(Object e) {
  if (e is DioException) {
    final d = e.response?.data;
    if (d is Map && d['code'] == 'plugin_off') {
      final msg = d['error']?.toString() ?? '';
      return msg.isEmpty ? '备忘录插件没有打开' : msg;
    }
  }
  return null;
}

/// The 备忘录 on the node (/api/memos). AI tools on the owner's computers
/// work on the same items through the node's MCP tools.
abstract class MemoStore {
  Future<List<Memo>> list();
  Future<Memo> get(int id);
  Future<Memo> create(String text, {String assignee = ''});
  Future<Memo> setStatus(int id, MemoStatus status);
  Future<Memo> update(int id, {String? text, String? assignee});
  Future<void> delete(int id);
  Future<MemoLog> addLog(int id, String text);

  /// The AI tools that used the memo, most recently seen first.
  Future<List<MemoWorker>> workers();

  /// What one AI tool took or was given, its latest 30, with every note.
  Future<List<Memo>> feed(String worker);

  /// A done item, looked over and put away.
  Future<Memo> accept(int id);

  /// A done item sent back, saying what is still wrong.
  Future<Memo> reopen(int id, String reason);
}

class MemoClient implements MemoStore {
  MemoClient(String serverUrl, {String? deviceId})
      : this.withDio(_dioFor(serverUrl, deviceId));

  MemoClient.withDio(this._dio);

  final Dio _dio;

  static Dio _dioFor(String serverUrl, String? deviceId) {
    final dio = Dio(BaseOptions(
      baseUrl: serverUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(seconds: 30),
      headers: {
        if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
      },
    ));
    dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      final token = await NodeCredentials.token();
      if (token.isNotEmpty && !options.headers.containsKey('Authorization')) {
        options.headers['Authorization'] = 'Bearer $token';
      }
      handler.next(options);
    }));
    return dio;
  }

  static Memo _memo(Object? data) =>
      Memo.fromJson((data as Map).cast<String, dynamic>());

  @override
  Future<List<Memo>> list() async {
    final resp = await _dio.get('/api/memos');
    return [
      for (final m in ((resp.data as Map)['memos'] as List<dynamic>? ?? []))
        _memo(m)
    ];
  }

  @override
  Future<Memo> get(int id) async =>
      _memo((await _dio.get('/api/memos/$id')).data);

  @override
  Future<Memo> create(String text, {String assignee = ''}) async =>
      _memo((await _dio
              .post('/api/memos', data: {'text': text, 'assignee': assignee}))
          .data);

  @override
  Future<Memo> setStatus(int id, MemoStatus status) async => _memo(
      (await _dio.patch('/api/memos/$id', data: {'status': status.name})).data);

  @override
  Future<Memo> update(int id, {String? text, String? assignee}) async =>
      _memo((await _dio.patch('/api/memos/$id', data: {
        if (text != null) 'text': text,
        if (assignee != null) 'assignee': assignee,
      }))
          .data);

  @override
  Future<void> delete(int id) => _dio.delete('/api/memos/$id');

  @override
  Future<MemoLog> addLog(int id, String text) async => MemoLog.fromJson(
      ((await _dio.post('/api/memos/$id/logs', data: {'text': text})).data
              as Map)
          .cast<String, dynamic>());

  @override
  Future<List<MemoWorker>> workers() async {
    final resp = await _dio.get('/api/memo-workers');
    return [
      for (final w in ((resp.data as Map)['workers'] as List<dynamic>? ?? []))
        MemoWorker.fromJson((w as Map).cast<String, dynamic>())
    ];
  }

  @override
  Future<List<Memo>> feed(String worker) async {
    final resp = await _dio
        .get('/api/memos', queryParameters: {'worker': worker, 'logs': '1'});
    return [
      for (final m in ((resp.data as Map)['memos'] as List<dynamic>? ?? []))
        _memo(m)
    ];
  }

  @override
  Future<Memo> accept(int id) async =>
      _memo((await _dio.post('/api/memos/$id/accept')).data);

  @override
  Future<Memo> reopen(int id, String reason) async => _memo(
      (await _dio.post('/api/memos/$id/reopen', data: {'text': reason})).data);
}
