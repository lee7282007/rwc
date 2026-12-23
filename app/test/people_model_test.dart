import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/person.dart';

// Keys and ids in the node's formats: persons are "p-<uuid>", unnamed groups
// "g-<n>", photos are uuids, boxes are normalized with 4 decimals.
const _momKey = 'p-7c9e6679-7425-40de-944b-e07fc1f90ae7';
const _meKey = 'p-1b4e28ba-2fa1-41d2-883f-0016d3cca427';
const _hiddenKey = 'p-9a1f0c2e-6d3b-4f7a-8e5c-2b7d9f1a3c64';
const _beach = '3f2a9c1e-5b7d-4e8a-9c0f-1a2b3c4d5e6f';
const _dinner = 'c8d1e4b2-0a7f-4c3e-9b5d-6e2f1a8c7d40';

Map<String, dynamic> _face(int id, String photo, List<double> box,
        {bool confirmed = false}) =>
    {
      'face_id': id,
      'photo_id': photo,
      'box': box,
      if (confirmed) 'confirmed': true,
    };

/// The card of 王秀兰 (称呼 妈妈) as GET /people sends it.
final Map<String, dynamic> _momCard = {
  'key': _momKey,
  'name': '王秀兰',
  'aliases': ['妈妈', '老妈'],
  'is_me': false,
  'hidden': false,
  'named': true,
  'photo_count': 1284,
  'face_count': 1391,
  'co_me': 402,
  'cover': _face(88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583]),
  'last_at': '2026-09-28T11:42:05Z',
};

void main() {
  group('FaceRef', () {
    test('reads the box and the confirmed flag', () {
      final f = FaceRef.fromJson(_face(
          88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583],
          confirmed: true));
      expect(f.faceId, 88231);
      expect(f.photoId, _beach);
      expect([f.x, f.y, f.w, f.h], [0.4123, 0.2201, 0.1187, 0.1583]);
      expect(f.confirmed, isTrue);
    });

    test('missing fields read as zero', () {
      final f = FaceRef.fromJson(const {});
      expect(f.faceId, 0);
      expect(f.photoId, '');
      expect([f.x, f.y, f.w, f.h], [0, 0, 0, 0]);
      expect(f.confirmed, isFalse);
    });

    test('writes the request shape the node keys marks on', () {
      const f = FaceRef(
          faceId: 412, photoId: _dinner, x: 0.41, y: 0.22, w: 0.12, h: 0.16);
      expect(f.toJson(), {
        'face_id': 412,
        'photo_id': _dinner,
        'box': [0.41, 0.22, 0.12, 0.16],
      });
      expect(FaceRef.fromJson(f.toJson()).boxParam, f.boxParam);
    });

    test('boxParam has 4 decimals', () {
      const f = FaceRef(
          faceId: 412, photoId: _dinner, x: 0.41, y: 0.22, w: 0.12, h: 0.16);
      expect(f.boxParam, '0.4100,0.2200,0.1200,0.1600');
      const g =
          FaceRef(faceId: 7, photoId: _dinner, x: 0, y: 0.95, w: 0.08, h: 0.05);
      expect(g.boxParam, '0.0000,0.9500,0.0800,0.0500');
    });
  });

  group('PersonCard', () {
    test('reads every field; times stay UTC instants', () {
      final c = PersonCard.fromJson(_momCard);
      expect(c.key, _momKey);
      expect(c.name, '王秀兰');
      expect(c.aliases, ['妈妈', '老妈']);
      expect(c.isMe, isFalse);
      expect(c.hidden, isFalse);
      expect(c.named, isTrue);
      expect(c.photoCount, 1284);
      expect(c.faceCount, 1391);
      expect(c.coMe, 402);
      expect(c.cover!.faceId, 88231);
      expect(c.lastAt, DateTime.utc(2026, 9, 28, 11, 42, 5));
      expect(c.lastAt!.isUtc, isTrue);
      expect(c.displayName, '王秀兰');
    });

    test('missing fields: no cover, no time, 未命名', () {
      final c = PersonCard.fromJson(const {'key': 'g-7'});
      expect(c.key, 'g-7');
      expect(c.name, '');
      expect(c.aliases, isEmpty);
      expect(c.photoCount, 0);
      expect(c.cover, isNull);
      expect(c.lastAt, isNull);
      expect(c.displayName, '未命名');
    });

    test('displayName: the name, else 我, else 未命名', () {
      expect(
          PersonCard.fromJson(const {'key': _meKey, 'is_me': true}).displayName,
          '我');
      expect(
          PersonCard.fromJson(
              const {'key': _meKey, 'name': '李明', 'is_me': true}).displayName,
          '李明');
      expect(
          PersonCard.fromJson(const {
            'key': 'g-12',
            'aliases': ['表哥']
          }).displayName,
          '未命名');
    });

    test('a nanosecond time from Go parses to the microsecond', () {
      final c = PersonCard.fromJson(
          const {'key': 'g-12', 'last_at': '2026-05-02T09:14:07.123456789Z'});
      expect(c.lastAt, DateTime.utc(2026, 5, 2, 9, 14, 7, 123, 456));
    });
  });

  group('PeopleOverview', () {
    test('reads every section', () {
      // As the node sends it once grouped, while photos are still being read:
      // nobody is me yet (so nobody shares moments with me), and it asks
      // about g-12, the one unnamed person who shows up often.
      final o = PeopleOverview.fromJson({
        'enabled': true,
        'ready': true,
        'progress': {'done': 1200, 'total': 19237},
        'me_prompt': {
          'key': 'g-12',
          'faces': [
            _face(4410, _beach, [0.5512, 0.1804, 0.0921, 0.1228]),
            _face(4417, _dinner, [0.2210, 0.3105, 0.1040, 0.1387]),
          ],
        },
        'unnamed_frequent': 1,
        'people': [
          {..._momCard, 'co_me': 0},
          {'key': 'g-12', 'photo_count': 37},
        ],
        'others': [
          {'key': 'g-41', 'photo_count': 2},
        ],
        'others_total': 233,
        'hidden': [
          {'key': _hiddenKey, 'name': '张伟', 'hidden': true, 'named': true},
        ],
        'undo': {'summary': '起名：王秀兰'},
      });
      expect(o.enabled, isTrue);
      expect(o.ready, isTrue);
      expect(o.done, 1200);
      expect(o.total, 19237);
      expect(o.mePrompt!.key, 'g-12');
      expect([for (final f in o.mePrompt!.faces) f.faceId], [4410, 4417]);
      expect(o.unnamedFrequent, 1);
      expect([for (final c in o.people) c.key], [_momKey, 'g-12']);
      expect([for (final c in o.others) c.key], ['g-41']);
      expect(o.othersTotal, 233);
      expect([for (final c in o.hidden) c.key], [_hiddenKey]);
      expect(o.undoSummary, '起名：王秀兰');
    });

    test('null me_prompt and undo, and missing everything', () {
      final o = PeopleOverview.fromJson(
          const {'enabled': true, 'me_prompt': null, 'undo': null});
      expect(o.mePrompt, isNull);
      expect(o.undoSummary, isNull);

      final empty = PeopleOverview.fromJson(const {});
      expect(empty.enabled, isFalse);
      expect(empty.ready, isFalse);
      expect(empty.done, 0);
      expect(empty.total, 0);
      expect(empty.unnamedFrequent, 0);
      expect(empty.people, isEmpty);
      expect(empty.others, isEmpty);
      expect(empty.othersTotal, 0);
      expect(empty.hidden, isEmpty);
    });
  });

  group('PersonDetail', () {
    test('reads the card keys and the detail keys', () {
      final d = PersonDetail.fromJson({
        ..._momCard,
        'faces': [
          _face(88231, _beach, [0.4123, 0.2201, 0.1187, 0.1583],
              confirmed: true),
          _face(90112, _dinner, [0.6011, 0.2840, 0.0960, 0.1280]),
        ],
        'face_total': 1391,
        'first_at': '2012-03-17T02:05:44Z',
        'years': [
          {'year': 2012, 'count': 31},
          {'year': 2026, 'count': 140},
        ],
        // Linked to WeChat only, so the node may still suggest a phone
        // contact (never once a phone contact is linked).
        'links': [
          {
            'kind': 'wechat',
            'ref': 'wxid_k3m9x2p7q1',
            'name': '妈妈',
            'subtitle': '秀兰'
          },
        ],
        'suggestions': [
          {'kind': 'phone_contact', 'ref': '31', 'name': '王秀芳', 'subtitle': ''},
        ],
        'merged_from': [
          {'key': 'p-0d5c3a8e-4b1f-4e6a-9c2d-7f8e1a2b3c4d', 'name': '老妈'},
        ],
      });
      expect(d.card.key, _momKey);
      expect(d.card.name, '王秀兰');
      expect(d.card.photoCount, 1284);
      expect([for (final f in d.faces) f.faceId], [88231, 90112]);
      expect(d.faces.first.confirmed, isTrue);
      expect(d.faces.last.confirmed, isFalse);
      expect(d.faceTotal, 1391);
      expect(d.firstAt, DateTime.utc(2012, 3, 17, 2, 5, 44));
      expect([for (final y in d.years) '${y.year}:${y.count}'],
          ['2012:31', '2026:140']);
      expect(d.links.single.kind, 'wechat');
      expect(d.links.single.ref, 'wxid_k3m9x2p7q1');
      expect(d.links.single.name, '妈妈');
      expect(d.links.single.subtitle, '秀兰');
      expect(d.suggestions.single.name, '王秀芳');
      expect(d.mergedFrom.single.name, '老妈');
    });

    test('missing detail keys are empty', () {
      final d = PersonDetail.fromJson(const {'key': 'g-12'});
      expect(d.card.key, 'g-12');
      expect(d.faces, isEmpty);
      expect(d.faceTotal, 0);
      expect(d.firstAt, isNull);
      expect(d.years, isEmpty);
      expect(d.links, isEmpty);
      expect(d.suggestions, isEmpty);
      expect(d.mergedFrom, isEmpty);
    });
  });

  group('MePrompt, YearCount and PersonLink', () {
    test('missing fields read as empty lists, 0 and empty strings', () {
      final m = MePrompt.fromJson(const {'key': 'g-3'});
      expect(m.key, 'g-3');
      expect(m.faces, isEmpty);
      expect(MePrompt.fromJson(const {}).key, '');

      final y = YearCount.fromJson(const {});
      expect(y.year, 0);
      expect(y.count, 0);

      final l = PersonLink.fromJson(
          const {'kind': 'wechat', 'ref': 'wxid_k3m9x2p7q1'});
      expect(l.kind, 'wechat');
      expect(l.ref, 'wxid_k3m9x2p7q1');
      expect(l.name, '');
      expect(l.subtitle, '');
      final none = PersonLink.fromJson(const {});
      expect([none.kind, none.ref, none.name, none.subtitle], ['', '', '', '']);
    });

    test('a short me_prompt, year, link or contact reads through its parent',
        () {
      final o = PeopleOverview.fromJson(const {
        'enabled': true,
        'ready': true,
        'me_prompt': {'key': 'g-12'},
      });
      expect(o.mePrompt!.key, 'g-12');
      expect(o.mePrompt!.faces, isEmpty);

      final d = PersonDetail.fromJson(const {
        'key': _momKey,
        'years': [
          {'year': 2019},
          {'count': 12},
        ],
        'links': [
          {'kind': 'wechat', 'ref': 'wxid_k3m9x2p7q1'},
        ],
        'suggestions': [
          {'kind': 'phone_contact', 'ref': '31', 'name': '王秀芳'},
        ],
      });
      expect([for (final y in d.years) '${y.year}:${y.count}'],
          ['2019:0', '0:12']);
      expect(d.links.single.ref, 'wxid_k3m9x2p7q1');
      expect(d.links.single.name, '');
      expect(d.links.single.subtitle, '');
      expect(d.suggestions.single.name, '王秀芳');
      expect(d.suggestions.single.subtitle, '');

      final s = PeopleContactSearch.fromJson(const {
        'wechat': {
          'available': true,
          'results': [
            {'kind': 'wechat', 'ref': 'wxid_k3m9x2p7q1', 'name': '王秀兰'},
          ],
        },
      });
      expect(s.wechatAvailable, isTrue);
      expect(s.wechat.single.name, '王秀兰');
      expect(s.wechat.single.subtitle, '');
      expect(s.phoneAvailable, isFalse);
      expect(s.phone, isEmpty);
    });
  });

  test('FacePage reads faces and total', () {
    final p = FacePage.fromJson({
      'faces': [
        _face(91002, _beach, [0.1000, 0.2000, 0.0500, 0.0700]),
      ],
      'total': 1391,
    });
    expect(p.faces.single.faceId, 91002);
    expect(p.total, 1391);
    final empty = FacePage.fromJson(const {});
    expect(empty.faces, isEmpty);
    expect(empty.total, 0);
  });

  test('PeopleContactSearch reads both halves', () {
    final s = PeopleContactSearch.fromJson({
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
    expect(s.phoneAvailable, isTrue);
    expect(s.phone.single.ref, '12');
    expect(s.wechatAvailable, isFalse);
    expect(s.wechat, isEmpty);

    final ContactCandidate c = s.phone.single;
    expect(c.kind, 'phone_contact');

    final empty = PeopleContactSearch.fromJson(const {});
    expect(empty.phoneAvailable, isFalse);
    expect(empty.phone, isEmpty);
    expect(empty.wechatAvailable, isFalse);
    expect(empty.wechat, isEmpty);
  });

  test('PeopleWrite and PeopleApiException', () {
    final w = PeopleWrite.fromJson(const {'key': _momKey, 'summary': '起名：王秀兰'});
    expect(w.key, _momKey);
    expect(w.summary, '起名：王秀兰');
    expect(PeopleWrite.fromJson(const {}).summary, '');

    const e = PeopleApiException('bad_request', '名字不能为空，最多 40 个字');
    expect(e.code, 'bad_request');
    expect(e.toString(), '名字不能为空，最多 40 个字');
  });
}
