import 'dart:async';

import 'package:flutter/material.dart';
import 'package:webview_flutter/webview_flutter.dart';

import '../theme/pb_theme.dart';
import 'app_bridge.dart';
import 'app_client.dart';
import 'app_models.dart';
import 'app_server.dart';
import 'app_tabs.dart';

/// Space the floating tab bar takes at the bottom, so an app's page ends
/// above it (the bar floats over the other tabs' scrolling content).
double appTabBottomInset(BuildContext context) {
  final inset = MediaQuery.paddingOf(context).bottom;
  return 64 + (inset > 18 ? inset - 6 : 12) + 8;
}

/// One app in its tab: asks the owner to agree to what a version needs,
/// downloads it, and runs it in a WebView served from 127.0.0.1 with the
/// window.rwc bridge.
class AppTabView extends StatefulWidget {
  final String appId;

  const AppTabView({super.key, required this.appId});

  @override
  State<AppTabView> createState() => _AppTabViewState();
}

class _AppTabViewState extends State<AppTabView> {
  AppServer? _server;
  WebViewController? _controller;

  /// The app version the WebView is running.
  int _runningRev = 0;
  String? _error;
  bool _loading = false;
  bool _busy = false;
  Timer? _loadTimer;

  @override
  void initState() {
    super.initState();
    AppTabs.instance.addListener(_changed);
    WidgetsBinding.instance.addPostFrameCallback((_) => _changed());
  }

  @override
  void dispose() {
    AppTabs.instance.removeListener(_changed);
    _loadTimer?.cancel();
    unawaited(_server?.close());
    super.dispose();
  }

  InstalledApp? get _app => AppTabs.instance.app(widget.appId);

  /// Starts the running version when it changed (a new one written by an AI
  /// tool, one agreed to, a rollback).
  void _changed() {
    if (!mounted) return;
    final app = _app;
    if (app != null && app.runnable && app.rev != _runningRev && !_loading) {
      unawaited(_run(app));
    } else {
      setState(() {});
    }
  }

  Future<void> _run(InstalledApp app) async {
    final tabs = AppTabs.instance;
    final store = tabs.store, cache = tabs.cache;
    setState(() {
      _loading = true;
      _error = null;
    });
    if (store == null || cache == null) {
      _fail('还没有连上存储节点');
      return;
    }
    try {
      // A version downloaded before opens without the node.
      final dir = await cache.ensure(app.id, app.rev);
      final m = app.manifest!;
      final granted = app.granted.toSet();
      final network = [
        for (final o in m.network)
          if (granted.contains('net:$o')) o
      ];
      final server = await AppServer.start(dir,
          entry: m.entry, bridgeJs: appBridgeScript(app), network: network);
      final old = _server;
      _server = server;
      unawaited(old?.close());

      late final WebViewController controller;
      final bridge = AppBridge(
        app: app,
        store: store,
        runJavaScript: (js) => controller.runJavaScript(js),
        toast: _toast,
        onReady: _loaded,
      );
      controller = WebViewController()
        ..setJavaScriptMode(JavaScriptMode.unrestricted)
        ..setBackgroundColor(PbColors.bg)
        ..addJavaScriptChannel(appBridgeChannel,
            onMessageReceived: (m) => unawaited(bridge.handle(m.message)))
        ..setNavigationDelegate(NavigationDelegate(
          onNavigationRequest: (req) {
            if (req.url.startsWith('${server.origin}/') ||
                req.url == 'about:blank') {
              return NavigationDecision.navigate;
            }
            _toast('应用不能打开外部网页');
            return NavigationDecision.prevent;
          },
          onPageFinished: (_) => _loaded(),
          onWebResourceError: (e) {
            if (e.isForMainFrame ?? true) _fail('页面打不开：${e.description}');
          },
        ));
      await controller.loadRequest(server.entryUri);
      _loadTimer?.cancel();
      _loadTimer = Timer(const Duration(seconds: 10), () {
        if (_loading) _fail('应用 10 秒内没有打开');
      });
      if (!mounted) return;
      setState(() {
        _controller = controller;
        _runningRev = app.rev;
      });
    } catch (e) {
      _fail(appsErrorText(e));
    }
  }

  void _loaded() {
    _loadTimer?.cancel();
    if (mounted && _loading) setState(() => _loading = false);
  }

  void _fail(String message) {
    _loadTimer?.cancel();
    if (!mounted) return;
    setState(() {
      _loading = false;
      _error = message;
    });
  }

  void _toast(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  Future<void> _agree(InstalledApp app, AppPending pending) async {
    final store = AppTabs.instance.store;
    if (store == null) return;
    setState(() => _busy = true);
    try {
      final granted = {...app.granted, ...pending.needs}.toList();
      AppTabs.instance
          .put(await store.grant(app.id, granted, rev: pending.rev));
    } catch (e) {
      _toast(appsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _rollback(InstalledApp app) async {
    final store = AppTabs.instance.store;
    if (store == null) return;
    setState(() => _busy = true);
    try {
      AppTabs.instance.put(await store.rollback(app.id));
      _runningRev = 0;
      _changed();
    } catch (e) {
      _toast(appsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  void _retry() {
    final app = _app;
    _runningRev = 0;
    if (app != null && app.runnable) {
      unawaited(_run(app));
    } else {
      unawaited(AppTabs.instance.refresh());
    }
  }

  @override
  Widget build(BuildContext context) {
    final app = _app;
    final bottom = appTabBottomInset(context);
    Widget body;
    if (app == null) {
      body = const _Message(text: '这个应用已经卸载');
    } else if (!app.enabled) {
      body = _Message(text: '「${app.name}」已停用，可在「我的 › 应用」里打开');
    } else if (!app.runnable && app.pending != null) {
      body = _Consent(
        app: app,
        pending: app.pending!,
        busy: _busy,
        onAgree: () => _agree(app, app.pending!),
      );
    } else if (_error != null) {
      body = _Message(
        text: _error!,
        actions: [
          FilledButton(
              onPressed: _busy ? null : _retry, child: const Text('重试')),
          if (app.rev > 1)
            OutlinedButton(
              onPressed: _busy ? null : () => _rollback(app),
              child: const Text('回到上一版'),
            ),
        ],
      );
    } else {
      body = Stack(
        children: [
          if (_controller != null)
            Positioned.fill(child: WebViewWidget(controller: _controller!)),
          if (_loading || _controller == null)
            const Positioned.fill(
              child: ColoredBox(
                color: PbColors.bg,
                child: Center(child: CircularProgressIndicator()),
              ),
            ),
        ],
      );
    }
    final pending = app?.pending;
    return ColoredBox(
      color: PbColors.bg,
      child: SafeArea(
        bottom: false,
        child: Padding(
          padding: EdgeInsets.only(bottom: bottom),
          child: Column(
            children: [
              if (app != null && app.runnable && pending != null)
                _PendingBanner(
                  pending: pending,
                  busy: _busy,
                  onAgree: () => _agree(app, pending),
                ),
              Expanded(child: body),
            ],
          ),
        ),
      ),
    );
  }
}

class _Message extends StatelessWidget {
  final String text;
  final List<Widget> actions;

  const _Message({required this.text, this.actions = const []});

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(32),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(text,
                textAlign: TextAlign.center,
                style: const TextStyle(
                    color: PbColors.text2, fontSize: 15, height: 1.5)),
            if (actions.isNotEmpty) ...[
              const SizedBox(height: 20),
              Wrap(spacing: 12, runSpacing: 12, children: actions),
            ],
          ],
        ),
      ),
    );
  }
}

/// The first version of an app needs the owner's agreement before it runs.
class _Consent extends StatelessWidget {
  final InstalledApp app;
  final AppPending pending;
  final bool busy;
  final VoidCallback onAgree;

  const _Consent({
    required this.app,
    required this.pending,
    required this.busy,
    required this.onAgree,
  });

  @override
  Widget build(BuildContext context) {
    final m = pending.manifest;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 32, 24, 24),
      children: [
        Text(m.name,
            style: const TextStyle(
                color: PbColors.text,
                fontSize: 24,
                fontWeight: FontWeight.w700)),
        const SizedBox(height: 6),
        Text(
          [
            '版本 ${m.version}',
            if (pending.createdBy.isNotEmpty) '${pending.createdBy} 写',
          ].join(' · '),
          style: const TextStyle(color: PbColors.text3, fontSize: 13),
        ),
        if (m.description.isNotEmpty) ...[
          const SizedBox(height: 12),
          Text(m.description,
              style: const TextStyle(
                  color: PbColors.text2, fontSize: 15, height: 1.5)),
        ],
        const SizedBox(height: 24),
        const Text('打开前需要你同意它：',
            style: TextStyle(color: PbColors.text, fontSize: 15)),
        const SizedBox(height: 8),
        for (final n in pending.needs)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 6),
            child: Row(
              children: [
                const Icon(Icons.check_circle_outline_rounded,
                    color: PbColors.amber, size: 20),
                const SizedBox(width: 10),
                Expanded(
                  child: Text(describeGrant(n),
                      style:
                          const TextStyle(color: PbColors.text, fontSize: 15)),
                ),
              ],
            ),
          ),
        const SizedBox(height: 24),
        FilledButton(
          onPressed: busy ? null : onAgree,
          child: const Text('同意并打开'),
        ),
        const SizedBox(height: 8),
        const Text('随时可以在「我的 › 应用」里收回。',
            textAlign: TextAlign.center,
            style: TextStyle(color: PbColors.text3, fontSize: 12)),
      ],
    );
  }
}

/// A newer version waits on the owner while the older one keeps running.
class _PendingBanner extends StatelessWidget {
  final AppPending pending;
  final bool busy;
  final VoidCallback onAgree;

  const _PendingBanner({
    required this.pending,
    required this.busy,
    required this.onAgree,
  });

  @override
  Widget build(BuildContext context) {
    return Container(
      margin: const EdgeInsets.fromLTRB(12, 8, 12, 4),
      padding: const EdgeInsets.fromLTRB(14, 10, 8, 10),
      decoration: BoxDecoration(
        color: PbColors.amberTint,
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: PbColors.amberTintBorder),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(
              '新版本 ${pending.manifest.version} 需要你同意：'
              '${pending.needs.map(describeGrant).join('、')}',
              style: const TextStyle(
                  color: PbColors.text, fontSize: 13, height: 1.4),
            ),
          ),
          TextButton(
            onPressed: busy ? null : onAgree,
            child: const Text('同意'),
          ),
        ],
      ),
    );
  }
}
