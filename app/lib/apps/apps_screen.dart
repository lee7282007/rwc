import 'dart:async';

import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';
import '../widgets/pb_phone.dart';
import 'app_client.dart';
import 'app_models.dart';
import 'app_tabs.dart';

/// A tab's label in the bar: the builtin names, an app's own name.
String tabLabel(String tab, AppsSnapshot? s) => switch (tab) {
      workTab => '工作',
      photosTab => '图片',
      audioTab => '音频',
      docsTab => '文档',
      meTab => '我的',
      _ => s?.app(appIdOfTab(tab) ?? '')?.name ?? tab,
    };

/// 我的 › 应用: the installed apps, what each may do, and the tab bar.
class AppsScreen extends StatefulWidget {
  const AppsScreen({super.key});

  @override
  State<AppsScreen> createState() => _AppsScreenState();
}

class _AppsScreenState extends State<AppsScreen> {
  final _tabs = AppTabs.instance;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _tabs.addListener(_changed);
    unawaited(_tabs.refresh());
  }

  @override
  void dispose() {
    _tabs.removeListener(_changed);
    super.dispose();
  }

  void _changed() {
    if (mounted) setState(() {});
  }

  void _say(String text) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  Future<void> _do(Future<void> Function(AppsStore store) action) async {
    final store = _tabs.store;
    if (store == null) {
      _say('还没有连上存储节点');
      return;
    }
    setState(() => _busy = true);
    try {
      await action(store);
      await _tabs.refresh();
    } catch (e) {
      _say(appsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _confirmRemove(InstalledApp app) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('卸载「${app.name}」？'),
        content: const Text('它存的数据也会一起删掉，不能恢复。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('卸载', style: TextStyle(color: PbColors.coral)),
          ),
        ],
      ),
    );
    if (ok != true) return;
    await _do((store) async {
      await store.remove(app.id);
      await _tabs.cache?.forget(app.id);
    });
  }

  void _openApp(InstalledApp app) {
    showModalBottomSheet<void>(
      context: context,
      backgroundColor: PbColors.surface,
      showDragHandle: true,
      builder: (ctx) => _AppSheet(
        app: app,
        onRevoke: (grant) {
          Navigator.pop(ctx);
          _do((store) => store.grant(app.id, [
                for (final g in app.granted)
                  if (g != grant) g
              ]));
        },
        onRollback: app.rev > 1
            ? () {
                Navigator.pop(ctx);
                _do((store) => store.rollback(app.id));
              }
            : null,
        onRemove: () {
          Navigator.pop(ctx);
          _confirmRemove(app);
        },
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final s = _tabs.snapshot;
    final apps = s?.apps ?? const <InstalledApp>[];
    final tabs = _tabs.tabs;
    return Scaffold(
      backgroundColor: PbColors.bg,
      appBar: AppBar(
        title: const Text('应用'),
        backgroundColor: PbColors.bg,
      ),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(16, 8, 16, 40),
        children: [
          const _Title('tab 栏'),
          PbSurfaceCard(
            child: PbSettingRow(
              icon: Icons.view_week_rounded,
              title: tabs.map((t) => tabLabel(t, s)).join(' · '),
              subtitle: '电脑上的 AI 可以换 tab，「我的」固定在最后',
              trailing: TextButton(
                onPressed: _busy ||
                        (s?.tabs ?? defaultTabs).join() == defaultTabs.join()
                    ? null
                    : () => _do((store) => store.setTabs(defaultTabs)),
                child: const Text('恢复默认'),
              ),
            ),
          ),
          const SizedBox(height: 20),
          const _Title('已装的应用'),
          PbSurfaceCard(
            child: apps.isEmpty
                ? const Padding(
                    padding: EdgeInsets.all(20),
                    child:
                        Text('还没有应用', style: TextStyle(color: PbColors.text2)),
                  )
                : Column(
                    children: [
                      for (var i = 0; i < apps.length; i++) ...[
                        if (i > 0) const PbRowDivider(),
                        PbSettingRow(
                          icon: Icons.widgets_rounded,
                          title: apps[i].name,
                          subtitle: _appLine(apps[i]),
                          onTap: () => _openApp(apps[i]),
                          trailing: Switch.adaptive(
                            value: apps[i].enabled,
                            onChanged: _busy
                                ? null
                                : (on) => _do((store) =>
                                    store.setEnabled(apps[i].id, on)),
                          ),
                        ),
                      ],
                    ],
                  ),
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(4, 10, 4, 0),
            child: Text(
              '在电脑上对 Claude Code 或 Codex 说「写一个背单词应用放到 tab 栏」，'
              '写好就会出现在这里。应用只能用你同意的权限，不能连外网，数据存在你自己的节点上。',
              style:
                  TextStyle(color: PbColors.text3, fontSize: 12, height: 1.5),
            ),
          ),
        ],
      ),
    );
  }
}

String _appLine(InstalledApp a) {
  final parts = <String>[];
  final m = a.manifest;
  if (m != null) parts.add('${m.version} · 第 ${a.rev} 版');
  if (a.pending != null) parts.add('新版本等你同意');
  if (!a.enabled) parts.add('已停用');
  return parts.join(' · ');
}

class _Title extends StatelessWidget {
  final String text;

  const _Title(this.text);

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(4, 0, 4, 8),
        child: Text(text,
            style: const TextStyle(
                color: PbColors.text2,
                fontSize: 13,
                fontWeight: FontWeight.w600)),
      );
}

class _AppSheet extends StatelessWidget {
  final InstalledApp app;
  final void Function(String grant) onRevoke;
  final VoidCallback? onRollback;
  final VoidCallback onRemove;

  const _AppSheet({
    required this.app,
    required this.onRevoke,
    required this.onRollback,
    required this.onRemove,
  });

  @override
  Widget build(BuildContext context) {
    final m = app.manifest ?? app.pending?.manifest;
    return SafeArea(
      child: ListView(
        shrinkWrap: true,
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 20),
        children: [
          Text(app.name,
              style: const TextStyle(
                  color: PbColors.text,
                  fontSize: 20,
                  fontWeight: FontWeight.w700)),
          const SizedBox(height: 4),
          Text(
            [
              app.id,
              if (m != null) m.version,
              if (m?.author.isNotEmpty ?? false) m!.author
            ].join(' · '),
            style: const TextStyle(color: PbColors.text3, fontSize: 12),
          ),
          if (m != null && m.description.isNotEmpty) ...[
            const SizedBox(height: 10),
            Text(m.description,
                style: const TextStyle(color: PbColors.text2, fontSize: 14)),
          ],
          const SizedBox(height: 16),
          const Text('你同意它的',
              style: TextStyle(color: PbColors.text2, fontSize: 13)),
          if (app.granted.isEmpty)
            const Padding(
              padding: EdgeInsets.symmetric(vertical: 8),
              child: Text('只用它自己的数据',
                  style: TextStyle(color: PbColors.text, fontSize: 15)),
            ),
          for (final g in app.granted)
            Row(
              children: [
                Expanded(
                  child: Text(describeGrant(g),
                      style:
                          const TextStyle(color: PbColors.text, fontSize: 15)),
                ),
                TextButton(
                    onPressed: () => onRevoke(g), child: const Text('收回')),
              ],
            ),
          const SizedBox(height: 16),
          Wrap(
            spacing: 12,
            children: [
              if (onRollback != null)
                OutlinedButton(
                    onPressed: onRollback, child: const Text('回到上一版')),
              OutlinedButton(
                onPressed: onRemove,
                child:
                    const Text('卸载', style: TextStyle(color: PbColors.coral)),
              ),
            ],
          ),
        ],
      ),
    );
  }
}
