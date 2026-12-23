import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/people_page.dart';
import 'package:rwc_app/models/home_zone.dart';
import 'package:rwc_app/models/person.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

// Synthetic people and WeChat contacts, in the node's formats.
const _momKey = 'p-3d6f8a2c-9b1e-4c7d-8a5f-0e2b4d6c8a10';
const _meKey = 'p-8e1a7c3f-2d5b-4a9e-b6c0-7f3e9d1b5a24';
const _momWxid = 'wxid_test_mom';
const _nickWxid = 'wxid_test_xiulan';
const _bareWxid = 'wxid_test_bare';
const _selfWxid = 'wxid_test_self';

/// A suggestion named by its remark, with the nick beside it: cues (a)
/// through the kin table and (b).
final _remarkJson = <String, dynamic>{
  'kind': 'wechat',
  'ref': _momWxid,
  'name': '老妈',
  'name_kind': 'remark',
  'subtitle': '昵称：秀兰',
  'reasons': ['备注"老妈"和称呼"妈妈"是同一个称呼', '有 3 张测试秀兰的照片在你们的私聊里发过'],
};

/// A suggestion named by its nick: cues (a) by containment and (c).
final _nickJson = <String, dynamic>{
  'kind': 'wechat',
  'ref': _nickWxid,
  'name': '秀兰',
  'name_kind': 'nick',
  'subtitle': '',
  'reasons': [
    '昵称"秀兰"包含在名字"测试秀兰"里',
    '测试秀兰出现在照片里的 52 天中，有 31 天前后你们私聊过（平常只有 24% 的天）',
  ],
};

/// A contact with neither remark nor nick: cue (b) alone.
final _bareJson = <String, dynamic>{
  'kind': 'wechat',
  'ref': _bareWxid,
  'name': _bareWxid,
  'name_kind': 'wxid',
  'subtitle': '',
  'reasons': ['有 3 张测试秀兰的照片在你们的私聊里发过'],
};

/// GET /people/{key}, with the keys Tasks 10 and 11 add.
Map<String, dynamic> _detailJson(String key, String name,
        {List<String> aliases = const [],
        bool isMe = false,
        List<Map<String, dynamic>> links = const [],
        List<Map<String, dynamic>> suggestions = const [],
        List<Map<String, dynamic>> wechat = const [],
        bool partial = false,
        int sameNameMore = 0}) =>
    {
      'key': key,
      'name': name,
      'aliases': aliases,
      'is_me': isMe,
      'named': true,
      'photo_count': 312,
      'face_count': 0,
      'faces': [],
      'face_total': 0,
      'years': [],
      'links': links,
      'suggestions': suggestions,
      'merged_from': [],
      'wechat_suggestions': wechat,
      'wechat_suggestions_partial': partial,
      'wechat_same_name_more': sameNameMore,
    };

/// GET /people: "me" and 测试秀兰, one unnamed person who shows up often,
/// and [people] named persons who may be WeChat contacts, [first] first.
Map<String, dynamic> _overviewJson({int people = 2, String first = _momKey}) =>
    {
      'enabled': true,
      'ready': true,
      'progress': {'done': 4200, 'total': 4200},
      'me_prompt': null,
      'unnamed_frequent': 1,
      'people': [
        {
          'key': _meKey,
          'name': '测试我',
          'is_me': true,
          'named': true,
          'photo_count': 860,
        },
        {
          'key': _momKey,
          'name': '测试秀兰',
          'aliases': ['妈妈'],
          'named': true,
          'photo_count': 312,
        },
      ],
      'others': [],
      'others_total': 0,
      'hidden': [],
      'undo': null,
      'wechat_suggestion_people': people,
      'wechat_suggestion_first': first,
    };

/// The node's loopback port in a box: it records each request and answers
/// with [reply] as JSON, with [status].
class _LoopbackPort implements HttpClientAdapter {
  final List<RequestOptions> seen = [];
  Object reply = const {};
  int status = 200;

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    seen.add(options);
    return ResponseBody.fromString(jsonEncode(reply), status, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType]
    });
  }

  @override
  void close({bool force = false}) {}
}

(ApiService, _LoopbackPort) _portApi() {
  final api = ApiService('http://127.0.0.1:18081', localToken: 'desktop-tok');
  final port = _LoopbackPort();
  api.localDio.httpClientAdapter = port;
  return (api, port);
}

/// The node behind the 人物 page: it answers from [overview] and [details]
/// and records every people call, in order, in [calls].
class _WechatPeopleApi extends ApiService {
  _WechatPeopleApi({Map<String, dynamic>? overview, required this.details})
      : overview = overview ?? _overviewJson(),
        super('http://127.0.0.1:18081');

  final Map<String, dynamic> overview;
  final Map<String, Map<String, dynamic>> details;
  final List<String> calls = [];

  /// When set, 是 is refused with it.
  PeopleApiException? linkRefusal;

  @override
  Future<HomeZone?> homeZone() async => null;

  @override
  Future<PeopleOverview> peopleOverview() async {
    calls.add('overview');
    return PeopleOverview.fromJson(overview);
  }

  @override
  Future<PersonDetail> personDetail(String key) async {
    calls.add('detail $key');
    final d = details[key];
    if (d == null) throw const PeopleApiException('not_found', '找不到这个人物');
    return PersonDetail.fromJson(d);
  }

  @override
  Future<PhotoPage> personPhotos(String key,
          {DateTime? before, String? beforeId, int limit = 100}) async =>
      const PhotoPage(photos: [], total: 0);

  /// The tests link only 老妈.
  @override
  Future<PeopleWrite> linkPerson(String key, String kind, String ref) async {
    calls.add('link $key $kind $ref');
    final refusal = linkRefusal;
    if (refusal != null) throw refusal;
    return PeopleWrite(key: key, summary: '对上联系人：测试秀兰 ↔ 老妈');
  }

  /// The tests say 不是 only to 秀兰.
  @override
  Future<PeopleWrite> rejectLink(String key, String kind, String ref) async {
    calls.add('reject $key $kind $ref');
    return PeopleWrite(key: key, summary: '不是：测试秀兰 ↔ 秀兰（微信）');
  }

  @override
  Future<PeopleWrite> unlinkPerson(String key, String kind, String ref) async {
    calls.add('unlink $key $kind $ref');
    return PeopleWrite(key: key, summary: '取消对上：测试我 ↔ 测试我');
  }
}

Future<void> _pumpPage(WidgetTester tester, _WechatPeopleApi api) async {
  await tester.binding.setSurfaceSize(const Size(1200, 900));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: PeoplePage(key: ObjectKey(api), api: api))));
  await tester.pumpAndSettle();
}

Future<void> _openPerson(WidgetTester tester, String key) async {
  await tester.tap(find.byKey(ValueKey('person-$key')));
  await tester.pumpAndSettle();
}

/// 测试秀兰 with the three suggestions of [_remarkJson], [_nickJson] and
/// [_bareJson], and an avatar suggestion from the phone contacts.
_WechatPeopleApi _momApi() => _WechatPeopleApi(details: {
      _momKey: _detailJson(
        _momKey,
        '测试秀兰',
        aliases: ['妈妈'],
        suggestions: [
          {
            'kind': 'phone_contact',
            'ref': '31',
            'name': '测试秀芳',
            'subtitle': ''
          },
        ],
        wechat: [_remarkJson, _nickJson, _bareJson],
      ),
    });

final _card = find.byKey(const ValueKey('wechat-suggestions'));

Finder _inCard(String text) =>
    find.descendant(of: _card, matching: find.text(text));

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('models', () {
    test('a WeChat suggestion reads every key; its title follows name_kind',
        () {
      final s = WechatSuggestion.fromJson(_remarkJson);
      expect(s.kind, 'wechat');
      expect(s.ref, _momWxid);
      expect(s.name, '老妈');
      expect(s.nameKind, 'remark');
      expect(s.subtitle, '昵称：秀兰');
      expect(s.reasons, ['备注"老妈"和称呼"妈妈"是同一个称呼', '有 3 张测试秀兰的照片在你们的私聊里发过']);
      expect(s.title, '老妈（备注）  昵称：秀兰');
      expect(WechatSuggestion.fromJson(_nickJson).title, '秀兰（昵称）');
      expect(WechatSuggestion.fromJson(_bareJson).title, _bareWxid);
    });

    test('a short suggestion reads as empty strings and lists', () {
      final s = WechatSuggestion.fromJson({'ref': _momWxid, 'reasons': null});
      expect(s.kind, '');
      expect(s.ref, _momWxid);
      expect(s.name, '');
      expect(s.nameKind, '');
      expect(s.subtitle, '');
      expect(s.reasons, isEmpty);
      expect(s.title, '');
    });

    test('a link is automatic only when the node says so', () {
      final auto = PersonLink.fromJson({
        'kind': 'wechat',
        'ref': _selfWxid,
        'name': '本人账号',
        'subtitle': '',
        'auto': true,
      });
      expect(auto.auto, isTrue);
      expect(auto.name, '本人账号');
      expect(
          PersonLink.fromJson({'kind': 'wechat', 'ref': _momWxid, 'name': '老妈'})
              .auto,
          isFalse);
      expect(
          PersonLink.fromJson(
              {'kind': 'wechat', 'ref': _momWxid, 'auto': 'yes'}).auto,
          isFalse);
    });

    test('the detail reads the WeChat suggestions and both notes', () {
      final d = PersonDetail.fromJson({
        ..._detailJson(_momKey, '测试秀兰', partial: true, sameNameMore: 2),
        // An element that is not an object is skipped.
        'wechat_suggestions': [_remarkJson, 'wxid_test_junk', _nickJson],
      });
      expect(
          [for (final s in d.wechatSuggestions) s.ref], [_momWxid, _nickWxid]);
      expect(d.wechatSuggestions.first.title, '老妈（备注）  昵称：秀兰');
      expect(d.wechatSuggestionsPartial, isTrue);
      expect(d.wechatSameNameMore, 2);

      // A node from before the suggestions sends none of the keys.
      final old = PersonDetail.fromJson({'key': _momKey, 'name': '测试秀兰'});
      expect(old.wechatSuggestions, isEmpty);
      expect(old.wechatSuggestionsPartial, isFalse);
      expect(old.wechatSameNameMore, 0);
    });

    test('the overview reads who may be WeChat contacts', () {
      final o = PeopleOverview.fromJson(_overviewJson());
      expect(o.wechatSuggestionPeople, 2);
      expect(o.wechatSuggestionFirst, _momKey);

      final old = PeopleOverview.fromJson({'enabled': true, 'ready': true});
      expect(old.wechatSuggestionPeople, 0);
      expect(old.wechatSuggestionFirst, '');
    });
  });

  group('API', () {
    test('不是 posts the contact to /people/{key}/reject-link', () async {
      final (api, port) = _portApi();
      port.reply = {'key': _momKey, 'summary': '不是：测试秀兰 ↔ 秀兰（微信）'};

      final w = await api.rejectLink(_momKey, 'wechat', _nickWxid);

      expect(w.key, _momKey);
      expect(w.summary, '不是：测试秀兰 ↔ 秀兰（微信）');
      final r = port.seen.single;
      expect(r.method, 'POST');
      expect(r.uri.toString(),
          'http://127.0.0.1:18083/people/$_momKey/reject-link');
      expect(r.data, {'kind': 'wechat', 'ref': _nickWxid});
      expect(r.headers.containsKey('X-Local-Token'), isFalse);
    });

    test('the new refusals come back with their codes', () async {
      final (api, port) = _portApi();
      port.status = 409;
      port.reply = {
        'error': 'linked_elsewhere',
        'message': '这个微信联系人已经对上了“测试爸爸”，一个微信联系人只能对上一个人；要改，先在测试爸爸那里取消对应',
      };
      await expectLater(
        api.linkPerson(_momKey, 'wechat', _momWxid),
        throwsA(isA<PeopleApiException>()
            .having((e) => e.code, 'code', 'linked_elsewhere')
            .having((e) => e.message, 'message',
                '这个微信联系人已经对上了“测试爸爸”，一个微信联系人只能对上一个人；要改，先在测试爸爸那里取消对应')),
      );

      port.reply = {
        'error': 'self_account',
        'message': '这是本人的微信号，已经自动对上“我”',
      };
      await expectLater(
        api.rejectLink(_momKey, 'wechat', _selfWxid),
        throwsA(isA<PeopleApiException>()
            .having((e) => e.code, 'code', 'self_account')
            .having((e) => e.toString(), 'toString', '这是本人的微信号，已经自动对上“我”')),
      );
      expect(port.seen.last.uri.path, '/people/$_momKey/reject-link');
    });
  });

  group('人物 page', () {
    testWidgets('the WeChat card lists each suggestion with its reasons',
        (tester) async {
      await _pumpPage(tester, _momApi());
      await _openPerson(tester, _momKey);

      expect(_card, findsOneWidget);
      expect(_inCard('可能是微信里的：'), findsOneWidget);
      expect(_inCard('老妈（备注）  昵称：秀兰'), findsOneWidget);
      expect(
          _inCard('备注"老妈"和称呼"妈妈"是同一个称呼；有 3 张测试秀兰的照片在你们的私聊里发过'), findsOneWidget);
      expect(_inCard('秀兰（昵称）'), findsOneWidget);
      expect(
          _inCard('昵称"秀兰"包含在名字"测试秀兰"里；'
              '测试秀兰出现在照片里的 52 天中，有 31 天前后你们私聊过（平常只有 24% 的天）'),
          findsOneWidget);
      expect(_inCard(_bareWxid), findsOneWidget);
      expect(_inCard('有 3 张测试秀兰的照片在你们的私聊里发过'), findsOneWidget);
      for (final ref in [_momWxid, _nickWxid, _bareWxid]) {
        for (final (key, label) in [('yes', '是'), ('no', '不是')]) {
          final button = find.byKey(ValueKey('wechat-$key-$ref'));
          expect(find.descendant(of: _card, matching: button), findsOneWidget);
          expect(find.descendant(of: button, matching: find.text(label)),
              findsOneWidget);
        }
      }

      // In the node's order.
      double y(Finder f) => tester.getTopLeft(f).dy;
      expect(y(_inCard('老妈（备注）  昵称：秀兰')) < y(_inCard('秀兰（昵称）')), isTrue);
      expect(y(_inCard('秀兰（昵称）')) < y(_inCard(_bareWxid)), isTrue);

      // The avatar suggestion is shown as before, above the card and apart
      // from it; the card sits above the buttons.
      expect(find.text('可能是：测试秀芳'), findsOneWidget);
      expect(_inCard('可能是：测试秀芳'), findsNothing);
      expect(y(find.text('可能是：测试秀芳')) < y(_card), isTrue);
      expect(y(_card) < y(find.text('对上联系人')), isTrue);

      // Nothing more to say: no notes.
      expect(find.textContaining('同名的微信联系人'), findsNothing);
      expect(find.textContaining('时间线整理完以后'), findsNothing);
    });

    testWidgets('是 links the contact, 不是 records 不是; each can be undone',
        (tester) async {
      final api = _momApi();
      await _pumpPage(tester, api);
      await _openPerson(tester, _momKey);

      var before = api.calls.length;
      await tester.tap(find.byKey(const ValueKey('wechat-yes-$_momWxid')));
      await tester.pumpAndSettle();
      expect(api.calls.sublist(before),
          ['link $_momKey wechat $_momWxid', 'overview', 'detail $_momKey']);
      expect(find.widgetWithText(SnackBar, '对上联系人：测试秀兰 ↔ 老妈'), findsOneWidget);
      expect(find.widgetWithText(SnackBarAction, '撤销'), findsOneWidget);

      before = api.calls.length;
      await tester.tap(find.byKey(const ValueKey('wechat-no-$_nickWxid')));
      await tester.pumpAndSettle();
      expect(api.calls.sublist(before),
          ['reject $_momKey wechat $_nickWxid', 'overview', 'detail $_momKey']);
      expect(find.widgetWithText(SnackBar, '不是：测试秀兰 ↔ 秀兰（微信）'), findsOneWidget);
      expect(find.widgetWithText(SnackBarAction, '撤销'), findsOneWidget);
    });

    testWidgets('a refused 是 says why and reloads nothing', (tester) async {
      const refusal = '这个微信联系人已经对上了“测试爸爸”，一个微信联系人只能对上一个人；要改，先在测试爸爸那里取消对应';
      final api = _momApi()
        ..linkRefusal = const PeopleApiException('linked_elsewhere', refusal);
      await _pumpPage(tester, api);
      await _openPerson(tester, _momKey);

      final before = api.calls.length;
      await tester.tap(find.byKey(const ValueKey('wechat-yes-$_momWxid')));
      await tester.pumpAndSettle();

      expect(api.calls.sublist(before), ['link $_momKey wechat $_momWxid']);
      expect(find.widgetWithText(SnackBar, refusal), findsOneWidget);
      expect(find.widgetWithText(SnackBarAction, '撤销'), findsNothing);
    });

    testWidgets('the notes: more contacts of the same name; a partial timeline',
        (tester) async {
      Map<String, dynamic> mom(String wxid, String nick) => {
            'kind': 'wechat',
            'ref': wxid,
            'name': '老妈',
            'name_kind': 'remark',
            'subtitle': nick.isEmpty ? '' : '昵称：$nick',
            'reasons': ['备注"老妈"和称呼"妈妈"是同一个称呼'],
          };
      final api = _WechatPeopleApi(details: {
        _momKey: _detailJson(_momKey, '测试秀兰',
            aliases: ['妈妈'],
            partial: true,
            sameNameMore: 2,
            wechat: [
              mom('wxid_test_mom_a', '秀兰'),
              mom('wxid_test_mom_b', '阿兰'),
              mom('wxid_test_mom_c', ''),
            ]),
      });
      await _pumpPage(tester, api);
      await _openPerson(tester, _momKey);

      expect(_inCard('老妈（备注）  昵称：秀兰'), findsOneWidget);
      expect(_inCard('老妈（备注）  昵称：阿兰'), findsOneWidget);
      expect(_inCard('老妈（备注）'), findsOneWidget);
      const same = '还有 2 个同名的微信联系人，可以在“对上联系人”里搜';
      const partial = '时间线整理完以后，照片和聊天时间两种线索才会算进来';
      expect(_inCard(same), findsOneWidget);
      expect(_inCard(partial), findsOneWidget);
      // Both under the rows.
      double y(Finder f) => tester.getTopLeft(f).dy;
      expect(y(_inCard('老妈（备注）')) < y(_inCard(same)), isTrue);
      expect(y(_inCard(same)) < y(_inCard(partial)), isTrue);
    });

    testWidgets('no suggestions, no card, whatever the notes say',
        (tester) async {
      final api = _WechatPeopleApi(details: {
        _momKey: _detailJson(_momKey, '测试秀兰', partial: true, sameNameMore: 2),
      });
      await _pumpPage(tester, api);
      await _openPerson(tester, _momKey);

      expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
      expect(_card, findsNothing);
      expect(find.text('可能是微信里的：'), findsNothing);
      expect(find.textContaining('时间线整理完以后'), findsNothing);
      expect(find.textContaining('同名的微信联系人'), findsNothing);
    });

    testWidgets('the overview line opens the first person the node names',
        (tester) async {
      final api = _momApi();
      await _pumpPage(tester, api);

      final line = find.byKey(const ValueKey('wechat-suggestion-people'));
      expect(find.descendant(of: line, matching: find.text('有 2 个人可能对得上微信联系人')),
          findsOneWidget);
      // Right under 还有 N 个常出现的人没起名, above the people.
      double y(Finder f) => tester.getTopLeft(f).dy;
      expect(y(find.text('还有 1 个常出现的人没起名')) < y(line), isTrue);
      expect(y(line) < y(find.byKey(const ValueKey('people-grid'))), isTrue);

      await tester.tap(line);
      await tester.pumpAndSettle();
      expect(api.calls.last, 'detail $_momKey');
      expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
      expect(_card, findsOneWidget);
    });

    testWidgets('no overview line without a count and a first person',
        (tester) async {
      for (final overview in [
        _overviewJson(people: 0, first: ''),
        _overviewJson(people: 2, first: ''),
        // A node from before the suggestions.
        {..._overviewJson()}
          ..remove('wechat_suggestion_people')
          ..remove('wechat_suggestion_first'),
      ]) {
        await _pumpPage(
            tester, _WechatPeopleApi(overview: overview, details: const {}));
        expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);
        expect(find.byKey(const ValueKey('wechat-suggestion-people')),
            findsNothing);
        expect(find.textContaining('可能对得上微信联系人'), findsNothing);
      }
    });

    testWidgets('"我" shows the self account as a chip that cannot be removed',
        (tester) async {
      final api = _WechatPeopleApi(details: {
        _meKey: _detailJson(_meKey, '测试我', isMe: true, links: [
          {
            'kind': 'phone_contact',
            'ref': '7',
            'name': '测试我',
            'subtitle': '138 0000 0000',
          },
          {
            'kind': 'wechat',
            'ref': _selfWxid,
            'name': '本人账号',
            'subtitle': '',
            'auto': true,
          },
        ]),
      });
      await _pumpPage(tester, api);
      await _openPerson(tester, _meKey);

      final auto = find.widgetWithText(Chip, '微信：本人账号（自动）');
      expect(auto, findsOneWidget);
      expect(tester.widget<Chip>(auto).onDeleted, isNull);
      expect(find.widgetWithText(InputChip, '微信：本人账号（自动）'), findsNothing);
      expect(find.text('微信：本人账号'), findsNothing);

      // The other link keeps its 取消对上, and it is the only one.
      expect(find.widgetWithText(InputChip, '通讯录：测试我'), findsOneWidget);
      expect(find.byTooltip('取消对上'), findsOneWidget);
      await tester.tap(find.byTooltip('取消对上'));
      await tester.pumpAndSettle();
      expect(api.calls.where((c) => c.startsWith('unlink ')),
          ['unlink $_meKey phone_contact 7']);
    });
  });
}
