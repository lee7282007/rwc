import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import 'agent_client.dart';
import 'agent_models.dart';

/// Asks where and how to start a conversation, starts it, and returns it;
/// null when cancelled.
Future<AgentThread?> showNewAgentThreadSheet(BuildContext context,
    {required AgentsStore store, required AgentHost host}) {
  return showModalBottomSheet<AgentThread>(
    context: context,
    isScrollControlled: true,
    backgroundColor: PbColors.surface,
    builder: (_) => NewAgentThreadSheet(store: store, host: host),
  );
}

class NewAgentThreadSheet extends StatefulWidget {
  const NewAgentThreadSheet(
      {super.key, required this.store, required this.host});

  final AgentsStore store;
  final AgentHost host;

  @override
  State<NewAgentThreadSheet> createState() => _NewAgentThreadSheetState();
}

class _NewAgentThreadSheetState extends State<NewAgentThreadSheet> {
  List<AgentProject>? _projects;
  String? _cwd;
  String _mode = agentModes.first;
  final _path = TextEditingController();
  final _text = TextEditingController();
  bool _starting = false;
  String? _problem;

  @override
  void initState() {
    super.initState();
    widget.store.projects().then((ps) {
      if (!mounted) return;
      setState(() {
        _projects = ps;
        if (ps.isNotEmpty) _cwd = ps.first.path;
      });
    }).catchError((Object e) {
      if (mounted) setState(() => _projects = const []);
    });
  }

  @override
  void dispose() {
    _path.dispose();
    _text.dispose();
    super.dispose();
  }

  String get _dir =>
      _path.text.trim().isNotEmpty ? _path.text.trim() : (_cwd ?? '');

  Future<void> _start() async {
    final text = _text.text.trim();
    if (_dir.isEmpty) {
      setState(() => _problem = '选一个项目目录，或者写下完整路径');
      return;
    }
    if (text.isEmpty) {
      setState(() => _problem = '写下第一句话');
      return;
    }
    setState(() {
      _starting = true;
      _problem = null;
    });
    try {
      final t = await widget.store.create(cwd: _dir, text: text, mode: _mode);
      if (mounted) Navigator.of(context).pop(t);
    } catch (e) {
      if (mounted) {
        setState(() {
          _starting = false;
          _problem = agentsErrorText(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final projects = _projects;
    return Padding(
      padding:
          EdgeInsets.only(bottom: MediaQuery.of(context).viewInsets.bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(18, 16, 18, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                  '在 ${widget.host.name.isEmpty ? '这台电脑' : widget.host.name} 上开一个对话',
                  style: const TextStyle(
                      color: PbColors.text,
                      fontSize: 17,
                      fontWeight: FontWeight.w600)),
              const SizedBox(height: 4),
              Text('Claude Code ${widget.host.claude?.version ?? ''}',
                  style: const TextStyle(color: PbColors.text3, fontSize: 12)),
              const SizedBox(height: 14),
              const Text('项目',
                  style: TextStyle(color: PbColors.text2, fontSize: 13)),
              if (projects == null)
                const Padding(
                    padding: EdgeInsets.all(12),
                    child: LinearProgressIndicator())
              else
                RadioGroup<String>(
                  groupValue: _path.text.trim().isEmpty ? _cwd : null,
                  onChanged: (v) => setState(() {
                    _cwd = v;
                    _path.clear();
                  }),
                  child: Column(
                    children: [
                      for (final p in projects.take(8))
                        RadioListTile<String>(
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          value: p.path,
                          title: Text(p.name,
                              style: const TextStyle(color: PbColors.text)),
                          subtitle: Text(p.path,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(
                                  color: PbColors.text3, fontSize: 11.5)),
                        ),
                    ],
                  ),
                ),
              TextField(
                controller: _path,
                onChanged: (_) => setState(() {}),
                style: const TextStyle(color: PbColors.text, fontSize: 13.5),
                decoration: const InputDecoration(
                  hintText: '或者写下完整路径，比如 /Users/me/project',
                  hintStyle: TextStyle(color: PbColors.text3, fontSize: 13),
                ),
              ),
              const SizedBox(height: 14),
              const Text('它能做什么',
                  style: TextStyle(color: PbColors.text2, fontSize: 13)),
              const SizedBox(height: 6),
              Wrap(
                spacing: 8,
                runSpacing: 6,
                children: [
                  for (final m in agentModes)
                    ChoiceChip(
                      label: Text(agentModeLabel(m)),
                      selected: _mode == m,
                      onSelected: (_) => setState(() => _mode = m),
                    ),
                ],
              ),
              const SizedBox(height: 4),
              Text(agentModeHint(_mode),
                  style: TextStyle(
                      color: _mode == 'bypassPermissions'
                          ? PbColors.coral
                          : PbColors.text3,
                      fontSize: 12)),
              const SizedBox(height: 14),
              TextField(
                key: const ValueKey('agent-first-message'),
                controller: _text,
                minLines: 3,
                maxLines: 8,
                style: const TextStyle(color: PbColors.text, fontSize: 15),
                decoration: const InputDecoration(
                  hintText: '要它做什么？',
                  hintStyle: TextStyle(color: PbColors.text3),
                  border: OutlineInputBorder(),
                ),
              ),
              if (_problem case final p?) ...[
                const SizedBox(height: 8),
                Text(p,
                    style:
                        const TextStyle(color: PbColors.coral, fontSize: 12.5)),
              ],
              const SizedBox(height: 12),
              SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const ValueKey('agent-start'),
                  onPressed: _starting ? null : _start,
                  style: FilledButton.styleFrom(
                      backgroundColor: PbColors.amber,
                      foregroundColor: PbColors.onAmber),
                  child: Text(_starting ? '正在启动…' : '开始'),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
