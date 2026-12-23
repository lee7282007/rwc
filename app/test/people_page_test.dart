import 'dart:async';
import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/pages/people_page.dart';
import 'package:rwc_app/desktop/widgets/people_widgets.dart';
import 'package:rwc_app/desktop/widgets/server_photo_viewer.dart';
import 'package:rwc_app/desktop/widgets/sidebar.dart';
import 'package:rwc_app/models/home_zone.dart';
import 'package:rwc_app/models/person.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

// Keys and ids in the node's formats.
const _momKey = 'p-7c9e6679-7425-40de-944b-e07fc1f90ae7';
const _hiddenKey = 'p-9a1f0c2e-6d3b-4f7a-8e5c-2b7d9f1a3c64';
const _newKey = 'p-5d8e2f1a-3b4c-4d6e-8f7a-9b0c1d2e3f40';
const _oldMomKey = 'p-0d5c3a8e-4b1f-4e6a-9c2d-7f8e1a2b3c4d';

/// The person g-12 becomes when a change first names it or makes it the
/// user: the node makes a group a person on its first change (§6.10.4).
const _g12Person = 'p-67e79b02-0604-4b1a-9558-eb355c756565';
const _beach = '3f2a9c1e-5b7d-4e8a-9c0f-1a2b3c4d5e6f';
const _dinner = 'c8d1e4b2-0a7f-4c3e-9b5d-6e2f1a8c7d40';
const _park = '6a0b2c4d-8e1f-4a3b-9c5d-7e6f8a9b0c12';

/// The secret the desktop app hands the node it spawns (32 random bytes in
/// hex). With it, api.mediaHeaders is not empty, so an image that sends
/// headers shows it.
const _desktopToken =
    'f8d7db3225c18d09a5d6a65d20ad72381d854c23bb974890e36ce80f1882dbf2';

/// The home zone the node sends: Asia/Tokyo, +09:00. It is neither the
/// default zone (Shanghai) nor the test machine's, so dates prove the page
/// shows them in the node's zone.
final _tokyo = HomeZone.fromConfig({
  'home_time_zone': 'Asia/Tokyo',
  'home_time_zone_offsets': [
    [-2208988800, 32400],
  ],
})!;

Map<String, dynamic> _face(int id, String photo, List<double> box) =>
    {'face_id': id, 'photo_id': photo, 'box': box};

/// GET /people once everything is grouped: nobody is the user yet, so the
/// node asks whether g-12, the one unnamed person who shows up often, is
/// (its cover first, then its other face).
final _overviewJson = <String, dynamic>{
  'enabled': true,
  'ready': true,
  'progress': {'done': 19237, 'total': 19237},
  'me_prompt': {
    'key': 'g-12',
    'faces': [
      _face(51002, _park, [0.3301, 0.2754, 0.0811, 0.1082]),
      _face(51003, _beach, [0.7012, 0.1803, 0.0644, 0.0859]),
    ],
  },
  'unnamed_frequent': 1,
  'people': [
    {
      'key': _momKey,
      'name': '王秀兰',
      'aliases': ['妈妈', '老妈'],
      'named': true,
      'photo_count': 1284,
      'face_count': 1391,
      'co_me': 0,
      'cover': _face(88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583]),
      'last_at': '2026-09-27T15:30:00Z',
    },
    {
      'key': 'g-12',
      'name': '',
      'aliases': [],
      'named': false,
      'photo_count': 37,
      'face_count': 41,
      'co_me': 0,
      'cover': _face(51002, _park, [0.3301, 0.2754, 0.0811, 0.1082]),
      'last_at': '2026-08-14T03:12:09Z',
    },
  ],
  'others': [
    {'key': 'g-41', 'photo_count': 2, 'face_count': 2},
  ],
  'others_total': 233,
  'hidden': [
    {'key': _hiddenKey, 'name': '张伟', 'hidden': true, 'named': true},
  ],
  'undo': null,
};

Map<String, dynamic> _detailJson(String key,
        {String name = '',
        List<String> aliases = const [],
        List<Map<String, dynamic>> faces = const [],
        int? faceTotal,
        List<Map<String, dynamic>> mergedFrom = const []}) =>
    {
      'key': key,
      'name': name,
      'aliases': aliases,
      'named': name.isNotEmpty,
      'photo_count': 1284,
      'face_count': faceTotal ?? faces.length,
      'faces': faces,
      'face_total': faceTotal ?? faces.length,
      'first_at': '2019-05-01T15:30:00Z',
      'last_at': '2026-09-27T15:30:00Z',
      'years': [
        {'year': 2019, 'count': 12},
        {'year': 2026, 'count': 140},
      ],
      'links': [],
      'suggestions': [],
      'merged_from': mergedFrom,
    };

final _momFaces = [
  _face(88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583]),
  _face(90112, _dinner, [0.6011, 0.2840, 0.0960, 0.1280]),
  _face(90450, _park, [0.1022, 0.3010, 0.0705, 0.0940]),
];

/// The SHA-256 of [text], in hex.
String _sha256(String text) => sha256.convert(utf8.encode(text)).toString();

/// A uuid v4 made from [seed], so every run gets the same one.
String _uuid(String seed) {
  final h = _sha256(seed);
  return '${h.substring(0, 8)}-${h.substring(8, 12)}-4${h.substring(13, 16)}'
      '-a${h.substring(17, 20)}-${h.substring(20, 32)}';
}

/// Photo [number] of the phone's camera, `IMG_<number>.HEIC`, as the node
/// lists it. The node keeps one photo per device and checksum, so each has
/// its own SHA-256 and its own phone asset id.
Photo _personPhoto(String id, DateTime takenAt, int number) => Photo.fromJson({
      'id': id,
      'filename': 'IMG_$number.HEIC',
      'mime_type': 'image/heic',
      'size': 2483017,
      'width': 4032,
      'height': 3024,
      'taken_at': takenAt.toIso8601String(),
      'created_at': '2026-09-28T12:00:31Z',
      'checksum': _sha256('IMG_$number.HEIC'),
      'has_thumb': true,
      'device_id': 'b0c6a1d2-7e3f-4a5b-8c9d-0e1f2a3b4c5d',
      'client_asset_id': '${_uuid('asset $number').toUpperCase()}/L0/001',
    });

/// The photos of anyone a test gives no others.
final _twoPhotos = [
  _personPhoto(_beach, DateTime.utc(2026, 9, 27, 15, 30), 4821),
  _personPhoto(_dinner, DateTime.utc(2026, 6, 2, 11, 4, 51), 4790),
];

/// The node behind the 人物 page: it answers from the maps below and records
/// every people call, in order, in [calls].
class _PeopleFakeApi extends ApiService {
  _PeopleFakeApi({Map<String, dynamic>? overview})
      : overviewJson = overview ?? _overviewJson,
        super('http://127.0.0.1:18081', localToken: _desktopToken);

  /// What GET /people answers. Changes update it as the node does; the
  /// latest change is the one its undo names.
  Map<String, dynamic> overviewJson;

  /// Errors the next overview calls throw, first one first.
  final List<Object> overviewFailures = [];

  /// Details by the key asked for. The card's own key is what the node
  /// answers with, so an entry under another key is a redirect.
  final Map<String, PersonDetail> details = {
    _momKey: PersonDetail.fromJson(_detailJson(_momKey,
        name: '王秀兰', aliases: ['妈妈', '老妈'], faces: _momFaces)),
    'g-12': PersonDetail.fromJson(_detailJson('g-12', faces: [
      _face(51002, _park, [0.3301, 0.2754, 0.0811, 0.1082]),
      _face(51003, _beach, [0.7012, 0.1803, 0.0644, 0.0859]),
    ])),
  };

  /// Detail answers held back until the test completes them.
  final Map<String, Completer<void>> holdDetail = {};

  /// Errors the next detail calls throw, first one first.
  final List<Object> detailFailures = [];

  /// Faces beyond each detail's first page, for personFaces.
  final Map<String, List<FaceRef>> moreFaces = {};
  final List<String> calls = [];
  final List<Map<String, Object?>> updates = [];
  final List<List<FaceRef>> removed = [];
  final List<List<FaceRef>> split = [];
  PeopleContactSearch contacts = PeopleContactSearch.fromJson({
    'phone': {
      'available': true,
      'results': [
        {
          'kind': 'phone_contact',
          'ref': '12',
          'name': '王秀兰',
          'subtitle': '138 0013 8000'
        },
      ],
    },
    'wechat': {'available': false, 'results': []},
  });

  /// Contact answers for particular queries; any other gets [contacts].
  final Map<String, PeopleContactSearch> contactsFor = {};

  /// Contact answers held back until the test completes them.
  final Map<String, Completer<void>> holdContacts = {};

  /// Each person's photos, newest first; anyone else has [_twoPhotos].
  final Map<String, List<Photo>> photosOf = {};

  /// Every page of photos asked for, with its cursor and size.
  final List<({DateTime? before, String? beforeId, int limit})> photoQueries =
      [];

  @override
  Future<HomeZone?> homeZone() async => _tokyo;

  @override
  Future<PeopleOverview> peopleOverview() async {
    calls.add('overview');
    if (overviewFailures.isNotEmpty) throw overviewFailures.removeAt(0);
    return PeopleOverview.fromJson(overviewJson);
  }

  @override
  Future<PersonDetail> personDetail(String key) async {
    calls.add('detail $key');
    await holdDetail[key]?.future;
    if (detailFailures.isNotEmpty) throw detailFailures.removeAt(0);
    final d = details[key];
    if (d == null) throw const PeopleApiException('not_found', '找不到这个人物');
    return d;
  }

  /// The next page repeats the last face shown (the page must not show it
  /// twice), then any [moreFaces]; the total is the detail's.
  @override
  Future<FacePage> personFaces(String key,
      {int offset = 0, int limit = 200}) async {
    calls.add('faces $key $offset');
    final detail = details[key]!;
    return FacePage([detail.faces.last, ...?moreFaces[key]], detail.faceTotal);
  }

  /// Pages [photosOf] the way the node does: newest first, resuming right
  /// after the photo the cursor names.
  @override
  Future<PhotoPage> personPhotos(String key,
      {DateTime? before, String? beforeId, int limit = 100}) async {
    calls.add('photos $key');
    photoQueries.add((before: before, beforeId: beforeId, limit: limit));
    final all = photosOf[key] ?? _twoPhotos;
    final start =
        beforeId == null ? 0 : all.indexWhere((p) => p.id == beforeId) + 1;
    return PhotoPage(
        photos: all.skip(start).take(limit).toList(), total: all.length);
  }

  /// PUT /people/{key}, with the node's name check and summaries (§9.4).
  @override
  Future<PeopleWrite> updatePerson(String key,
      {String? name, List<String>? aliases, bool? hidden, bool? isMe}) async {
    updates.add({
      'key': key,
      'name': name,
      'aliases': aliases,
      'hidden': hidden,
      'is_me': isMe,
    });
    if (name != null && (name.isEmpty || name.runes.length > 40)) {
      throw const PeopleApiException('bad_request', '名字不能为空，最多 40 个字');
    }
    final old = details[key]?.card.name ?? '';
    final label = name ??
        (old.isNotEmpty
            ? old
            : key.startsWith('g-')
                ? '未命名 #${key.substring(2)}'
                : '未命名');
    final summary = [
      if (name != null) old.isEmpty ? '起名：$name' : '改名：$old → $name',
      if (aliases != null) '改称呼：$label',
      if (isMe != null) isMe ? '设为我：$label' : '取消“我”：$label',
      if (hidden != null) hidden ? '隐藏：$label' : '取消隐藏：$label',
    ].join('；');
    if (!key.startsWith('g-')) return _wrote(key, summary);
    // The first change to a group makes it a person: the node answers with
    // the person's key, and the overview lists the person under it.
    final card = <String, dynamic>{
      if (name != null) 'name': name,
      if (aliases != null) 'aliases': aliases,
      if (isMe != null) 'is_me': isMe,
      if (hidden != null) 'hidden': hidden,
      'named': name != null || (aliases?.isNotEmpty ?? false) || isMe == true,
    };
    details[_g12Person] = PersonDetail.fromJson({
      ..._detailJson(_g12Person,
          faces: [for (final f in details[key]!.faces) f.toJson()]),
      ...card,
    });
    _becomes(key, _g12Person, card);
    return _wrote(_g12Person, summary);
  }

  @override
  Future<PeopleWrite> mergePerson(String key, String into) async {
    calls.add('merge $key $into');
    return _wrote(into, '合并：未命名 #12 → 王秀兰');
  }

  @override
  Future<PeopleWrite> unmergePerson(String key, String from) async {
    calls.add('unmerge $key $from');
    details[from] = PersonDetail.fromJson(
        _detailJson(from, name: '老妈', faces: [_momFaces.first]));
    return _wrote(from, '分开：老妈');
  }

  @override
  Future<PeopleWrite> removeFaces(String key, List<FaceRef> faces) async {
    removed.add(faces);
    return _wrote(key, '移出 ${faces.length} 张脸：王秀兰');
  }

  @override
  Future<PeopleWrite> splitFaces(String key, List<FaceRef> faces) async {
    split.add(faces);
    details[_newKey] = PersonDetail.fromJson(
        _detailJson(_newKey, faces: [for (final f in faces) f.toJson()]));
    return _wrote(_newKey, '移到新人物：${faces.length} 张脸');
  }

  @override
  Future<PeopleWrite> linkPerson(String key, String kind, String ref) async {
    calls.add('link $key $kind $ref');
    return _wrote(key, '对上联系人：王秀兰 ↔ 王秀兰');
  }

  @override
  Future<PeopleWrite> unlinkPerson(String key, String kind, String ref) async {
    calls.add('unlink $key $kind $ref');
    return _wrote(key, '取消对上：王秀兰 ↔ 秀兰');
  }

  /// The node answers {ok} only; the prompt goes away and the overview's
  /// undo carries the summary. Yes makes the group the user.
  @override
  Future<void> answerMePrompt(String key, bool yes) async {
    calls.add('me $key $yes');
    if (yes) _becomes(key, _g12Person, {'is_me': true, 'named': true});
    overviewJson = {
      ...overviewJson,
      'me_prompt': null,
      'undo': {
        'summary': yes ? '设为我：未命名 #${key.substring(2)}' : '回答“这是你吗？”：不是',
      },
    };
  }

  /// Undoes the change the overview names, as the node does; an undone
  /// split takes its new person with it.
  @override
  Future<String> undoPeopleChange() async {
    calls.add('undo');
    final undo = overviewJson['undo'];
    if (undo is! Map) {
      throw const PeopleApiException('conflict', '没有可以撤销的操作');
    }
    details.remove(_newKey);
    overviewJson = {...overviewJson, 'undo': null};
    return '已撤销：${undo['summary']}';
  }

  /// A change the node made: the latest one is what 撤销 undoes.
  PeopleWrite _wrote(String key, String summary) {
    overviewJson = {
      ...overviewJson,
      'undo': {'summary': summary},
    };
    return PeopleWrite(key: key, summary: summary);
  }

  /// The group [group] became [person]: the overview lists it under the new
  /// key with [card]'s fields, it no longer counts as unnamed once named,
  /// and "这是你吗？" about it asks about the person.
  void _becomes(String group, String person, Map<String, dynamic> card) {
    final me = overviewJson['me_prompt'];
    overviewJson = {
      ...overviewJson,
      if (card['named'] == true) 'unnamed_frequent': 0,
      'people': [
        for (final c in overviewJson['people'] as List)
          if ((c as Map)['key'] == group) {...c, 'key': person, ...card} else c,
      ],
      if (me is Map && me['key'] == group) 'me_prompt': {...me, 'key': person},
    };
  }

  @override
  Future<PeopleContactSearch> searchPeopleContacts(String query) async {
    calls.add('contacts "$query"');
    await holdContacts[query]?.future;
    return contactsFor[query] ?? contacts;
  }
}

Future<void> _pumpPage(WidgetTester tester, _PeopleFakeApi api) async {
  await tester.binding.setSurfaceSize(const Size(1200, 900));
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await tester
      .pumpWidget(MaterialApp(home: Scaffold(body: PeoplePage(api: api))));
  await tester.pumpAndSettle();
}

Future<void> _openMom(WidgetTester tester) async {
  await tester.tap(find.byKey(const ValueKey('person-$_momKey')));
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('the overview shows names and 未命名; 其他人 starts collapsed',
      (tester) async {
    await _pumpPage(tester, _PeopleFakeApi());

    expect(find.text('人物'), findsOneWidget);
    final grid = find.byKey(const ValueKey('people-grid'));
    expect(
        find.descendant(of: grid, matching: find.text('王秀兰')), findsOneWidget);
    expect(
        find.descendant(of: grid, matching: find.text('未命名')), findsOneWidget);
    expect(find.descendant(of: grid, matching: find.text('1284 张')),
        findsOneWidget);
    expect(find.text('还有 1 个常出现的人没起名'), findsOneWidget);
    expect(find.text('人物识别已关闭，可在设置 → AI 助手里打开'), findsNothing);
    expect(find.byKey(const ValueKey('people-undo')), findsNothing);

    expect(find.text('其他人（233）'), findsOneWidget);
    expect(find.byKey(const ValueKey('person-g-41')), findsNothing);
    expect(find.text('已隐藏（1）'), findsOneWidget);
    expect(find.text('张伟'), findsNothing);

    await tester.tap(find.text('其他人（233）'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('person-g-41')), findsOneWidget);
  });

  testWidgets('the me prompt: 是我 answers yes', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);

    final prompt = find.byKey(const ValueKey('people-me-prompt'));
    expect(find.descendant(of: prompt, matching: find.text('这是你吗？')),
        findsOneWidget);
    await tester.tap(find.descendant(of: prompt, matching: find.text('是我')));
    await tester.pumpAndSettle();

    expect(api.calls, containsAllInOrder(['me g-12 true', 'overview']));
    // The answer has no summary of its own: the page offers the overview's.
    expect(find.text('设为我：未命名 #12'), findsOneWidget);
    expect(prompt, findsNothing);
    expect(
        find.descendant(
            of: find.byKey(const ValueKey('people-grid')),
            matching: find.text('我')),
        findsOneWidget);
  });

  testWidgets('the me prompt: 不是 answers no', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);

    final prompt = find.byKey(const ValueKey('people-me-prompt'));
    await tester.tap(find.descendant(of: prompt, matching: find.text('不是')));
    await tester.pumpAndSettle();

    expect(api.calls, containsAllInOrder(['me g-12 false', 'overview']));
    expect(api.calls, isNot(contains('me g-12 true')));
    expect(find.text('回答“这是你吗？”：不是'), findsOneWidget);
  });

  testWidgets('the me prompt: after a failed reload, no older 撤销',
      (tester) async {
    // The node can undo an earlier change, which the overview shown names.
    final api = _PeopleFakeApi(overview: {
      ..._overviewJson,
      'undo': {'summary': '起名：王秀兰'}
    });
    await _pumpPage(tester, api);

    api.overviewFailures.add(const PeopleApiException('network', '连不上本机节点'));
    final prompt = find.byKey(const ValueKey('people-me-prompt'));
    await tester.tap(find.descendant(of: prompt, matching: find.text('是我')));
    await tester.pumpAndSettle();

    expect(api.calls, containsAllInOrder(['me g-12 true', 'overview']));
    // The answer made a newer change: the older one is not offered as if it
    // were the answer's. The notice says why there is nothing to offer.
    expect(find.widgetWithText(SnackBar, '连不上本机节点'), findsOneWidget);
    expect(find.widgetWithText(SnackBar, '起名：王秀兰'), findsNothing);
    expect(find.widgetWithText(SnackBarAction, '撤销'), findsNothing);
  });

  testWidgets('a first overview that fails says so; 重试 loads it',
      (tester) async {
    final api = _PeopleFakeApi()
      ..overviewFailures.add(const PeopleApiException('network', '连不上本机节点'));
    await _pumpPage(tester, api);

    expect(find.text('读取人物失败'), findsOneWidget);
    expect(find.text('连不上本机节点'), findsOneWidget);
    expect(find.byKey(const ValueKey('people-grid')), findsNothing);

    await tester.tap(find.widgetWithText(FilledButton, '重试'));
    await tester.pumpAndSettle();
    expect(api.calls, ['overview', 'overview']);
    expect(find.text('读取人物失败'), findsNothing);
    expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);

    // A later failure keeps what is shown and says why in a notice.
    api.overviewFailures.add(const PeopleApiException('network', '连不上本机节点'));
    await tester.tap(find.byTooltip('刷新'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);
    expect(find.widgetWithText(SnackBar, '连不上本机节点'), findsOneWidget);
    expect(find.text('读取人物失败'), findsNothing);
  });

  testWidgets('switch off: the banner, and no progress line', (tester) async {
    // Right after the switch is turned off (and the index deleted), the node
    // is not ready either; nothing is being recognized, so no progress.
    await _pumpPage(
        tester,
        _PeopleFakeApi(overview: {
          'enabled': false,
          'ready': false,
          'progress': {'done': 1200, 'total': 19237},
          'people': [],
          'others': [],
          'hidden': [],
        }));

    expect(find.text('人物识别已关闭，可在设置 → AI 助手里打开'), findsOneWidget);
    expect(find.textContaining('正在识别'), findsNothing);
    expect(find.text('还没有认出人物'), findsNothing);
    // Nobody is hidden: no 已隐藏 section.
    expect(find.textContaining('已隐藏'), findsNothing);
  });

  testWidgets('not ready: the lists show under the progress line',
      (tester) async {
    await _pumpPage(
        tester,
        _PeopleFakeApi(overview: {
          'enabled': true,
          'ready': false,
          'progress': {'done': 1200, 'total': 19237},
          'me_prompt': null,
          'unnamed_frequent': 0,
          // Names outlive a deleted face index: 王秀兰 is listed before the
          // first grouping, with no photos yet.
          'people': [
            {
              'key': _momKey,
              'name': '王秀兰',
              'aliases': ['妈妈', '老妈'],
              'is_me': false,
              'hidden': false,
              'named': true,
              'photo_count': 0,
              'face_count': 0,
              'co_me': 0,
              'cover': null,
              'last_at': null,
            },
          ],
          'others': [],
          'others_total': 0,
          'hidden': [],
          'undo': null,
        }));

    const progress = '正在识别照片里的人（已处理 1,200/19,237 张）…';
    expect(find.text(progress), findsOneWidget);
    final grid = find.byKey(const ValueKey('people-grid'));
    expect(
        find.descendant(of: grid, matching: find.text('王秀兰')), findsOneWidget);
    expect(
        find.descendant(of: grid, matching: find.text('0 张')), findsOneWidget);
    expect(
        tester.getTopLeft(find.text(progress)).dy < tester.getTopLeft(grid).dy,
        isTrue);
  });

  testWidgets('nobody found yet: the empty state', (tester) async {
    await _pumpPage(
        tester,
        _PeopleFakeApi(overview: {
          'enabled': true,
          'ready': true,
          'progress': {'done': 40, 'total': 40},
        }));

    expect(find.text('还没有认出人物'), findsOneWidget);
    expect(find.text('照片里有清楚的正脸后，这里会出现常见的人'), findsOneWidget);
  });

  testWidgets('a tile opens the detail, in the home zone; 返回 goes back',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
    expect(
        api.calls, containsAllInOrder(['detail $_momKey', 'photos $_momKey']));
    // 2019-05-01 15:30Z is May 2 in Tokyo; 2026-09-27 15:30Z is Sep 28.
    expect(find.text('称呼：妈妈、老妈   照片 1284 张   第一次出现 2019年5月2日   最近 2026年9月28日'),
        findsOneWidget);
    for (final id in [88231, 90112, 90450]) {
      expect(find.byKey(ValueKey('face-$id')), findsOneWidget);
    }
    expect(find.byKey(const ValueKey('people-more-faces')), findsNothing);
    expect(find.text('设为我'), findsOneWidget);
    expect(find.text('隐藏'), findsOneWidget);
    expect(find.text('分开…'), findsNothing);

    await tester.tap(find.byTooltip('返回'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('person-detail')), findsNothing);
    expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);
  });

  testWidgets('a redirected key opens the person it now belongs to',
      (tester) async {
    final api = _PeopleFakeApi();
    // g-41 was merged into 王秀兰: the node answers for it with her key.
    api.details['g-41'] = PersonDetail.fromJson(
        _detailJson(_momKey, name: '王秀兰', faces: _momFaces));
    await _pumpPage(tester, api);
    await tester.tap(find.text('其他人（233）'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('person-g-41')));
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
    expect(api.calls, containsAllInOrder(['detail g-41', 'photos $_momKey']));
    expect(api.calls, isNot(contains('photos g-41')));

    // 刷新 reloads the key the node answered with, not the one tapped.
    await tester.tap(find.byTooltip('刷新'));
    await tester.pumpAndSettle();
    expect(api.calls.sublist(api.calls.length - 3),
        ['overview', 'detail $_momKey', 'photos $_momKey']);
  });

  testWidgets('a detail answer that comes late never replaces the page shown',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);

    // The user leaves before 王秀兰's detail arrives: the overview stays.
    final first = api.holdDetail[_momKey] = Completer<void>();
    await tester.tap(find.byKey(const ValueKey('person-$_momKey')));
    await tester.pump();
    await tester.tap(find.byTooltip('返回'));
    await tester.pump();
    first.complete();
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('person-detail')), findsNothing);
    expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);

    // The user opens someone else before it arrives: that person stays.
    final second = api.holdDetail[_momKey] = Completer<void>();
    await tester.tap(find.byKey(const ValueKey('person-$_momKey')));
    await tester.pump();
    await tester.tap(find.byTooltip('返回'));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('person-g-12')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('face-51002')), findsOneWidget);
    second.complete();
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('face-51002')), findsOneWidget);
    expect(find.byKey(const ValueKey('face-88231')), findsNothing);
    expect(api.calls, isNot(contains('photos $_momKey')));
  });

  testWidgets('scrolling to the end of the photos loads the next page',
      (tester) async {
    final api = _PeopleFakeApi();
    // 250 photos a minute apart: two full pages of 100, then 50.
    final photos = [
      for (var i = 0; i < 250; i++)
        _personPhoto(
            _uuid('photo ${5250 - i}'),
            DateTime.utc(2026, 8, 1, 10).subtract(Duration(minutes: i)),
            5250 - i),
    ];
    api.photosOf[_momKey] = photos;
    await _pumpPage(tester, api);
    await _openMom(tester);

    // The first page only, until the grid is scrolled.
    expect(api.photoQueries, [(before: null, beforeId: null, limit: 100)]);

    final grid = find.byType(CustomScrollView);
    await tester.drag(grid, const Offset(0, -30000));
    await tester.pumpAndSettle();
    expect(api.photoQueries, hasLength(2));
    expect(api.photoQueries.last,
        (before: photos[99].displayDate, beforeId: photos[99].id, limit: 100));

    await tester.drag(grid, const Offset(0, -30000));
    await tester.pumpAndSettle();
    expect(api.photoQueries, hasLength(3));
    expect(api.photoQueries.last, (
      before: photos[199].displayDate,
      beforeId: photos[199].id,
      limit: 100
    ));

    // The third page was short: that was all, and scrolling asks no more.
    await tester.drag(grid, const Offset(0, -30000));
    await tester.pumpAndSettle();
    expect(api.photoQueries, hasLength(3));
  });

  testWidgets('a photo opens in the viewer, in the person\'s order and zone',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    // The second photo's tile, found by its thumbnail.
    await tester.tap(find.byWidgetPredicate((w) =>
        w is Image &&
        w.image is NetworkImage &&
        (w.image as NetworkImage).url ==
            'http://127.0.0.1:18081/api/photos/$_dinner/thumb/small'));
    // Not pumpAndSettle: the viewer keeps loading its pictures.
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    final viewer =
        tester.widget<ServerPhotoViewer>(find.byType(ServerPhotoViewer));
    expect([for (final p in viewer.photos) p.id], [_beach, _dinner]);
    expect(viewer.initialIndex, 1);
    expect(viewer.zone, same(_tokyo));
  });

  testWidgets('起名 sends the name and 称呼, then opens the person it made',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('person-g-12')));
    await tester.pumpAndSettle();

    await tester.tap(find.text('起名'));
    await tester.pumpAndSettle();
    await tester.enterText(
        find.byKey(const ValueKey('person-name-field')), ' 王建国 ');
    await tester.enterText(
        find.byKey(const ValueKey('person-aliases-field')), '舅舅，大舅、 ,');
    final before = api.calls.length;
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(api.updates, [
      {
        'key': 'g-12',
        'name': '王建国',
        'aliases': ['舅舅', '大舅'],
        'hidden': null,
        'is_me': null,
      },
    ]);
    expect(find.text('起名：王建国；改称呼：王建国'), findsOneWidget);
    // The first name made g-12 a person. The page reloads the overview and
    // opens the key the node answered with.
    expect(api.calls.sublist(before),
        ['overview', 'detail $_g12Person', 'photos $_g12Person']);
    expect(find.text('王建国'), findsOneWidget);
    expect(find.textContaining('称呼：舅舅、大舅'), findsOneWidget);
    // The reloaded overview names the change for the header's 撤销, and
    // lists 王建国 where g-12 was.
    expect(find.byKey(const ValueKey('people-undo')), findsOneWidget);
    await tester.tap(find.byTooltip('返回'));
    await tester.pumpAndSettle();
    final grid = find.byKey(const ValueKey('people-grid'));
    expect(
        find.descendant(of: grid, matching: find.text('王建国')), findsOneWidget);
    expect(find.descendant(of: grid, matching: find.text('未命名')), findsNothing);
    expect(find.text('还有 1 个常出现的人没起名'), findsNothing);
  });

  testWidgets('a change the node refuses says why and reloads nothing',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.text('起名'));
    await tester.pumpAndSettle();
    // A blank name, which the node refuses.
    await tester.enterText(
        find.byKey(const ValueKey('person-name-field')), '   ');
    final before = api.calls.length;
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    // Only the name changed, so only the name is sent.
    expect(api.updates.single['name'], '');
    expect(api.updates.single['aliases'], isNull);
    expect(find.widgetWithText(SnackBar, '名字不能为空，最多 40 个字'), findsOneWidget);
    expect(find.widgetWithText(SnackBarAction, '撤销'), findsNothing);
    expect(api.calls.sublist(before), isEmpty);
  });

  testWidgets('a reload that fails never hides what a change did',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    // The change goes through, then the node cannot be reached for a moment.
    const offline = PeopleApiException('network', '连不上本机节点');
    api.overviewFailures.add(offline);
    api.detailFailures.add(offline);
    await tester.tap(find.text('隐藏'));
    await tester.pumpAndSettle();
    expect(api.updates.single['hidden'], isTrue);
    expect(find.widgetWithText(SnackBar, '隐藏：王秀兰'), findsOneWidget);
    expect(find.widgetWithText(SnackBar, '连不上本机节点'), findsNothing);

    // 刷新 gets through: the header's 撤销 names the change. Wait out the
    // notice.
    await tester.tap(find.byTooltip('刷新'));
    await tester.pump(const Duration(seconds: 7));
    await tester.pumpAndSettle();
    expect(find.byType(SnackBar), findsNothing);

    // Undone while the node cannot be reached again: the undo's own notice
    // stays up as well.
    api.overviewFailures.add(offline);
    api.detailFailures.add(offline);
    await tester.tap(find.byKey(const ValueKey('people-undo')));
    await tester.pumpAndSettle();
    expect(api.calls.where((c) => c == 'undo'), hasLength(1));
    expect(find.widgetWithText(SnackBar, '已撤销：隐藏：王秀兰'), findsOneWidget);
    expect(find.widgetWithText(SnackBar, '连不上本机节点'), findsNothing);
    // The page kept what it showed.
    expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
    expect(api.overviewFailures, isEmpty);
    expect(api.detailFailures, isEmpty);
  });

  testWidgets('起名 shows the name and 称呼 there are', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.text('起名'));
    await tester.pumpAndSettle();
    expect(
        tester
            .widget<TextField>(find.byKey(const ValueKey('person-name-field')))
            .controller!
            .text,
        '王秀兰');
    expect(
        tester
            .widget<TextField>(
                find.byKey(const ValueKey('person-aliases-field')))
            .controller!
            .text,
        '妈妈、老妈');
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(api.updates, isEmpty);
  });

  testWidgets('起名 saved unchanged sends nothing; 称呼 edits send only 称呼',
      (tester) async {
    final api = _PeopleFakeApi();
    api.details[_momKey] = PersonDetail.fromJson(_detailJson(_momKey,
        name: '王秀兰', aliases: ['妈妈', 'Mom'], faces: _momFaces));
    await _pumpPage(tester, api);
    await _openMom(tester);

    // As shown, then reordered with another case: nothing changed, so
    // nothing is sent, and nothing reloads.
    for (final aliases in ['妈妈、Mom', 'mom，妈妈']) {
      await tester.tap(find.text('起名'));
      await tester.pumpAndSettle();
      await tester.enterText(
          find.byKey(const ValueKey('person-aliases-field')), aliases);
      final before = api.calls.length;
      await tester.tap(find.text('保存'));
      await tester.pumpAndSettle();
      expect(api.updates, isEmpty);
      expect(api.calls.sublist(before), isEmpty);
      expect(find.byType(SnackBar), findsNothing);
    }

    // 称呼 changed and the name not: only the 称呼 go.
    await tester.tap(find.text('起名'));
    await tester.pumpAndSettle();
    await tester.enterText(
        find.byKey(const ValueKey('person-aliases-field')), '妈妈、Mom、老妈');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(api.updates, [
      {
        'key': _momKey,
        'name': null,
        'aliases': ['妈妈', 'Mom', '老妈'],
        'hidden': null,
        'is_me': null,
      },
    ]);
    expect(find.text('改称呼：王秀兰'), findsOneWidget);
  });

  testWidgets('称呼 alone can be given to an unnamed person', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('person-g-12')));
    await tester.pumpAndSettle();

    await tester.tap(find.text('起名'));
    await tester.pumpAndSettle();
    await tester.enterText(
        find.byKey(const ValueKey('person-aliases-field')), '舅舅');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    // The empty name is left out, so the node does not refuse it.
    expect(api.updates, [
      {
        'key': 'g-12',
        'name': null,
        'aliases': ['舅舅'],
        'hidden': null,
        'is_me': null,
      },
    ]);
    expect(find.text('改称呼：未命名 #12'), findsOneWidget);
    expect(find.textContaining('称呼：舅舅'), findsOneWidget);
  });

  testWidgets('two faces selected, 不是这个人 removes both', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.byKey(const ValueKey('face-90450')));
    await tester.tap(find.byKey(const ValueKey('face-88231')));
    await tester.pumpAndSettle();
    expect(find.text('已选 2 张脸'), findsOneWidget);

    await tester.tap(find.text('不是这个人'));
    await tester.pumpAndSettle();

    expect(api.removed, hasLength(1));
    // In the order the faces are shown, with the boxes the node sent.
    expect([for (final f in api.removed.single) f.faceId], [88231, 90450]);
    expect(api.removed.single.last.boxParam, '0.1022,0.3010,0.0705,0.0940');
    expect(find.text('移出 2 张脸：王秀兰'), findsOneWidget);
    expect(find.text('已选 2 张脸'), findsNothing);

    // The notice with 撤销 goes away after its 6 s, like any other.
    await tester.pump(const Duration(seconds: 7));
    await tester.pumpAndSettle();
    expect(find.text('移出 2 张脸：王秀兰'), findsNothing);
  });

  testWidgets('取消选择 clears the selection and changes nothing', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.byKey(const ValueKey('face-88231')));
    await tester.tap(find.byKey(const ValueKey('face-90112')));
    await tester.pumpAndSettle();
    expect(find.text('已选 2 张脸'), findsOneWidget);

    await tester.tap(find.text('取消选择'));
    await tester.pumpAndSettle();

    expect(find.text('已选 2 张脸'), findsNothing);
    expect(find.text('不是这个人'), findsNothing);
    expect(api.removed, isEmpty);
    expect(api.split, isEmpty);
    // The next face tapped starts a selection of one.
    await tester.tap(find.byKey(const ValueKey('face-90450')));
    await tester.pumpAndSettle();
    expect(find.text('已选 1 张脸'), findsOneWidget);
  });

  testWidgets('显示更多脸 pages the faces in, once each', (tester) async {
    final api = _PeopleFakeApi();
    api.details[_momKey] = PersonDetail.fromJson(
        _detailJson(_momKey, name: '王秀兰', faces: _momFaces, faceTotal: 5));
    api.moreFaces[_momKey] = [
      FaceRef.fromJson(_face(91002, _beach, [0.1000, 0.2000, 0.0500, 0.0700])),
      FaceRef.fromJson(_face(91003, _park, [0.5000, 0.4000, 0.0600, 0.0800])),
    ];
    await _pumpPage(tester, api);
    await _openMom(tester);

    final more = find.byKey(const ValueKey('people-more-faces'));
    expect(find.descendant(of: more, matching: find.text('显示更多脸（3/5）')),
        findsOneWidget);
    expect(find.byKey(const ValueKey('face-91002')), findsNothing);

    await tester.tap(more);
    await tester.pumpAndSettle();

    expect(api.calls, contains('faces $_momKey 3'));
    // The repeated face 90450 is shown once (a duplicate key would throw).
    for (final id in [88231, 90112, 90450, 91002, 91003]) {
      expect(find.byKey(ValueKey('face-$id')), findsOneWidget);
    }
    expect(more, findsNothing);
  });

  testWidgets('显示更多脸 stops when a page brings no new face', (tester) async {
    final api = _PeopleFakeApi();
    // The node still counts 5 faces, but its next page only repeats 90450.
    api.details[_momKey] = PersonDetail.fromJson(
        _detailJson(_momKey, name: '王秀兰', faces: _momFaces, faceTotal: 5));
    await _pumpPage(tester, api);
    await _openMom(tester);

    final more = find.byKey(const ValueKey('people-more-faces'));
    await tester.tap(more);
    await tester.pumpAndSettle();

    expect(
        api.calls.where((c) => c.startsWith('faces ')), ['faces $_momKey 3']);
    expect(find.byKey(const ValueKey('face-90450')), findsOneWidget);
    expect(more, findsNothing);
  });

  testWidgets('移到新人物 opens the new person; 撤销 returns to the overview',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.byKey(const ValueKey('face-90112')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('移到新人物'));
    await tester.pumpAndSettle();

    expect([for (final f in api.split.single) f.faceId], [90112]);
    expect(api.calls, contains('detail $_newKey'));
    expect(find.byKey(const ValueKey('person-detail')), findsOneWidget);
    expect(find.text('未命名'), findsOneWidget);
    expect(find.byKey(const ValueKey('face-90112')), findsOneWidget);
    expect(find.byKey(const ValueKey('face-88231')), findsNothing);

    // The snackbar's 撤销 undoes the split; the new person is gone, so the
    // page goes back to the overview.
    await tester.tap(find.widgetWithText(SnackBarAction, '撤销'));
    await tester.pumpAndSettle();

    expect(api.calls, contains('undo'));
    expect(find.text('已撤销：移到新人物：1 张脸'), findsOneWidget);
    expect(find.byKey(const ValueKey('person-detail')), findsNothing);
    expect(find.byKey(const ValueKey('people-grid')), findsOneWidget);
  });

  testWidgets('合并到… picks, confirms, merges and opens the person merged into',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await tester.tap(find.byKey(const ValueKey('person-g-12')));
    await tester.pumpAndSettle();

    Future<void> pickMom() async {
      await tester.tap(find.text('合并到…'));
      await tester.pumpAndSettle();
      final picker = find.byType(AlertDialog);
      // The person itself is not offered.
      expect(find.descendant(of: picker, matching: find.text('未命名')),
          findsNothing);
      await tester.tap(find.descendant(of: picker, matching: find.text('王秀兰')));
      await tester.pumpAndSettle();
      expect(find.text('把“未命名”合并到“王秀兰”？合并后还可以分开。'), findsOneWidget);
    }

    // 取消 in the confirmation merges nothing.
    await pickMom();
    await tester.tap(find.widgetWithText(TextButton, '取消'));
    await tester.pumpAndSettle();
    expect(api.calls.where((c) => c.startsWith('merge')), isEmpty);

    await pickMom();
    await tester.tap(find.widgetWithText(FilledButton, '合并'));
    await tester.pumpAndSettle();

    expect(
        api.calls.where((c) => c.startsWith('merge')), ['merge g-12 $_momKey']);
    expect(api.calls.last, 'photos $_momKey');
    expect(find.text('合并：未命名 #12 → 王秀兰'), findsOneWidget);
  });

  testWidgets('设为我 and 隐藏 send only their own field', (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.text('设为我'));
    await tester.pumpAndSettle();
    expect(find.text('设为我：王秀兰'), findsOneWidget);
    await tester.tap(find.text('隐藏'));
    await tester.pumpAndSettle();
    expect(find.text('隐藏：王秀兰'), findsOneWidget);

    expect(api.updates, [
      {
        'key': _momKey,
        'name': null,
        'aliases': null,
        'hidden': null,
        'is_me': true,
      },
      {
        'key': _momKey,
        'name': null,
        'aliases': null,
        'hidden': true,
        'is_me': null,
      },
    ]);
  });

  testWidgets('取消“我” and 取消隐藏 turn them back off', (tester) async {
    final api = _PeopleFakeApi();
    // 张伟 is the user, and hid himself from the grid.
    api.details[_hiddenKey] = PersonDetail.fromJson({
      ..._detailJson(_hiddenKey, name: '张伟', faces: [
        _face(23017, _park, [0.6120, 0.2405, 0.0870, 0.1160]),
      ]),
      'is_me': true,
      'hidden': true,
    });
    await _pumpPage(tester, api);
    await tester.tap(find.text('已隐藏（1）'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('person-$_hiddenKey')));
    await tester.pumpAndSettle();

    expect(find.text('设为我'), findsNothing);
    expect(find.text('隐藏'), findsNothing);
    await tester.tap(find.widgetWithText(OutlinedButton, '取消“我”'));
    await tester.pumpAndSettle();
    expect(find.text('取消“我”：张伟'), findsOneWidget);
    await tester.tap(find.widgetWithText(OutlinedButton, '取消隐藏'));
    await tester.pumpAndSettle();
    expect(find.text('取消隐藏：张伟'), findsOneWidget);

    expect(api.updates, [
      {
        'key': _hiddenKey,
        'name': null,
        'aliases': null,
        'hidden': null,
        'is_me': false,
      },
      {
        'key': _hiddenKey,
        'name': null,
        'aliases': null,
        'hidden': false,
        'is_me': null,
      },
    ]);
  });

  testWidgets('a suggestion links, a contact chip unlinks, 分开… unmerges',
      (tester) async {
    final api = _PeopleFakeApi();
    api.details[_momKey] = PersonDetail.fromJson({
      ..._detailJson(_momKey, name: '王秀兰', faces: _momFaces, mergedFrom: [
        {'key': _oldMomKey, 'name': '老妈', 'named': true},
      ]),
      'links': [
        {
          'kind': 'wechat',
          'ref': 'wxid_k3m9x2p7q1',
          'name': '秀兰',
          'subtitle': 'xiulan'
        },
      ],
      'suggestions': [
        {'kind': 'phone_contact', 'ref': '31', 'name': '王秀芳', 'subtitle': ''},
      ],
    });
    await _pumpPage(tester, api);
    await _openMom(tester);

    expect(find.text('可能是：王秀芳'), findsOneWidget);
    await tester.tap(find.widgetWithText(TextButton, '对上'));
    await tester.pumpAndSettle();
    expect(api.calls, contains('link $_momKey phone_contact 31'));

    expect(find.text('微信：秀兰'), findsOneWidget);
    await tester.tap(find.byTooltip('取消对上'));
    await tester.pumpAndSettle();
    expect(api.calls, contains('unlink $_momKey wechat wxid_k3m9x2p7q1'));

    await tester.tap(find.text('分开…'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('老妈'));
    await tester.pumpAndSettle();
    expect(api.calls, contains('unmerge $_momKey $_oldMomKey'));
    // The page follows the person split off.
    expect(api.calls.last, 'photos $_oldMomKey');
    expect(find.text('分开：老妈'), findsOneWidget);
  });

  testWidgets('对上联系人 searches as you type and links the one picked',
      (tester) async {
    final api = _PeopleFakeApi();
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.text('对上联系人'));
    await tester.pumpAndSettle();
    expect(api.calls.last, 'contacts ""');
    final picker = find.byType(AlertDialog);
    expect(find.descendant(of: picker, matching: find.text('通讯录')),
        findsOneWidget);
    expect(find.descendant(of: picker, matching: find.text('未开启')),
        findsOneWidget);
    expect(
        find.descendant(of: picker, matching: find.text('没有找到')), findsNothing);

    // Nobody in the phone contacts is called 赵: the section says so.
    api.contactsFor['赵'] = PeopleContactSearch.fromJson({
      'phone': {'available': true, 'results': []},
      'wechat': {'available': false, 'results': []},
    });
    await tester.enterText(
        find.byKey(const ValueKey('contact-search-field')), '赵');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pumpAndSettle();
    expect(api.calls.last, 'contacts "赵"');
    expect(find.descendant(of: picker, matching: find.text('没有找到')),
        findsOneWidget);
    expect(find.descendant(of: picker, matching: find.text('138 0013 8000')),
        findsNothing);

    await tester.enterText(
        find.byKey(const ValueKey('contact-search-field')), '王');
    await tester.pump(const Duration(milliseconds: 100));
    expect(api.calls.last, 'contacts "赵"', reason: 'waits for typing to stop');
    await tester.pump(const Duration(milliseconds: 200));
    expect(api.calls.last, 'contacts "王"');
    await tester.pumpAndSettle();

    await tester
        .tap(find.descendant(of: picker, matching: find.text('138 0013 8000')));
    await tester.pumpAndSettle();

    expect(api.calls, contains('link $_momKey phone_contact 12'));
  });

  testWidgets('the contact picker drops a late answer to an older query',
      (tester) async {
    final api = _PeopleFakeApi();
    // The first search (everyone) answers only after the user's own.
    final everyone = api.holdContacts[''] = Completer<void>();
    api.contactsFor['赵'] = PeopleContactSearch.fromJson({
      'phone': {'available': true, 'results': []},
      'wechat': {'available': false, 'results': []},
    });
    await _pumpPage(tester, api);
    await _openMom(tester);

    await tester.tap(find.text('对上联系人'));
    // Not pumpAndSettle: the picker spins until an answer comes.
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.enterText(
        find.byKey(const ValueKey('contact-search-field')), '赵');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pumpAndSettle();
    final picker = find.byType(AlertDialog);
    expect(find.descendant(of: picker, matching: find.text('没有找到')),
        findsOneWidget);

    everyone.complete();
    await tester.pumpAndSettle();

    expect(api.calls.where((c) => c.startsWith('contacts')),
        ['contacts ""', 'contacts "赵"']);
    expect(find.descendant(of: picker, matching: find.text('没有找到')),
        findsOneWidget);
    expect(find.descendant(of: picker, matching: find.text('138 0013 8000')),
        findsNothing);
  });

  testWidgets('the header 撤销 undoes the change the node names', (tester) async {
    final api = _PeopleFakeApi(overview: {
      ..._overviewJson,
      'undo': {'summary': '起名：王秀兰'}
    });
    await _pumpPage(tester, api);
    expect(find.byTooltip('起名：王秀兰'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('people-undo')));
    await tester.pumpAndSettle();

    expect(api.calls, contains('undo'));
    expect(find.text('已撤销：起名：王秀兰'), findsOneWidget);
    // The reloaded overview has nothing more to undo.
    expect(find.byKey(const ValueKey('people-undo')), findsNothing);
  });

  testWidgets('FaceCrop asks for the pixels shown, 48 to 320, with no headers',
      (tester) async {
    final api = _PeopleFakeApi();
    expect(api.mediaHeaders, isNotEmpty,
        reason: 'the desktop token would show if a crop sent headers');
    final face = FaceRef.fromJson(
        _face(88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583]));
    await tester.pumpWidget(MaterialApp(
      home: MediaQuery(
        data: const MediaQueryData(devicePixelRatio: 2),
        child: Wrap(children: [
          FaceCrop(api: api, face: face, size: 72),
          FaceCrop(api: api, face: face, size: 20),
          FaceCrop(api: api, face: face, size: 200),
        ]),
      ),
    ));
    await tester.pumpAndSettle();

    final crops = [
      for (final image in tester.widgetList<Image>(find.byType(Image)))
        image.image as NetworkImage,
    ];
    // 72 × 2 = 144; 20 × 2 = 40 is raised to 48; 200 × 2 = 400 is cut to 320.
    expect([for (final c in crops) Uri.parse(c.url).queryParameters['size']],
        ['144', '48', '320']);
    for (final c in crops) {
      expect(c.url, startsWith('http://127.0.0.1:18083/people/crop?'));
      expect(c.headers, isNull);
    }
  });

  testWidgets('the sidebar lists 人物 between 相册 and 地图', (tester) async {
    SidebarPage? picked;
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: Sidebar(
          selected: SidebarPage.photos,
          onSelect: (p) => picked = p,
          serverRunning: true,
        ),
      ),
    ));

    final albums = tester.getTopLeft(find.text('相册')).dy;
    final people = tester.getTopLeft(find.text('人物')).dy;
    final map = tester.getTopLeft(find.text('地图')).dy;
    expect(albums < people && people < map, isTrue);

    await tester.tap(find.text('人物'));
    expect(picked, SidebarPage.people);
  });
}
