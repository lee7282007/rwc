import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import 'app_cache.dart';

/// The Content-Security-Policy every app response carries. Sent as a
/// header, so the page cannot take it off: no outside scripts, styles,
/// fonts, images or frames, and fetch only to the app's own files and the
/// outside sites the owner agreed to.
String appContentSecurityPolicy(List<String> network) {
  final connect = ["'self'", ...network].join(' ');
  return [
    "default-src 'self'",
    "script-src 'self' 'unsafe-inline'",
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data: blob:",
    "media-src 'self' data: blob:",
    "font-src 'self' data:",
    'connect-src $connect',
    "worker-src 'self' blob:",
    "frame-src 'none'",
    "object-src 'none'",
    "form-action 'none'",
    "base-uri 'none'",
  ].join('; ');
}

/// Where the bridge script is served, and put into the app's HTML pages.
const String appBridgePath = '__rwc/bridge.js';

const Map<String, String> _types = {
  '.html': 'text/html; charset=utf-8',
  '.htm': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json',
  '.txt': 'text/plain; charset=utf-8',
  '.csv': 'text/csv; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.gif': 'image/gif',
  '.webp': 'image/webp',
  '.ico': 'image/x-icon',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.ttf': 'font/ttf',
  '.mp3': 'audio/mpeg',
  '.m4a': 'audio/mp4',
  '.wav': 'audio/wav',
  '.mp4': 'video/mp4',
  '.wasm': 'application/wasm',
};

String appContentType(String path) =>
    _types[p.extension(path).toLowerCase()] ?? 'application/octet-stream';

final RegExp _headTag = RegExp(r'<head(\s[^>]*)?>', caseSensitive: false);

/// [html] with the bridge script as the first thing in its head, so
/// window.rwc exists before any of the app's own scripts run.
String injectBridge(String html) {
  const tag = '<script src="/$appBridgePath"></script>';
  final m = _headTag.firstMatch(html);
  if (m != null) return html.replaceRange(m.end, m.end, tag);
  return '$tag$html';
}

/// One app version served read-only on 127.0.0.1 for its WebView. Each app
/// gets its own port, so each is its own origin: apps cannot read each
/// other's localStorage or cookies.
class AppServer {
  AppServer._(this._server, this._dir, this._entry, this._bridgeJs, this._csp);

  final HttpServer _server;
  final Directory _dir;
  final String _entry;
  final String _bridgeJs;
  final String _csp;

  int get port => _server.port;
  String get origin => 'http://127.0.0.1:$port';
  Uri get entryUri => Uri.parse('$origin/$_entry');

  static Future<AppServer> start(
    Directory dir, {
    required String entry,
    required String bridgeJs,
    List<String> network = const [],
  }) async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final s = AppServer._(
        server, dir, entry, bridgeJs, appContentSecurityPolicy(network));
    server.listen(s._handle, onError: (_) {});
    return s;
  }

  Future<void> _handle(HttpRequest req) async {
    final res = req.response;
    try {
      res.headers
        ..set('Content-Security-Policy', _csp)
        ..set('X-Content-Type-Options', 'nosniff')
        ..set('Referrer-Policy', 'no-referrer')
        ..set('Cache-Control', 'no-store');
      // Another app on the phone may reach this port too; it gets only the
      // app's code, never a credential. A rebinding page fails this check.
      final host = req.headers.value(HttpHeaders.hostHeader);
      if (host != '127.0.0.1:$port' ||
          (req.method != 'GET' && req.method != 'HEAD')) {
        res.statusCode = HttpStatus.forbidden;
        return;
      }
      var path = Uri.decodeComponent(req.uri.path);
      if (path.startsWith('/')) path = path.substring(1);
      if (path.isEmpty) path = _entry;
      if (path == appBridgePath) {
        res.headers.contentType =
            ContentType.parse('text/javascript; charset=utf-8');
        res.write(_bridgeJs);
        return;
      }
      final file = File(p.join(_dir.path, path));
      if (!safeAppPath(path) || !file.existsSync()) {
        res.statusCode = HttpStatus.notFound;
        return;
      }
      final type = appContentType(path);
      res.headers.set(HttpHeaders.contentTypeHeader, type);
      if (type.startsWith('text/html')) {
        final html = injectBridge(
            utf8.decode(await file.readAsBytes(), allowMalformed: true));
        if (req.method == 'GET') res.add(utf8.encode(html));
        return;
      }
      if (req.method == 'GET') await res.addStream(file.openRead());
    } catch (_) {
      res.statusCode = HttpStatus.internalServerError;
    } finally {
      await res.close();
    }
  }

  Future<void> close() => _server.close(force: true);
}
