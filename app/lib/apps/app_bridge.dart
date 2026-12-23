import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';

import '../theme/pb_theme.dart';
import 'app_client.dart';
import 'app_models.dart';

/// The JavaScript channel the bridge posts on.
const String appBridgeChannel = 'RWCBridge';

String _css(Color c) {
  final argb = c.toARGB32();
  final a = (argb >> 24) & 0xff;
  final r = (argb >> 16) & 0xff, g = (argb >> 8) & 0xff, b = argb & 0xff;
  return a == 0xff
      ? '#${(argb & 0xffffff).toRadixString(16).padLeft(6, '0')}'
      : 'rgba($r,$g,$b,${(a / 255).toStringAsFixed(2)})';
}

/// rwc.theme: the phone app's own colors, so an app looks like part of
/// it. Each is also a CSS variable, --pb-bg, --pb-text-dim and so on.
Map<String, Object> appTheme() => {
      'dark': true,
      'colors': {
        'bg': _css(PbColors.bg),
        'surface': _css(PbColors.surface),
        'surface2': _css(PbColors.surface2),
        'text': _css(PbColors.text),
        'textDim': _css(PbColors.text2),
        'accent': _css(PbColors.amber),
        'onAccent': _css(PbColors.onAmber),
        'line': _css(PbColors.border),
        'success': _css(PbColors.green),
        'danger': _css(PbColors.coral),
      },
    };

/// The window.rwc script for one app version. The node's app_sdk tool
/// describes this API to AI tools; keep the two in step.
String appBridgeScript(InstalledApp app) {
  final m = app.manifest!;
  final info = jsonEncode(
      {'id': app.id, 'name': m.name, 'version': m.version, 'rev': app.rev});
  final theme = jsonEncode(appTheme());
  return '''
(function () {
  if (window.rwc) return;
  var pending = {}, seq = 0;
  function channel() {
    return window.$appBridgeChannel ||
      (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.$appBridgeChannel);
  }
  function post(msg) {
    var ch = channel();
    if (!ch) throw new Error('bridge unavailable');
    ch.postMessage(JSON.stringify(msg));
  }
  function call(method, args) {
    return new Promise(function (resolve, reject) {
      var id = ++seq;
      pending[id] = { resolve: resolve, reject: reject };
      try {
        post({ id: id, method: method, args: args === undefined ? null : args });
      } catch (e) {
        delete pending[id];
        var err = new Error('任我存的桥不可用'); err.code = 'internal'; reject(err);
      }
    });
  }
  Object.defineProperty(window, '__rwcSettle', { value: function (id, ok, payload) {
    var p = pending[id];
    if (!p) return;
    delete pending[id];
    if (ok) { p.resolve(payload === undefined ? null : payload); return; }
    var err = new Error((payload && payload.message) || '调用失败');
    err.code = (payload && payload.code) || 'internal';
    p.reject(err);
  } });
  var theme = $theme;
  var style = document.documentElement.style;
  Object.keys(theme.colors).forEach(function (k) {
    style.setProperty('--pb-' + k.replace(/[A-Z]/g, function (c) { return '-' + c.toLowerCase(); }), theme.colors[k]);
  });
  style.setProperty('color-scheme', 'dark');
  style.setProperty('background', theme.colors.bg);
  var ready = new Promise(function (resolve) {
    if (document.readyState !== 'loading') resolve();
    else document.addEventListener('DOMContentLoaded', function () { resolve(); });
  });
  ready.then(function () { try { post({ id: 0, method: 'ready', args: null }); } catch (e) {} });
  window.addEventListener('error', function (e) {
    try { post({ id: 0, method: 'log', args: { message: String(e.message || e), source: String(e.filename || '') + ':' + (e.lineno || 0) } }); } catch (x) {}
  });
  window.addEventListener('unhandledrejection', function (e) {
    var r = e.reason;
    try { post({ id: 0, method: 'log', args: { message: String((r && (r.code ? r.code + ': ' : '') + r.message) || r) } }); } catch (x) {}
  });
  Object.defineProperty(window, 'rwc', { value: Object.freeze({
    api: $appBridgeApi,
    app: Object.freeze($info),
    theme: theme,
    ready: ready,
    storage: Object.freeze({
      get: function (key) { return call('storage.get', { key: key }); },
      set: function (key, value) { return call('storage.set', { key: key, value: value === undefined ? null : value }); },
      remove: function (key) { return call('storage.remove', { key: key }); },
      list: function (prefix) { return call('storage.list', { prefix: prefix || '' }); }
    }),
    memo: Object.freeze({
      list: function (opts) { return call('memo.list', opts || {}); },
      add: function (text) { return call('memo.add', { text: String(text) }); }
    }),
    ui: Object.freeze({
      toast: function (text) { return call('ui.toast', { text: String(text) }); },
      haptic: function (kind) { return call('ui.haptic', { kind: kind || 'light' }); }
    })
  }) });
})();
''';
}

/// The Dart half of the bridge for one running app: it takes the page's
/// messages, answers the ui.* methods here and sends the rest to the node
/// as calls of this app. The page cannot name another app: [app] is fixed
/// by which WebView the message came from.
class AppBridge {
  AppBridge({
    required this.app,
    required this.store,
    required this.runJavaScript,
    required this.toast,
    this.onReady,
    this.onLog,
  });

  final InstalledApp app;
  final AppsStore store;
  final Future<void> Function(String js) runJavaScript;
  final void Function(String text) toast;
  final void Function()? onReady;
  final void Function(String message)? onLog;

  Future<void> handle(String message) async {
    Map<String, dynamic> msg;
    try {
      msg = (jsonDecode(message) as Map).cast<String, dynamic>();
    } catch (_) {
      return;
    }
    final id = (msg['id'] as num?)?.toInt() ?? 0;
    final method = msg['method']?.toString() ?? '';
    final args = msg['args'];
    switch (method) {
      case 'ready':
        onReady?.call();
        return;
      case 'log':
        final a = args is Map ? args : const {};
        onLog?.call('${a['message'] ?? ''} ${a['source'] ?? ''}'.trim());
        return;
      case 'ui.toast':
        final text = args is Map ? args['text']?.toString() ?? '' : '';
        if (text.isNotEmpty) {
          toast(text.length > 200 ? text.substring(0, 200) : text);
        }
        return _settle(id, true, true);
      case 'ui.haptic':
        final kind = args is Map ? args['kind']?.toString() : null;
        await switch (kind) {
          'success' => HapticFeedback.mediumImpact(),
          'error' => HapticFeedback.heavyImpact(),
          _ => HapticFeedback.lightImpact(),
        };
        return _settle(id, true, true);
    }
    try {
      final result = await store.call(app.id, method, args);
      await _settle(id, true, result);
    } on AppCallException catch (e) {
      await _settle(id, false, e.toJson());
    } catch (_) {
      await _settle(id, false, const {'code': 'internal', 'message': '调用失败'});
    }
  }

  Future<void> _settle(int id, bool ok, Object? payload) async {
    if (id <= 0) return;
    try {
      await runJavaScript(
          'window.__rwcSettle($id, $ok, ${jsonEncode(payload)});');
    } catch (_) {
      // The page went away; nothing is waiting.
    }
  }
}
