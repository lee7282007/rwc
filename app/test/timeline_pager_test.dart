import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/timeline_pager.dart';

/// One photo as the node lists it.
class _Row {
  final String id;
  final DateTime at;

  /// No capture time: the node sorts it by upload time.
  final bool uploadedOnly;
  _Row(this.id, this.at, {this.uploadedOnly = false});

  Map<String, dynamic> toJson() => {
        'id': id,
        'filename': '$id.jpg',
        'mime_type': 'image/jpeg',
        'size': 1,
        'checksum': '$id-sum',
        'has_thumb': true,
        if (!uploadedOnly) 'taken_at': at.toIso8601String(),
        'created_at': uploadedOnly
            ? at.toIso8601String()
            : DateTime.utc(2026, 9, 1).toIso8601String(),
      };
}

/// A node in a box serving GET /api/photos newest first on (time, id).
///
/// A current node resumes after (before, before_id). An old one ignores
/// before_id: it returns what is strictly older than before, or, with
/// [repeatsCursorSecond], the cursor's own second again too — what it does
/// for photos without a capture time.
class _TimelineNode implements HttpClientAdapter {
  _TimelineNode(List<_Row> rows,
      {this.knowsBeforeId = true, this.repeatsCursorSecond = false})
      : rows = [...rows]..sort((a, b) {
            final byTime = b.at.compareTo(a.at);
            return byTime != 0 ? byTime : b.id.compareTo(a.id);
          });

  final List<_Row> rows;
  final bool knowsBeforeId;
  final bool repeatsCursorSecond;
  final List<Map<String, dynamic>> queries = [];

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    final q = Map<String, dynamic>.from(options.queryParameters);
    queries.add(q);
    if (options.path == '/api/albums/al') {
      return _json({'album': {}, 'photos': [], 'next_cursor': ''});
    }
    final limit = q['limit'] as int;
    final before =
        q['before'] == null ? null : DateTime.parse(q['before'] as String);
    final beforeId = q['before_id'] as String?;
    final after = rows.where((r) {
      if (before == null) return true;
      if (knowsBeforeId && beforeId != null) {
        return r.at.isBefore(before) ||
            (r.at.isAtSameMomentAs(before) && r.id.compareTo(beforeId) < 0);
      }
      if (repeatsCursorSecond) return !r.at.isAfter(before);
      return r.at.isBefore(before);
    }).toList();
    final page = after.take(limit).toList();
    final full = page.length == limit;
    return _json({
      'photos': [for (final r in page) r.toJson()],
      'next_cursor': full ? page.last.at.toIso8601String() : '',
      if (knowsBeforeId) 'next_before_id': full ? page.last.id : '',
      'total': rows.length,
    });
  }

  ResponseBody _json(Object body) => ResponseBody.fromString(
        jsonEncode(body),
        200,
        headers: {
          Headers.contentTypeHeader: [Headers.jsonContentType]
        },
      );

  @override
  void close({bool force = false}) {}
}

ApiService _api(HttpClientAdapter node) {
  final api = ApiService('http://node.test', accessToken: 'tok');
  api.dio.httpClientAdapter = node;
  return api;
}

Future<List<String>> _readAll(TimelinePager pager) async {
  var guard = 0;
  while (pager.hasMore) {
    if (++guard > 50) fail('the pager never stopped');
    await pager.loadMore();
  }
  return [for (final p in pager.photos) p.id];
}

void main() {
  final second = DateTime.utc(2026, 7, 1, 12, 0, 5);

  // Seven photos of one second (a burst), five more of another sorted by
  // upload time only, and three on their own.
  List<_Row> library() => [
        _Row('s1', second.add(const Duration(seconds: 2))),
        for (var i = 1; i <= 7; i++) _Row('a$i', second),
        for (var i = 1; i <= 5; i++)
          _Row('c$i', second.subtract(const Duration(seconds: 2)),
              uploadedOnly: true),
        _Row('s2', second.subtract(const Duration(minutes: 1))),
        _Row('s3', second.subtract(const Duration(minutes: 2))),
      ];

  test('reads every photo once even where a page ends inside a second',
      () async {
    final node = _TimelineNode(library());
    final pager = TimelinePager(_api(node), pageSize: 4, scope: 'all');

    final ids = await _readAll(pager);

    expect(ids, [for (final r in node.rows) r.id]);
    expect(pager.total, 15);
    // 15 photos in pages of 4: the short fourth page is the end.
    expect(node.queries, hasLength(4));
    expect(node.queries.first.containsKey('before'), isFalse);
    expect(node.queries.first.containsKey('before_id'), isFalse);
    for (var i = 1; i < node.queries.length; i++) {
      final last = pager.photos[i * 4 - 1];
      expect(node.queries[i]['before'],
          last.displayDate.toUtc().toIso8601String());
      expect(node.queries[i]['before_id'], last.id);
      expect(node.queries[i]['scope'], 'all');
      expect(node.queries[i]['limit'], 4);
    }
  });

  test('keeps paging when a whole page shares one second', () async {
    final node = _TimelineNode([
      for (var i = 10; i < 30; i++) _Row('b$i', second),
      _Row('older', second.subtract(const Duration(seconds: 1))),
    ]);
    final ids = await _readAll(TimelinePager(_api(node), pageSize: 4));
    expect(ids, [for (final r in node.rows) r.id]);
  });

  test('stops after the empty page that follows an exactly full one', () async {
    final node = _TimelineNode([
      for (var i = 0; i < 8; i++)
        _Row('p$i', second.subtract(Duration(seconds: i))),
    ]);
    final pager = TimelinePager(_api(node), pageSize: 4);

    expect(await _readAll(pager), hasLength(8));
    expect(node.queries, hasLength(3));
    expect(await pager.loadMore(), isEmpty);
    expect(node.queries, hasLength(3), reason: 'no request once at the end');
  });

  test('an old node that ignores before_id still ends, without repeats',
      () async {
    // It hands the cursor's second back: a page made of one second comes
    // back whole, and the pager must stop rather than load it forever.
    final repeating = _TimelineNode([
      for (var i = 0; i < 6; i++) _Row('u$i', second, uploadedOnly: true),
    ], knowsBeforeId: false, repeatsCursorSecond: true);
    final pager = TimelinePager(_api(repeating), pageSize: 4);
    final ids = await _readAll(pager);
    expect(ids.toSet(), hasLength(ids.length));
    expect(ids, hasLength(4));

    // Strictly older than the time: the rest of the second is skipped, as
    // it always was against such a node, and paging carries on past it.
    final strict = _TimelineNode(library(), knowsBeforeId: false);
    final seen = await _readAll(TimelinePager(_api(strict), pageSize: 4));
    expect(seen.toSet(), hasLength(seen.length));
    expect(seen.last, 's3');
  });

  test('an album page asks to resume after the photo it ended on', () async {
    final node = _TimelineNode([]);
    await _api(node).getAlbumDetail('al',
        before: DateTime.utc(2026, 10, 3, 4), beforeId: 'b3', limit: 100);
    expect(node.queries.single['before'], '2026-10-03T04:00:00.000Z');
    expect(node.queries.single['before_id'], 'b3');
  });
}
