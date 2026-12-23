import 'dart:async';

import 'package:flutter/material.dart';

import '../../models/person.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import 'people_widgets.dart';

const _muted = PbColors.text2;

/// 起名: a name and any number of 称呼 (comma or 顿号 separated). Null when
/// cancelled.
Future<({String name, List<String> aliases})?> showPersonNameDialog(
  BuildContext context, {
  String name = '',
  List<String> aliases = const [],
}) =>
    showDialog<({String name, List<String> aliases})>(
      context: context,
      builder: (_) => _NameDialog(name: name, aliases: aliases),
    );

/// 称呼 as typed: split on , ， and 、, trimmed, empties dropped.
List<String> _splitAliases(String text) => [
      for (final a in text.split(RegExp('[,，、]')))
        if (a.trim().isNotEmpty) a.trim(),
    ];

class _NameDialog extends StatefulWidget {
  const _NameDialog({required this.name, required this.aliases});

  final String name;
  final List<String> aliases;

  @override
  State<_NameDialog> createState() => _NameDialogState();
}

class _NameDialogState extends State<_NameDialog> {
  late final TextEditingController _name =
      TextEditingController(text: widget.name);
  late final TextEditingController _aliases =
      TextEditingController(text: widget.aliases.join('、'));

  @override
  void dispose() {
    _name.dispose();
    _aliases.dispose();
    super.dispose();
  }

  void _save() => Navigator.of(context)
      .pop((name: _name.text.trim(), aliases: _splitAliases(_aliases.text)));

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('起名'),
      content: SizedBox(
        width: 380,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            TextField(
              key: const ValueKey('person-name-field'),
              controller: _name,
              autofocus: true,
              decoration: const InputDecoration(labelText: '名字'),
              onSubmitted: (_) => _save(),
            ),
            const SizedBox(height: 12),
            TextField(
              key: const ValueKey('person-aliases-field'),
              controller: _aliases,
              decoration: const InputDecoration(labelText: '称呼（可填多个，用逗号或顿号分开）'),
              onSubmitted: (_) => _save(),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(onPressed: _save, child: const Text('保存')),
      ],
    );
  }
}

/// 合并到…: picks the person to merge into, from the overview's people
/// (never [excludeKey] itself). Null when cancelled.
Future<PersonCard?> showMergePicker(BuildContext context, ApiService api,
    PeopleOverview overview, String excludeKey) {
  final cards = [
    for (final c in overview.people)
      if (c.key != excludeKey) c,
  ];
  return showDialog<PersonCard>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: const Text('合并到…'),
      content: SizedBox(
        width: 420,
        height: 420,
        child: ListView(
          children: [
            for (final c in cards)
              ListTile(
                leading: c.cover == null
                    ? const FacePlaceholder(size: 40)
                    : FaceCrop(api: api, face: c.cover!, size: 40),
                title: Text(c.displayName,
                    style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 14,
                        fontWeight: FontWeight.w600)),
                subtitle: Text('${c.photoCount} 张',
                    style: const TextStyle(
                        color: PbColors.text2,
                        fontFamily: PbFonts.mono,
                        fontFamilyFallback: PbFonts.monoFallback,
                        fontSize: 12)),
                onTap: () => Navigator.of(ctx).pop(c),
              ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(ctx).pop(),
          child: const Text('取消'),
        ),
      ],
    ),
  );
}

/// 对上联系人: searches phone and WeChat contacts as the user types and
/// returns the one picked. Null when cancelled.
Future<ContactCandidate?> showContactPicker(
        BuildContext context, ApiService api) =>
    showDialog<ContactCandidate>(
      context: context,
      builder: (_) => _ContactPicker(api: api),
    );

class _ContactPicker extends StatefulWidget {
  const _ContactPicker({required this.api});

  final ApiService api;

  @override
  State<_ContactPicker> createState() => _ContactPickerState();
}

class _ContactPickerState extends State<_ContactPicker> {
  final TextEditingController _query = TextEditingController();
  Timer? _debounce;
  PeopleContactSearch? _result;
  String? _error;
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    _search('');
  }

  @override
  void dispose() {
    _debounce?.cancel();
    _query.dispose();
    super.dispose();
  }

  void _onChanged(String text) {
    _debounce?.cancel();
    _debounce =
        Timer(const Duration(milliseconds: 250), () => _search(text.trim()));
  }

  Future<void> _search(String query) async {
    final seq = ++_seq;
    try {
      final result = await widget.api.searchPeopleContacts(query);
      if (!mounted || seq != _seq) return;
      setState(() {
        _result = result;
        _error = null;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() => _error = '$e');
    }
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('对上联系人'),
      content: SizedBox(
        width: 420,
        height: 440,
        child: Column(
          children: [
            TextField(
              key: const ValueKey('contact-search-field'),
              controller: _query,
              autofocus: true,
              onChanged: _onChanged,
              decoration: const InputDecoration(
                prefixIcon: Icon(Icons.search_rounded),
                hintText: '输入名字搜索',
              ),
            ),
            const SizedBox(height: 12),
            Expanded(child: _results()),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
      ],
    );
  }

  Widget _results() {
    final error = _error;
    if (error != null) {
      return Center(child: Text(error, style: const TextStyle(color: _muted)));
    }
    final result = _result;
    if (result == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2));
    }
    return ListView(
      children: [
        ..._section('通讯录', result.phoneAvailable, result.phone),
        ..._section('微信', result.wechatAvailable, result.wechat),
      ],
    );
  }

  List<Widget> _section(
      String title, bool available, List<ContactCandidate> found) {
    Widget note(String text) => Padding(
          padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
          child: Text(text, style: const TextStyle(color: _muted)),
        );
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
        child: Text(title,
            style: const TextStyle(
                color: PbColors.text3,
                fontSize: 12.5,
                fontWeight: FontWeight.w700)),
      ),
      if (!available)
        note('未开启')
      else if (found.isEmpty)
        note('没有找到')
      else
        for (final c in found)
          ListTile(
            dense: true,
            title: Text(c.name.isEmpty ? c.ref : c.name,
                style: const TextStyle(color: PbColors.text, fontSize: 14)),
            subtitle: c.subtitle.isEmpty
                ? null
                : Text(c.subtitle,
                    style:
                        const TextStyle(color: PbColors.text2, fontSize: 12.5)),
            onTap: () => Navigator.of(context).pop(c),
          ),
    ];
  }
}

/// A yes/no question before a bigger change. True when confirmed.
Future<bool> confirmPeopleAction(
  BuildContext context, {
  required String title,
  required String message,
  required String confirm,
}) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(title),
      content: SizedBox(width: 380, child: Text(message)),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(ctx).pop(false),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(ctx).pop(true),
          child: Text(confirm),
        ),
      ],
    ),
  );
  return ok == true;
}
