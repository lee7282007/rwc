import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/documents/document_models.dart';
import 'package:rwc_app/materials/material_models.dart';
import 'package:rwc_app/services/api_service.dart';

void main() {
  late HttpServer node;
  late ApiService api;
  late List<String> asked;
  late Future<void> Function(HttpRequest) answer;

  Future<void> json(HttpRequest r, int status, Object body) {
    r.response.statusCode = status;
    r.response.headers.contentType = ContentType.json;
    r.response.write(jsonEncode(body));
    return r.response.close();
  }

  setUp(() async {
    asked = [];
    node = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    node.listen((r) async {
      asked.add('${r.method} ${Uri.decodeFull(r.uri.toString())}');
      await answer(r);
    });
    api = ApiService('http://127.0.0.1:${node.port}',
        localToken: 'local', accessToken: 'account');
  });
  tearDown(() => node.close(force: true));

  test('lists a folder with what is below it', () async {
    answer = (r) => json(r, 200, {
          'materials': [
            {
              'id': 7,
              'folder': '惯导/录屏',
              'name': 'a.webm',
              'ext': 'webm',
              'kind': 'video',
              'size': 12,
              'mtime_ms': 99,
              'width': 1920,
              'height': 1080,
              'duration_ms': 65000,
              'thumb_status': 'ready',
              'rel_path': 'materials/惯导/录屏/a.webm',
            }
          ],
          'root': '/data/materials',
        });
    final got = await api.listMaterials(
        folder: '惯导', kind: materialVideo, query: 'a', offset: 200);
    expect(asked.single,
        'GET /api/materials?folder=惯导&recursive=1&kind=video&q=a&limit=200&offset=200');
    expect(got.root, '/data/materials');
    final m = got.items.single;
    expect(
        (m.id, m.place, m.durationMs, m.thumbReady), (7, '惯导/录屏', 65000, true));
    expect(api.materialThumbUrl(m), endsWith('/api/materials/7/thumb?v=99'));
  });

  test('folders say whether the node is still looking', () async {
    answer = (r) => json(r, 200, {
          'folders': [
            {'folder': '惯导', 'count': 3, 'skipped': 1}
          ],
          'scanning': true,
        });
    final got = await api.materialFolders();
    expect(got.scanning, isTrue);
    expect((got.folders.single.folder, got.folders.single.skipped), ('惯导', 1));
  });

  test('an upload sends the folder before the file', () async {
    final dir = await Directory.systemTemp.createTemp('material-upload');
    addTearDown(() => dir.delete(recursive: true));
    final file = File('${dir.path}/a.png')..writeAsStringSync('PICTURE');
    late String body;
    answer = (r) async {
      body = await utf8.decodeStream(r);
      await json(r, 201, {
        'material': {'id': 1, 'folder': '惯导', 'name': 'a.png', 'kind': 'image'}
      });
    };
    final m = await api.uploadMaterial(file.path, folder: '惯导', name: 'a.png');
    expect(m.id, 1);
    expect(body.indexOf('惯导'), greaterThan(0));
    expect(body.indexOf('惯导'), lessThan(body.indexOf('PICTURE')));
  });

  test('play: how far it is, then ready, reading one byte only', () async {
    answer = (r) => json(r, 202, {'status': 'preparing', 'percent': 40});
    expect(await api.materialPlayPercent(7), 40);
    answer = (r) async {
      expect(r.headers.value('range'), 'bytes=0-0');
      r.response.statusCode = 206;
      r.response.add([0]);
      await r.response.close();
    };
    expect(await api.materialPlayPercent(7), isNull);
  });

  test('a refusal says what the node said', () async {
    answer = (r) => json(r, 409, {'error': '这个位置已经有同名的了'});
    expect(
        api.moveMaterialFolder('a', 'b'),
        throwsA(isA<DocsException>()
            .having((e) => e.message, 'message', '这个位置已经有同名的了')
            .having((e) => e.status, 'status', 409)));
  });
}
