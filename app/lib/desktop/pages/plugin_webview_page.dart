import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:webview_flutter/webview_flutter.dart';
import '../../services/plugin_service.dart';
import '../../theme/pb_theme.dart';

class PluginWebViewPage extends StatefulWidget {
  final PluginInfo plugin;
  final String serverUrl;

  const PluginWebViewPage({
    super.key,
    required this.plugin,
    required this.serverUrl,
  });

  @override
  State<PluginWebViewPage> createState() => _PluginWebViewPageState();
}

class _PluginWebViewPageState extends State<PluginWebViewPage> {
  WebViewController? _controller;
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    _initWebView();
  }

  Future<void> _initWebView() async {
    try {
      final svc = PluginService(widget.serverUrl);
      final result = await svc.issueToken(widget.plugin.id);
      if (!mounted) return;

      final url =
          '${result.entryUrl}?pb_token=${Uri.encodeComponent(result.token)}';
      final bridge = _buildJsBridge(result.token);

      final controller = WebViewController()
        ..setJavaScriptMode(JavaScriptMode.unrestricted)
        ..addJavaScriptChannel(
          '_RWCBridge',
          onMessageReceived: (msg) =>
              _handleBridgeCall(msg.message, result.token),
        )
        ..setNavigationDelegate(NavigationDelegate(
          onPageFinished: (_) async {
            await _controller?.runJavaScript(bridge);
            if (!mounted) return;
            setState(() => _loading = false);
          },
          onWebResourceError: (e) {
            if (mounted) {
              setState(() {
                _loading = false;
                _error = e.description;
              });
            }
          },
        ))
        ..loadRequest(Uri.parse(url));

      if (!mounted) return;
      setState(() => _controller = controller);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.toString();
      });
    }
  }

  String _buildJsBridge(String token) => '''
    window.RWC = {
      _token: ${jsonEncode(token)},
      _serverUrl: ${jsonEncode(widget.serverUrl)},

      toast: function(msg) {
        _RWCBridge.postMessage(JSON.stringify({action:'toast', message: msg.message, type: msg.type || 'info'}));
      },
      close: function() {
        _RWCBridge.postMessage(JSON.stringify({action:'close'}));
      },
      selectPhotos: function(opts) {
        return new Promise(function(resolve) {
          window._pbSelectResolve = resolve;
          _RWCBridge.postMessage(JSON.stringify({action:'selectPhotos', maxCount: (opts && opts.maxCount) || 1}));
        });
      },
      getTaskStatus: function(opts) {
        return fetch(window.RWC._serverUrl + '/api/plugin/tasks/' + opts.taskId, {
          headers: { 'Authorization': 'Bearer ' + window.RWC._token }
        }).then(function(r) { return r.json(); });
      },
      pay: function(opts) {
        return new Promise(function(resolve) {
          window._pbPayResolve = resolve;
          _RWCBridge.postMessage(JSON.stringify({action:'pay', amount: opts.amount, description: opts.description || ''}));
        });
      }
    };
    console.log('[RWC] JS Bridge ready');
  ''';

  Future<void> _handleBridgeCall(String message, String token) async {
    final Map<String, dynamic> msg = jsonDecode(message);
    final action = msg['action'] as String?;

    switch (action) {
      case 'close':
        if (mounted) Navigator.of(context).pop();

      case 'toast':
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text(msg['message'] as String? ?? '')),
          );
        }

      case 'pay':
        final amount = (msg['amount'] as num?)?.toDouble() ?? 0;
        final desc = msg['description'] as String? ?? '';
        final ok = await showDialog<bool>(
          context: context,
          builder: (_) => AlertDialog(
            title: const Text('确认消费'),
            content: Text('$desc\n消耗 $amount 积分'),
            actions: [
              TextButton(
                  onPressed: () => Navigator.pop(context, false),
                  child: const Text('取消')),
              TextButton(
                  onPressed: () => Navigator.pop(context, true),
                  child: const Text('确认')),
            ],
          ),
        );
        _controller?.runJavaScript(
          'if(window._pbPayResolve){window._pbPayResolve(${ok == true});window._pbPayResolve=null;}',
        );

      case 'selectPhotos':
        // Phase 1 stub: returns empty list; full photo picker bridge in Phase 2
        _controller?.runJavaScript(
          'if(window._pbSelectResolve){window._pbSelectResolve([]);window._pbSelectResolve=null;}',
        );
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        backgroundColor: PbColors.surface,
        title: Text(widget.plugin.name,
            style: const TextStyle(color: PbColors.text)),
        leading: IconButton(
          icon: const Icon(Icons.arrow_back, color: PbColors.text),
          onPressed: () => Navigator.of(context).pop(),
        ),
      ),
      body: Stack(
        children: [
          if (_error != null)
            Center(
                child: Text('加载失败: $_error',
                    style: const TextStyle(color: PbColors.coral)))
          else if (_controller != null)
            WebViewWidget(controller: _controller!)
          else
            const SizedBox.shrink(),
          if (_loading) const Center(child: CircularProgressIndicator()),
        ],
      ),
    );
  }
}
