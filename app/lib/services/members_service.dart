import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;

import 'auth_service.dart';

/// 用户管理: the accounts that share one storage node, as the registry keeps them
/// (node_members). One node is one organization: its owner (管理员) invites and
/// removes, everyone else is a member.
///
/// The registry serves the roster on its console routes. Those read the same
/// access token the app holds, from the `pb_session` cookie, so the app sends
/// its own token that way and needs no new registry routes.
class NodeMember {
  final String userId;
  final String role;
  final String nickname;

  /// Masked by the registry (138****1234).
  final String phone;

  const NodeMember({
    required this.userId,
    required this.role,
    this.nickname = '',
    this.phone = '',
  });

  bool get isOwner => role == 'owner';

  String get displayName {
    if (nickname.isNotEmpty) return nickname;
    if (phone.isNotEmpty) return phone;
    return userId.length <= 8 ? userId : userId.substring(0, 8);
  }

  factory NodeMember.fromJson(Map<String, dynamic> j) => NodeMember(
        userId: j['user_id'] as String? ?? '',
        role: j['role'] as String? ?? '',
        nickname: j['nickname'] as String? ?? '',
        phone: j['phone'] as String? ?? '',
      );
}

/// An invitation held against a phone number that has not registered yet;
/// the registry turns it into a member when that number signs up.
class NodeInvite {
  /// Masked, for display.
  final String phone;

  /// As stored, the key to cancel it with.
  final String rawPhone;

  const NodeInvite({required this.phone, required this.rawPhone});

  factory NodeInvite.fromJson(Map<String, dynamic> j) => NodeInvite(
        phone: j['phone'] as String? ?? '',
        rawPhone: j['raw_phone'] as String? ?? '',
      );
}

class MemberRoster {
  final List<NodeMember> members;
  final List<NodeInvite> invites;

  const MemberRoster({this.members = const [], this.invites = const []});

  /// More than the owner alone: only then is there other users to look across.
  bool get hasOtherUsers => members.length > 1;

  factory MemberRoster.fromJson(Map<String, dynamic> j) => MemberRoster(
        members: [
          for (final m in (j['members'] as List? ?? const []))
            NodeMember.fromJson(m as Map<String, dynamic>),
        ],
        invites: [
          for (final i in (j['invites'] as List? ?? const []))
            NodeInvite.fromJson(i as Map<String, dynamic>),
        ],
      );
}

/// What an invitation came to.
enum InviteOutcome {
  /// The number already had an account: they are a user of this node now.
  joined,

  /// Not registered yet: held until that number signs up.
  pending,
}

/// The caller is a user of this node, not its owner, so the
/// roster is not theirs to read or change.
class NotNodeOwner implements Exception {
  const NotNodeOwner();
}

class MembersError implements Exception {
  final String message;
  const MembersError(this.message);
  @override
  String toString() => message;
}

class MembersService {
  MembersService({
    required this.registryUrl,
    http.Client? client,
    Future<String?> Function()? token,
    Future<bool> Function()? refresh,
  })  : _client = client ?? http.Client(),
        _token = token ?? (() => AuthService().getAccessToken()),
        _refresh =
            refresh ?? (() async => await AuthService().refresh() != null);

  final String registryUrl;
  final http.Client _client;
  final Future<String?> Function() _token;
  final Future<bool> Function() _refresh;

  String _nodePath(String nodeId) =>
      '/console/api/nodes/${Uri.encodeComponent(nodeId)}';

  Future<MemberRoster> roster(String nodeId) async {
    final resp = await _send('GET', '${_nodePath(nodeId)}/members');
    return MemberRoster.fromJson(_decode(resp));
  }

  Future<InviteOutcome> invite(String nodeId, String phone) async {
    final resp = await _send('POST', '${_nodePath(nodeId)}/members',
        body: {'phone': phone.trim()});
    final data = _decode(resp);
    return data['pending'] == true
        ? InviteOutcome.pending
        : InviteOutcome.joined;
  }

  Future<void> remove(String nodeId, String userId) async {
    await _send('DELETE',
        '${_nodePath(nodeId)}/members/${Uri.encodeComponent(userId)}');
  }

  Future<void> cancelInvite(String nodeId, String rawPhone) async {
    await _send('DELETE',
        '${_nodePath(nodeId)}/invites/${Uri.encodeComponent(rawPhone)}');
  }

  /// Sends one request with the account token, refreshing it once when the
  /// registry says it has expired.
  Future<http.Response> _send(String method, String path,
      {Map<String, dynamic>? body}) async {
    var resp = await _once(method, path, body);
    if (resp.statusCode == 401 && await _refresh()) {
      resp = await _once(method, path, body);
    }
    switch (resp.statusCode) {
      case 200:
        return resp;
      case 401:
        throw const MembersError('登录已过期，请重新登录');
      case 403:
        throw const NotNodeOwner();
    }
    var message = '请求失败（${resp.statusCode}）';
    try {
      final err = _decode(resp)['error'];
      // The registry answers in Chinese where the user can act on it
      // (手机号格式不对); its English errors are for logs.
      if (err is String && RegExp(r'[一-鿿]').hasMatch(err)) {
        message = err;
      }
    } catch (_) {}
    throw MembersError(message);
  }

  Future<http.Response> _once(
      String method, String path, Map<String, dynamic>? body) async {
    final token = await _token() ?? '';
    if (token.isEmpty) throw const MembersError('请先登录');
    final req = http.Request(method, Uri.parse('$registryUrl$path'))
      ..headers['Cookie'] = 'pb_session=$token'
      ..headers['Content-Type'] = 'application/json';
    if (body != null) req.body = jsonEncode(body);
    try {
      return await http.Response.fromStream(await _client.send(req));
    } catch (e) {
      debugPrint('MembersService $method $path: $e');
      throw const MembersError('连不上注册中心，请检查网络');
    }
  }

  static Map<String, dynamic> _decode(http.Response resp) {
    final data = jsonDecode(utf8.decode(resp.bodyBytes));
    return data is Map<String, dynamic> ? data : const {};
  }
}
