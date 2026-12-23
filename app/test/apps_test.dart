import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/apps/app_bridge.dart';
import 'package:rwc_app/apps/app_cache.dart';
import 'package:rwc_app/apps/app_client.dart';
import 'package:rwc_app/apps/app_models.dart';
import 'package:rwc_app/apps/app_server.dart';
import 'package:rwc_app/apps/apps_screen.dart';

const _vocab = InstalledApp(
  id: 'local.vocab',
  rev: 2,
  latestRev: 2,
  manifest: AppManifest(id: 'local.vocab', name: '背单词', version: '1.0.0'),
);

/// A node holding the files of local.vocab rev 2, recording the calls.
class FakeApps implements AppsStore {
  FakeApps(this.content);

  final Map<String, List<int>> content;
  final calls = <String>[];
  int rawReads = 0;
  bool corrupt = false;
  AppsSnapshot snap = const AppsSnapshot();

  @override
  Future<AppsSnapshot> snapshot() async => snap;

  @override
  Future<List<AppFileEntry>> files(String id, int rev) async => [
        for (final e in content.entries)
          AppFileEntry(
              path: e.key,
              sha256: sha256.convert(e.value).toString(),
              size: e.value.length)
      ];

  @override
  Future<Uint8List> raw(String id, int rev, String path) async {
    rawReads++;
    final data = [...content[path]!];
    if (corrupt) data.add(0);
    return Uint8List.fromList(data);
  }

  @override
  Future<Object?> call(String id, String method, Object? args) async {
    calls.add('$id $method ${jsonEncode(args)}');
    if (method == 'memo.add') {
      throw const AppCallException('permission_denied', '需要权限 memo.write');
    }
    return {'ok': method};
  }

  @override
  Future<InstalledApp> grant(String id, List<String> granted, {int rev = 0}) =>
      throw UnimplementedError();
  @override
  Future<InstalledApp> rollback(String id) => throw UnimplementedError();
  @override
  Future<InstalledApp> setEnabled(String id, bool enabled) =>
      throw UnimplementedError();
  @override
  Future<void> remove(String id) => throw UnimplementedError();
  @override
  Future<List<String>> setTabs(List<String> tabs) => throw UnimplementedError();
}

void main() {
  group('models', () {
    test('an app and its waiting version parse from the node', () {
      final s = AppsSnapshot.fromJson(jsonDecode('''
        {"apps":[{"id":"local.vocab","source":"local","enabled":true,"rev":0,"latest_rev":1,
          "granted":[],"pending":{"rev":1,"needs":["memo.write","net:https://api.x.com"],
          "created_by":"Mac mini · Claude Code",
          "manifest":{"id":"local.vocab","name":"背单词","version":"1.0.0","api":1,"entry":"index.html",
            "permissions":["memo.write"],"network":["https://api.x.com"]}}}],
         "tabs":["builtin:work","app:local.vocab"],"api":1}''')
          as Map<String, dynamic>);
      final a = s.app('local.vocab')!;
      expect(a.runnable, isFalse);
      expect(a.name, '背单词');
      expect(a.pending!.needs.map(describeGrant),
          ['往你的备忘录里加待办', '访问 https://api.x.com']);
      // Its tab stays, to ask.
      expect(resolveTabs(s), ['builtin:work', 'app:local.vocab', 'builtin:me']);
      expect(AppsSnapshot.fromJson(s.toJson()).app('local.vocab')!.pending!.rev,
          1);
    });

    test('the tabs fall back and keep 我的 last', () {
      expect(resolveTabs(null), [...defaultTabs, meTab]);
      const off = AppsSnapshot(
        apps: [InstalledApp(id: 'local.a', enabled: false, rev: 1)],
        tabs: ['app:local.a', 'app:local.gone', 'builtin:nope'],
      );
      expect(resolveTabs(off), [...defaultTabs, meTab]);
      const five = AppsSnapshot(
        apps: [_vocab],
        tabs: [
          'builtin:work',
          'builtin:work',
          'app:local.vocab',
          'builtin:photos',
          'builtin:audio'
        ],
      );
      expect(resolveTabs(five).length, 5);
      expect(tabLabel('app:local.vocab', five), '背单词');
      expect(tabLabel(audioTab, five), '音频');
    });
  });

  group('cache', () {
    test('downloads once, checks every file, keeps the version before',
        () async {
      final root = await Directory.systemTemp.createTemp('apps');
      addTearDown(() => root.delete(recursive: true));
      final store = FakeApps({
        'index.html': utf8.encode('<h1>hi</h1>'),
        'js/app.js': utf8.encode('go()'),
      });
      final cache = AppCache(store, root: root);
      final dir = await cache.ensure('local.vocab', 2);
      expect(File('${dir.path}/js/app.js').readAsStringSync(), 'go()');
      final reads = store.rawReads;
      await cache.ensure('local.vocab', 2);
      expect(store.rawReads, reads, reason: 'a complete version is kept');

      await cache.ensure('local.vocab', 3);
      await cache.ensure('local.vocab', 4);
      final kept = root
          .listSync(recursive: false)
          .expand((d) => (d as Directory).listSync())
          .map((e) => e.path.split(Platform.pathSeparator).last)
          .toSet();
      expect(kept, {'3', '4'});

      store.corrupt = true;
      await expectLater(
          cache.ensure('local.vocab', 5), throwsA(isA<AppCallException>()));
      expect(await cache.cached('local.vocab', 5), isNull);
    });

    test('refuses a path that leaves the app folder', () async {
      final root = await Directory.systemTemp.createTemp('apps');
      addTearDown(() => root.delete(recursive: true));
      final cache = AppCache(
          FakeApps({
            '../escape.js': [1]
          }),
          root: root);
      await expectLater(
          cache.ensure('local.vocab', 1), throwsA(isA<AppCallException>()));
      expect(safeAppPath('a/b.js'), isTrue);
      expect(safeAppPath('.hidden'), isFalse);
      expect(safeAppPath('a/../b'), isFalse);
    });
  });

  group('server', () {
    late Directory dir;
    late AppServer server;
    final client = HttpClient();

    setUp(() async {
      dir = await Directory.systemTemp.createTemp('app');
      File('${dir.path}/index.html').writeAsStringSync(
          '<html><head lang="zh"><title>x</title></head></html>');
      File('${dir.path}/app.js').writeAsStringSync('go()');
      server = await AppServer.start(dir,
          entry: 'index.html',
          bridgeJs: '/*bridge*/',
          network: ['https://api.x.com']);
    });

    tearDown(() async {
      await server.close();
      await dir.delete(recursive: true);
    });

    Future<(int, String, HttpHeaders)> get(String path, {String? host}) async {
      final req = await client.getUrl(Uri.parse('${server.origin}$path'));
      if (host != null) req.headers.set(HttpHeaders.hostHeader, host);
      final res = await req.close();
      return (res.statusCode, await utf8.decodeStream(res), res.headers);
    }

    test('serves the files with the CSP header and the bridge first', () async {
      final (code, body, headers) = await get('/');
      expect(code, 200);
      expect(
          body,
          startsWith(
              '<html><head lang="zh"><script src="/__rwc/bridge.js"></script><title>'));
      final csp = headers.value('content-security-policy')!;
      expect(csp, contains("connect-src 'self' https://api.x.com"));
      expect(csp, contains("frame-src 'none'"));
      expect((await get('/app.js')).$2, 'go()');
      expect((await get('/__rwc/bridge.js')).$2, '/*bridge*/');
    });

    test('refuses other hosts and paths outside the app', () async {
      expect((await get('/app.js', host: 'evil.example:80')).$1, 403);
      expect((await get('/../secret')).$1, 404);
      expect((await get('/.hidden')).$1, 404);
      expect((await get('/missing.js')).$1, 404);
    });

    test('injectBridge without a head', () {
      expect(injectBridge('<p>x</p>'),
          '<script src="/__rwc/bridge.js"></script><p>x</p>');
    });
  });

  group('bridge', () {
    test('sends calls as this app and settles the page', () async {
      final store = FakeApps({});
      final js = <String>[];
      final toasts = <String>[];
      var ready = false;
      final bridge = AppBridge(
        app: _vocab,
        store: store,
        runJavaScript: (s) async => js.add(s),
        toast: toasts.add,
        onReady: () => ready = true,
      );
      await bridge.handle(jsonEncode({
        'id': 1,
        'method': 'storage.get',
        'args': {'key': 'n'}
      }));
      expect(store.calls, ['local.vocab storage.get {"key":"n"}']);
      expect(js.last, 'window.__rwcSettle(1, true, {"ok":"storage.get"});');

      await bridge.handle(jsonEncode({
        'id': 2,
        'method': 'memo.add',
        'args': {'text': 'x'}
      }));
      expect(js.last,
          contains('window.__rwcSettle(2, false, {"code":"permission_denied"'));

      await bridge.handle(jsonEncode({
        'id': 3,
        'method': 'ui.toast',
        'args': {'text': '好'}
      }));
      expect(toasts, ['好']);
      expect(store.calls.length, 2, reason: 'ui calls stay on the phone');

      await bridge.handle(jsonEncode({'id': 0, 'method': 'ready'}));
      expect(ready, isTrue);
      await bridge.handle('not json');
    });

    test('the script carries the app, the theme and api 1', () {
      final s = appBridgeScript(_vocab);
      expect(s, contains('"id":"local.vocab"'));
      expect(s, contains('api: 1'));
      expect(s, contains('"accent":"#ffb454"'));
      expect(s, contains('RWCBridge'));
    });
  });
}
