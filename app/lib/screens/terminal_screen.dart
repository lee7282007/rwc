import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'package:flutter/material.dart';
import 'package:xterm/xterm.dart';
import '../services/connection_service.dart';
import '../services/node_credentials.dart';

/// A terminal on a host of 主机互联, through the paired computer's node:
/// the node opens an SSH session over the network to the host's built-in
/// SSH server.
class TerminalScreen extends StatefulWidget {
  /// The host's name (mac-mini.pb) or mesh address.
  final String host;

  /// Names the tmux session, so reopening returns to the same one.
  final String nodeId;

  /// The desktop's own node and its token; empty is the phone's saved node.
  final String baseUrl;
  final String? localToken;
  const TerminalScreen(
      {super.key,
      required this.host,
      this.nodeId = '',
      this.baseUrl = '',
      this.localToken});

  @override
  State<TerminalScreen> createState() => _TerminalScreenState();
}

class _TerminalScreenState extends State<TerminalScreen> {
  final _terminal = Terminal();
  WebSocket? _ws;
  bool _connected = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _connect();
  }

  Future<void> _connect() async {
    await _ws?.close();
    _ws = null;
    setState(() {
      _error = null;
    });
    try {
      final conn = ConnectionService();
      final local = widget.baseUrl.isNotEmpty;
      final serverUrl =
          local ? widget.baseUrl : (await conn.getSavedServer() ?? '');
      final wsBase = serverUrl.replaceFirst('http://', 'ws://');
      final wsBase2 = wsBase.replaceFirst('https://', 'wss://');
      final uri = '$wsBase2/api/terminal/ws'
          '?host=${Uri.encodeComponent(widget.host)}'
          '&nodeId=${Uri.encodeComponent(widget.nodeId)}';
      final token = local ? '' : await NodeCredentials.token();
      final deviceId = local ? null : await conn.getDeviceId();
      final localToken = widget.localToken ?? '';

      final ws = await WebSocket.connect(uri, headers: {
        if (token.isNotEmpty) 'Authorization': 'Bearer $token',
        if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
        if (local && localToken.isNotEmpty) 'X-Local-Token': localToken,
      });
      _ws = ws;

      _terminal.onOutput = (data) {
        if (_ws?.readyState == WebSocket.open) {
          _ws!.add(utf8.encode(data));
        }
      };

      ws.listen(
        (data) {
          if (data is List<int>) {
            _terminal.write(utf8.decode(data, allowMalformed: true));
          } else if (data is String) {
            _terminal.write(data);
          }
        },
        onDone: () {
          if (mounted) setState(() => _connected = false);
        },
        onError: (e) {
          if (mounted) {
            setState(() {
              _error = e.toString();
              _connected = false;
            });
          }
        },
      );

      if (mounted) setState(() => _connected = true);
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = e.toString();
          _connected = false;
        });
      }
    }
  }

  void _sendResize(int cols, int rows) {
    if (_ws?.readyState == WebSocket.open) {
      _ws!.add(jsonEncode({'type': 'resize', 'cols': cols, 'rows': rows}));
    }
  }

  @override
  void dispose() {
    _ws?.close();
    super.dispose();
  }

  String get _nodeLabel => widget.host;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: Colors.black,
      appBar: AppBar(
        backgroundColor: const Color(0xFF1A1A1A),
        foregroundColor: Colors.white,
        title: Row(
          children: [
            Container(
              width: 8,
              height: 8,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                color: _connected
                    ? const Color(0xFF4ADE80)
                    : const Color(0xFFFF6B6B),
              ),
            ),
            const SizedBox(width: 8),
            Text(_nodeLabel, style: const TextStyle(fontSize: 15)),
          ],
        ),
      ),
      body: _error != null
          ? Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(_error!,
                      style: const TextStyle(color: Colors.red),
                      textAlign: TextAlign.center),
                  const SizedBox(height: 16),
                  TextButton(
                    onPressed: _connect,
                    child:
                        const Text('重试', style: TextStyle(color: Colors.white)),
                  ),
                ],
              ),
            )
          : LayoutBuilder(
              builder: (context, constraints) {
                const charWidth = 8.0;
                const charHeight = 16.0;
                final cols =
                    (constraints.maxWidth / charWidth).floor().clamp(20, 500);
                final rows =
                    (constraints.maxHeight / charHeight).floor().clamp(5, 200);
                WidgetsBinding.instance.addPostFrameCallback((_) {
                  _terminal.resize(rows, cols);
                  _sendResize(cols, rows);
                });
                return TerminalView(_terminal);
              },
            ),
    );
  }
}
