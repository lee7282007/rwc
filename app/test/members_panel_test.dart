import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:rwc_app/services/members_service.dart';
import 'package:rwc_app/widgets/members_panel.dart';

/// A registry holding one node's users in memory.
class _Registry {
  final members = <Map<String, dynamic>>[
    {
      'user_id': 'me',
      'role': 'owner',
      'nickname': '爸爸',
      'phone': '138****0001'
    },
  ];
  final invites = <Map<String, dynamic>>[];
  int status = 200;

  MembersService service() => MembersService(
        registryUrl: 'https://reg.test',
        token: () async => 'tok',
        refresh: () async => false,
        client: MockClient((req) async {
          if (status != 200) return _res('{}', status);
          final path = req.url.path;
          if (req.method == 'GET') {
            return _res(
                jsonEncode({'members': members, 'invites': invites}), 200);
          }
          if (req.method == 'POST') {
            final phone = (jsonDecode(req.body) as Map)['phone'] as String;
            invites.add(
                {'phone': '${phone.substring(0, 3)}****', 'raw_phone': phone});
            return _res(jsonEncode({'pending': true, 'phone': phone}), 200);
          }
          if (path.contains('/members/')) {
            members.removeWhere((m) => path.endsWith('/${m['user_id']}'));
          } else if (path.contains('/invites/')) {
            invites.removeWhere((i) => path.endsWith('/${i['raw_phone']}'));
          }
          return _res('{}', 200);
        }),
      );
}

Future<void> _pump(WidgetTester tester, _Registry reg,
    {String? nodeId = 'n1'}) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: SingleChildScrollView(
        child: MembersPanel(
          nodeId: nodeId,
          service: reg.service(),
          myUserId: () async => 'me',
        ),
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('the owner sees the users, invites by phone and removes',
      (tester) async {
    final reg = _Registry()
      ..members.add(
          {'user_id': 'kid', 'role': 'member', 'nickname': '小明', 'phone': ''});
    await _pump(tester, reg);

    expect(find.text('爸爸（你）'), findsOneWidget);
    expect(find.text('管理员'), findsOneWidget);
    expect(find.text('小明'), findsOneWidget);
    expect(find.text(membersOwnerFootnote), findsOneWidget);
    // The owner's own row has no remove button.
    expect(find.byTooltip('移除'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('members-invite')));
    await tester.pumpAndSettle();
    await tester.enterText(
        find.byKey(const ValueKey('members-invite-phone')), '13700000003');
    await tester.tap(find.byKey(const ValueKey('members-invite-send')));
    await tester.pumpAndSettle();
    expect(find.text('已邀请 137****'), findsOneWidget);
    expect(find.textContaining('会自动加入'), findsOneWidget);

    await tester.tap(find.byTooltip('移除'));
    await tester.pumpAndSettle();
    expect(find.text('移除 小明？'), findsOneWidget);
    await tester.tap(find.text('移除').last);
    await tester.pumpAndSettle();
    expect(find.text('小明'), findsNothing);
    expect(reg.members, hasLength(1));
  });

  testWidgets('a member is told what the owner can and cannot see',
      (tester) async {
    final reg = _Registry()..status = 403;
    await _pump(tester, reg);

    expect(find.text(membersUserNotice), findsOneWidget);
    expect(find.byKey(const ValueKey('members-invite')), findsNothing);
  });

  testWidgets('without a backup server it says to pick one first',
      (tester) async {
    await _pump(tester, _Registry(), nodeId: null);
    expect(find.textContaining('先选一台备份服务器'), findsOneWidget);
  });
}

/// A JSON reply as the registry sends it: UTF-8, with its charset.
http.Response _res(String body, int status) =>
    http.Response.bytes(utf8.encode(body), status,
        headers: {'content-type': 'application/json; charset=utf-8'});
