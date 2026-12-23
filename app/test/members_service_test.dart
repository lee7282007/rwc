import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:rwc_app/services/members_service.dart';

const _roster = {
  'members': [
    {
      'user_id': 'u-owner',
      'role': 'owner',
      'nickname': '',
      'phone': '138****0001'
    },
    {
      'user_id': 'u-kid',
      'role': 'member',
      'nickname': '小明',
      'phone': '139****0002'
    },
  ],
  'invites': [
    {'phone': '137****0003', 'raw_phone': '13700000003'},
  ],
};

MembersService _service(MockClient client,
        {String token = 'tok', Future<bool> Function()? refresh}) =>
    MembersService(
      registryUrl: 'https://reg.test',
      client: client,
      token: () async => token,
      refresh: refresh ?? () async => false,
    );

void main() {
  test('reads the roster with the account token as the console cookie',
      () async {
    late http.Request seen;
    final s = _service(MockClient((req) async {
      seen = req;
      return _res(jsonEncode(_roster), 200);
    }));

    final roster = await s.roster('node 1');

    expect(seen.method, 'GET');
    expect(seen.url.toString(),
        'https://reg.test/console/api/nodes/node%201/members');
    expect(seen.headers['Cookie'], 'pb_session=tok');
    expect(roster.members.map((m) => m.displayName), ['138****0001', '小明']);
    expect(roster.members.first.isOwner, isTrue);
    expect(roster.invites.single.rawPhone, '13700000003');
    expect(roster.hasOtherUsers, isTrue);
  });

  test('the owner alone has no other users yet', () {
    final roster = MemberRoster.fromJson({
      'members': [
        {'user_id': 'u', 'role': 'owner'}
      ],
      'invites': [],
    });
    expect(roster.hasOtherUsers, isFalse);
  });

  test('a member gets NotNodeOwner, not an error to show', () async {
    final s = _service(MockClient(
        (_) async => _res('{"error":"not the owner of this node"}', 403)));
    expect(s.roster('n'), throwsA(isA<NotNodeOwner>()));
  });

  test('an expired token is refreshed once and the request retried', () async {
    var calls = 0;
    var token = 'old';
    final s = MembersService(
      registryUrl: 'https://reg.test',
      token: () async => token,
      refresh: () async {
        token = 'new';
        return true;
      },
      client: MockClient((req) async {
        calls++;
        return req.headers['Cookie'] == 'pb_session=new'
            ? _res(jsonEncode(_roster), 200)
            : _res('{"error":"session expired"}', 401);
      }),
    );
    final roster = await s.roster('n');
    expect(calls, 2);
    expect(roster.members, hasLength(2));
  });

  test('invite tells a held invitation from someone who joined', () async {
    late Map<String, dynamic> body;
    final pending = _service(MockClient((req) async {
      body = jsonDecode(req.body) as Map<String, dynamic>;
      return _res('{"pending":true,"phone":"13700000003"}', 200);
    }));
    expect(await pending.invite('n', ' 137 0000 0003 '), InviteOutcome.pending);
    expect(body, {'phone': '137 0000 0003'});

    final joined = _service(
        MockClient((_) async => _res('{"user_id":"u2","role":"member"}', 200)));
    expect(await joined.invite('n', '13900000002'), InviteOutcome.joined);
  });

  test("the registry's Chinese errors reach the user, English ones do not",
      () async {
    final bad =
        _service(MockClient((_) async => _res('{"error":"手机号格式不对"}', 400)));
    expect(
        bad.invite('n', 'x'),
        throwsA(isA<MembersError>()
            .having((e) => e.message, 'message', '手机号格式不对')));

    final internal = _service(
        MockClient((_) async => _res('{"error":"invite failed"}', 500)));
    expect(
        internal.invite('n', '1'),
        throwsA(isA<MembersError>()
            .having((e) => e.message, 'message', '请求失败（500）')));
  });

  test('remove and cancel hit the member and invite routes', () async {
    final seen = <String>[];
    final s = _service(MockClient((req) async {
      seen.add('${req.method} ${req.url.path}');
      return _res('{}', 200);
    }));
    await s.remove('n', 'u-kid');
    await s.cancelInvite('n', '13700000003');
    expect(seen, [
      'DELETE /console/api/nodes/n/members/u-kid',
      'DELETE /console/api/nodes/n/invites/13700000003',
    ]);
  });

  test('no token: asks to log in without calling the registry', () async {
    var called = false;
    final s = _service(MockClient((_) async {
      called = true;
      return _res('{}', 200);
    }), token: '');
    expect(s.roster('n'), throwsA(isA<MembersError>()));
    await Future<void>.delayed(Duration.zero);
    expect(called, isFalse);
  });
}

/// A JSON reply as the registry sends it: UTF-8, with its charset.
http.Response _res(String body, int status) =>
    http.Response.bytes(utf8.encode(body), status,
        headers: {'content-type': 'application/json; charset=utf-8'});
