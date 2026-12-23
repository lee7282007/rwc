import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/person_photos_pager.dart';

const _momKey = 'p-7c9e6679-7425-40de-944b-e07fc1f90ae7';

// Photo ids are uuids, as the node makes them. The five shots of the burst
// share one second, so the node orders them by id: their first hex digits,
// 1 to 5, make _b1 < _b2 < … < _b5, and newest first starts at _b5.
const _b1 = '1d336088-59dc-4530-bc3b-88d682dc71b7';
const _b2 = '208bf5a0-f716-41e1-af9e-4a9a45ebece9';
const _b3 = '34c7db9a-8c4a-4f7a-80ed-8bbbb207154d';
const _b4 = '4c68fb8f-c21b-42ef-8f88-23e798b27488';
const _b5 = '50bb1510-df16-43c9-864e-4c7fba64fc96';
// Three photos on their own: a minute, three days and 400 days earlier.
const _s1 = '8abee4d7-5ed9-4e24-82f6-2293199cca8a';
const _s2 = '64c9335e-13f5-4687-8b02-e58ae2786e19';
const _s3 = '88233741-cfcc-4b0e-9fb3-78d8f7b65306';

// Each photo's SHA-256 (hex) and the phone's asset id (a PHAsset local
// identifier): one of each per photo.
const _checksums = {
  _b1: '93389b3c8eb52e6ed47877a7d5744f374c7b8856228769196c282c1c60e6f4ae',
  _b2: 'be85d395c39c67ff4fab8b091d62e283c10ed796e38ad3ff11ccd70956ec440c',
  _b3: 'fab920ec5e64c0d8288854855119ed74584414d2e816a1092279ca43e3d57ff5',
  _b4: '3e49050915aabc8b104bddb6f6ef4a0be619b649b44e928ca10dc47bcc439ba3',
  _b5: '62f5badd1090fe21b7286fbe8296a4882a5912b7ff5436f7fdcb09246f3345a9',
  _s1: 'd2e4bd7f5955c7a330ead7558163c3a51b4eac3f6d2dfcfa9c2e0448fe359000',
  _s2: 'fea8e4991d3da0af8a2e67fdcce9b31a9b1bb8377017d25d49b5d7880dcf6ef8',
  _s3: '89808aa27533ec5c3f02be5f3f7527d799655f73965ad35c06bc33fa4dcbad25',
};
const _assetIds = {
  _b1: '76414F91-95FF-4559-A3FD-2954C7EF6F15/L0/001',
  _b2: '1C26F0B8-C9DE-4A0E-96E1-5355D420FD58/L0/001',
  _b3: '87336DCB-1460-4C1A-A1C1-D7CCC84762BB/L0/001',
  _b4: 'F440E8D6-82CD-4FD7-99DF-7596BA3B6AE1/L0/001',
  _b5: 'FDF73B0C-2E34-49A6-BE24-5BB57006F8C2/L0/001',
  _s1: '523BAB58-15B5-4A03-8304-9FE0F93BA85B/L0/001',
  _s2: '75189638-1BCA-455C-90AD-9C9CBDA12E63/L0/001',
  _s3: '2CBB32C2-B9AC-4EC6-B46C-BFC0CFA62550/L0/001',
};

/// One photo of the person as the node lists it: `IMG_<number>.HEIC` from
/// the phone's camera.
class _Shot {
  _Shot(this.id, this.at, this.number);
  final String id;
  final DateTime at;
  final int number;

  Map<String, dynamic> toJson() => {
        'id': id,
        'filename': 'IMG_$number.HEIC',
        'mime_type': 'image/heic',
        'size': 2483017,
        'width': 4032,
        'height': 3024,
        'taken_at': at.toIso8601String(),
        'created_at': '2026-09-28T12:00:31Z',
        'checksum': _checksums[id],
        'has_thumb': true,
        'device_id': 'b0c6a1d2-7e3f-4a5b-8c9d-0e1f2a3b4c5d',
        'client_asset_id': _assetIds[id],
      };
}

/// GET /people/{key}/photos on the loopback port: newest first on
/// (time desc, id desc), resuming after (before, before_id). With
/// [ignoresBeforeId] it pages on the time alone and repeats the cursor's
/// second, so the pager must drop what it already has.
class _PersonNode implements HttpClientAdapter {
  _PersonNode(List<_Shot> shots, {this.ignoresBeforeId = false})
      : shots = [...shots]..sort((a, b) {
            final byTime = b.at.compareTo(a.at);
            return byTime != 0 ? byTime : b.id.compareTo(a.id);
          });

  final List<_Shot> shots;
  final bool ignoresBeforeId;
  final List<String> paths = [];
  final List<Map<String, dynamic>> queries = [];

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    paths.add(options.path);
    final q = Map<String, dynamic>.from(options.queryParameters);
    queries.add(q);
    final limit = q['limit'] as int;
    final before =
        q['before'] == null ? null : DateTime.parse(q['before'] as String);
    final beforeId = q['before_id'] as String?;
    final rest = shots.where((s) {
      if (before == null) return true;
      if (ignoresBeforeId || beforeId == null) return !s.at.isAfter(before);
      return s.at.isBefore(before) ||
          (s.at.isAtSameMomentAs(before) && s.id.compareTo(beforeId) < 0);
    }).toList();
    return ResponseBody.fromString(
      jsonEncode({
        'photos': [for (final s in rest.take(limit)) s.toJson()],
        'total': shots.length,
      }),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType]
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

PersonPhotosPager _pager(_PersonNode node, {int pageSize = 4}) {
  final api = ApiService('http://127.0.0.1:18081');
  api.localDio.httpClientAdapter = node;
  return PersonPhotosPager(api, _momKey, pageSize: pageSize);
}

void main() {
  final second = DateTime.utc(2026, 9, 28, 11, 42, 5);

  // A burst of five in one second, then three photos on their own.
  List<_Shot> shots() => [
        _Shot(_b1, second, 4821),
        _Shot(_b2, second, 4822),
        _Shot(_b3, second, 4823),
        _Shot(_b4, second, 4824),
        _Shot(_b5, second, 4825),
        _Shot(_s1, second.subtract(const Duration(minutes: 1)), 4820),
        _Shot(_s2, second.subtract(const Duration(days: 3)), 4815),
        _Shot(_s3, second.subtract(const Duration(days: 400)), 3402),
      ];

  test('pages on (time, id) and reads every photo once', () async {
    final node = _PersonNode(shots());
    final pager = _pager(node);

    expect(pager.hasMore, isTrue);
    final first = await pager.loadMore();
    expect([for (final p in first) p.id], [_b5, _b4, _b3, _b2]);
    expect(pager.total, 8);
    expect(node.paths.single, '/people/$_momKey/photos');
    expect(node.queries.single, {'limit': 4});

    final second2 = await pager.loadMore();
    expect([for (final p in second2) p.id], [_b1, _s1, _s2, _s3]);
    expect(node.queries.last['before'], '2026-09-28T11:42:05.000Z');
    expect(node.queries.last['before_id'], _b2);
    expect(node.queries.last['limit'], 4);

    // The second page was full, so one more (empty) page ends it.
    expect(await pager.loadMore(), isEmpty);
    expect(pager.hasMore, isFalse);
    expect([for (final p in pager.photos) p.id],
        [_b5, _b4, _b3, _b2, _b1, _s1, _s2, _s3]);
  });

  test('a short page ends it without another request', () async {
    final node = _PersonNode(shots());
    final pager = _pager(node, pageSize: 5);

    await pager.loadMore();
    await pager.loadMore();
    expect(pager.hasMore, isFalse);
    expect(node.queries, hasLength(2));
    expect(await pager.loadMore(), isEmpty);
    expect(node.queries, hasLength(2), reason: 'no request once at the end');
    expect(pager.photos, hasLength(8));
  });

  test('photos it already has are dropped, and a page of nothing new ends it',
      () async {
    final node = _PersonNode(shots(), ignoresBeforeId: true);
    final pager = _pager(node);

    var guard = 0;
    while (pager.hasMore) {
      if (++guard > 20) fail('the pager never stopped');
      await pager.loadMore();
    }
    final ids = [for (final p in pager.photos) p.id];
    expect(ids.toSet(), hasLength(ids.length));
    expect(ids, [_b5, _b4, _b3, _b2]);
  });
}
