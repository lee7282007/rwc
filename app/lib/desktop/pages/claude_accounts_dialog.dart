import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../agents/agent_client.dart';
import '../../projects/project_models.dart';
import '../../projects/projects_client.dart';
import '../../theme/pb_theme.dart';

/// One line on the account a host's conversations run on.
String describeLogin(ClaudeLogin l) {
  if (!l.hasToken) return '用这台电脑上 Claude Code 自己的登录';
  final who = l.label.isEmpty ? '' : '：${l.label}';
  final exp = l.expiresAt;
  final until = exp == null ? '' : ' · ${exp.year}年${exp.month}月${exp.day}日到期';
  return '用 rwc 登录的账号$who$until';
}

/// Logs one host in: Claude Code on that host makes a link, the owner signs
/// in there and pastes back the code the page shows.
class ClaudeLoginDialog extends StatefulWidget {
  final ProjectsApi api;
  final ProjectHost host;
  const ClaudeLoginDialog({super.key, required this.api, required this.host});

  @override
  State<ClaudeLoginDialog> createState() => _ClaudeLoginDialogState();
}

class _ClaudeLoginDialogState extends State<ClaudeLoginDialog> {
  final _code = TextEditingController();
  final _label = TextEditingController();
  ClaudeLoginPending? _pending;
  String? _error;
  bool _working = true;
  DateTime _startedAt = DateTime.now();

  /// Watches for the login finishing by itself: signed in on the page the
  /// browser opened on that computer, with no code to paste.
  Timer? _poll;

  /// The login is over and must start again.
  bool _over = false;

  @override
  void initState() {
    super.initState();
    _start();
  }

  @override
  void dispose() {
    _poll?.cancel();
    _code.dispose();
    _label.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    setState(() {
      _working = true;
      _error = null;
      _over = false;
      _pending = null;
      _startedAt = DateTime.now();
    });
    _poll?.cancel();
    try {
      final p = await widget.api.startClaudeLogin(widget.host);
      if (!mounted) return;
      setState(() => _pending = p);
      _poll = Timer.periodic(const Duration(seconds: 2), (_) => _check(p));
    } on AgentsException catch (e) {
      if (mounted) {
        setState(() {
          _error = e.message;
          _over = true;
        });
      }
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _check(ClaudeLoginPending p) async {
    if (_working || _over) return;
    final ClaudeLogin l;
    try {
      l = await widget.api.claudeLogin(widget.host);
    } catch (_) {
      return;
    }
    final at = l.createdAt;
    if (!mounted ||
        !l.hasToken ||
        l.pending != null ||
        at == null ||
        at.isBefore(_startedAt.subtract(const Duration(minutes: 1)))) {
      return;
    }
    _poll?.cancel();
    var result = l;
    if (_label.text.trim().isNotEmpty) {
      try {
        result = await widget.api.finishClaudeLogin(
          widget.host,
          p.id,
          '',
          _label.text,
        );
      } catch (_) {
        // Logged in all the same; only the label is missing.
      }
    }
    if (mounted) Navigator.pop(context, result);
  }

  Future<void> _finish() async {
    final p = _pending;
    if (p == null || _code.text.trim().isEmpty) return;
    setState(() {
      _working = true;
      _error = null;
    });
    try {
      final l = await widget.api.finishClaudeLogin(
        widget.host,
        p.id,
        _code.text,
        _label.text,
      );
      if (mounted) Navigator.pop(context, l);
    } on AgentsException catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.message;
        // A wrong code ends Claude Code's login: it needs a new link.
        _over = e.code == 'no_login' || e.code == 'login_failed';
      });
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _cancel() async {
    _poll?.cancel();
    final p = _pending;
    Navigator.pop(context);
    if (p != null) {
      try {
        await widget.api.cancelClaudeLogin(widget.host, p.id);
      } catch (_) {
        // It ends by itself after 15 minutes.
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = _pending;
    return AlertDialog(
      title: Text('给 ${widget.host.name} 登录 Claude'),
      content: SizedBox(
        width: 560,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (p == null && _working)
              const Row(
                children: [
                  SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                  SizedBox(width: 10),
                  Text(
                    '正在让 Claude Code 生成登录链接…',
                    style: TextStyle(color: PbColors.text2, fontSize: 13),
                  ),
                ],
              ),
            if (p != null && !_over) ...[
              const _Step('1. 在浏览器里打开这个链接，用要给这台电脑用的账号登录：'),
              SelectableText(
                p.url,
                maxLines: 3,
                style: const TextStyle(
                  fontFamily: PbFonts.mono,
                  fontFamilyFallback: PbFonts.monoFallback,
                  color: PbColors.text2,
                  fontSize: 11,
                ),
              ),
              const SizedBox(height: 6),
              Row(
                children: [
                  FilledButton.tonal(
                    onPressed: () => openLink(p.url),
                    child: const Text('打开链接'),
                  ),
                  const SizedBox(width: 8),
                  TextButton(
                    onPressed: () =>
                        Clipboard.setData(ClipboardData(text: p.url)),
                    child: const Text('复制链接'),
                  ),
                ],
              ),
              if (widget.host.self)
                const Text(
                  '浏览器可能已经自己打开了登录页：在那个页面登录完，这里会自动完成，不用贴授权码。',
                  style: TextStyle(color: PbColors.text3, fontSize: 12),
                ),
              const SizedBox(height: 14),
              const _Step('2. 登录后页面上会显示一串授权码，复制下来贴到这里：'),
              TextField(
                key: const ValueKey('claude-login-code'),
                controller: _code,
                decoration: const InputDecoration(hintText: '授权码'),
                onSubmitted: (_) => _finish(),
              ),
              const SizedBox(height: 10),
              TextField(
                key: const ValueKey('claude-login-label'),
                controller: _label,
                decoration: const InputDecoration(hintText: '这是哪个账号（可不填，比如邮箱）'),
              ),
            ],
            if (_error != null) ...[
              const SizedBox(height: 12),
              Text(
                _error!,
                style: const TextStyle(color: PbColors.coral, fontSize: 13),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: _cancel, child: const Text('取消')),
        if (_over)
          FilledButton(
            onPressed: _working ? null : _start,
            child: const Text('重新开始'),
          )
        else
          FilledButton(
            onPressed: _working || p == null ? null : _finish,
            child: Text(_working && p != null ? '登录中…' : '完成登录'),
          ),
      ],
    );
  }
}

class _Step extends StatelessWidget {
  final String text;
  const _Step(this.text);
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(bottom: 6),
        child: Text(
          text,
          style: const TextStyle(color: PbColors.text, fontSize: 13),
        ),
      );
}

/// Opens url in this computer's browser.
Future<void> openLink(String url) async {
  if (Platform.isMacOS) {
    await Process.run('open', [url]);
  } else if (Platform.isWindows) {
    await Process.run('rundll32', ['url.dll,FileProtocolHandler', url]);
  } else {
    await Process.run('xdg-open', [url]);
  }
}
