import 'package:dio/dio.dart';

import 'mesh_models.dart';

/// A refused 主机互联 request, with the node's message.
class MeshException implements Exception {
  final String code;
  final String message;
  const MeshException(this.code, this.message);

  @override
  String toString() => message;
}

MeshException meshError(DioException e) {
  final status = e.response?.statusCode;
  final data = e.response?.data;
  if (data is Map && data['error'] is String) {
    return MeshException(
        data['code']?.toString() ?? 'internal', data['error'] as String);
  }
  if (status == 404) {
    return const MeshException('unsupported', '这台电脑上的 rwc 还不支持主机互联，请先更新');
  }
  if (status != null) return MeshException('internal', '返回了 $status');
  return const MeshException('offline', '连不上这台电脑的 rwc');
}

/// This computer's node, as its own desktop app talks to it. 主机互联 is
/// for computers and servers only; the phone has no part in it.
abstract class MeshNodeApi {
  Future<MeshStatus> status();
  Future<MeshStatus> update(MeshSettings settings);
  Future<bool> sshConfigInstalled();
  Future<bool> setSSHConfig(bool install);

  /// A server that asked to join with a code (`rwc-server mesh up
  /// --code`): which machine it is, then approve or decline it with this
  /// computer's account.
  Future<MeshJoinRequest> lookupJoin(String code);
  Future<void> answerJoin(String code, {required bool approve});

  /// Makes a host of the account (this computer when [nodeId] is empty)
  /// its 主节点: main backup, databases and analysis.
  Future<void> setPrimary({String nodeId = ''});

  /// 远程桌面: this computer's side, and another host's screen offered on
  /// a local port for the system's viewer.
  Future<MeshDesktopInfo> desktopInfo();
  Future<MeshDesktopSession> openDesktop(String host);

  /// RustDesk on this computer. [setupRustDesk] installs it, and with
  /// [serve] sets it up for the other hosts; the system asks the owner
  /// for administrator rights once, so it waits on them.
  Future<MeshRustDesk> rustDesk();
  Future<MeshRustDesk> setupRustDesk({required bool serve});
}

class MeshNodeClient implements MeshNodeApi {
  MeshNodeClient(String baseUrl, {String? localToken})
      : _dio = Dio(BaseOptions(
          baseUrl: baseUrl,
          connectTimeout: const Duration(seconds: 5),
          receiveTimeout: const Duration(seconds: 15),
          headers: {
            if (localToken != null && localToken.isNotEmpty)
              'X-Local-Token': localToken,
          },
        ));

  MeshNodeClient.withDio(this._dio);

  final Dio _dio;

  Future<Map<String, dynamic>> _do(
      Future<Response<dynamic>> Function() call) async {
    try {
      final resp = await call();
      return (resp.data as Map).cast<String, dynamic>();
    } on DioException catch (e) {
      throw meshError(e);
    }
  }

  @override
  Future<MeshStatus> status() async =>
      MeshStatus.fromJson(await _do(() => _dio.get('/api/mesh/status')));

  @override
  Future<MeshStatus> update(MeshSettings settings) async => MeshStatus.fromJson(
      await _do(() => _dio.put('/api/mesh/settings', data: settings.toJson())));

  @override
  Future<bool> sshConfigInstalled() async =>
      (await _do(() => _dio.get('/api/mesh/ssh-config')))['installed'] == true;

  @override
  Future<bool> setSSHConfig(bool install) async =>
      (await _do(() => _dio.post('/api/mesh/ssh-config',
          data: {'install': install})))['installed'] ==
      true;

  @override
  Future<MeshJoinRequest> lookupJoin(String code) async =>
      MeshJoinRequest.fromJson(await _do(
          () => _dio.get('/api/mesh/join', queryParameters: {'code': code})));

  @override
  Future<void> answerJoin(String code, {required bool approve}) async {
    await _do(() =>
        _dio.post('/api/mesh/join', data: {'code': code, 'approve': approve}));
  }

  @override
  Future<void> setPrimary({String nodeId = ''}) async {
    await _do(() => _dio.post('/api/mesh/primary', data: {'node_id': nodeId}));
  }

  @override
  Future<MeshDesktopInfo> desktopInfo() async =>
      MeshDesktopInfo.fromJson(await _do(() => _dio.get('/api/mesh/desktop')));

  // The node first checks that the far screen sharing answers, which over
  // the relay can take a while.
  @override
  Future<MeshDesktopSession> openDesktop(String host) async =>
      MeshDesktopSession.fromJson(await _do(() => _dio.post('/api/mesh/desktop',
          data: {'host': host},
          options: Options(receiveTimeout: const Duration(seconds: 60)))));

  @override
  Future<MeshRustDesk> rustDesk() async =>
      MeshRustDesk.fromJson(await _do(() => _dio.get('/api/mesh/rustdesk')));

  // Downloading, and the owner answering the administrator prompt, can
  // both take minutes.
  @override
  Future<MeshRustDesk> setupRustDesk({required bool serve}) async =>
      MeshRustDesk.fromJson(await _do(() => _dio.post('/api/mesh/rustdesk',
          data: {'serve': serve},
          options: Options(receiveTimeout: const Duration(minutes: 16)))));
}
