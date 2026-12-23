import 'package:flutter/material.dart';

import '../models/node_user.dart';
import '../models/shared_album.dart';
import '../services/api_service.dart';
import '../theme/pb_theme.dart';

/// Sharing an album, the same on the phone and the desktop: who sees it and
/// what they may do ([AlbumSharingPanel]), naming one ([askAlbumName]), and
/// putting photos into one ([showAddToAlbum]).

const _nameStyle = TextStyle(
    color: PbColors.text, fontSize: 14.5, fontWeight: FontWeight.w600);
const _hintStyle =
    TextStyle(color: PbColors.text2, fontSize: 12.5, height: 18 / 12.5);

void _toast(BuildContext context, String text) =>
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(SnackBar(content: Text(text)));

/// Asks for an album's name; null when cancelled or left empty.
Future<String?> askAlbumName(BuildContext context,
    {String title = '新建相册', String action = '创建', String initial = ''}) async {
  final name = await showDialog<String>(
    context: context,
    builder: (_) => _NameDialog(title: title, action: action, initial: initial),
  );
  return name == null || name.trim().isEmpty ? null : name.trim();
}

class _NameDialog extends StatefulWidget {
  const _NameDialog(
      {required this.title, required this.action, required this.initial});
  final String title;
  final String action;
  final String initial;

  @override
  State<_NameDialog> createState() => _NameDialogState();
}

class _NameDialogState extends State<_NameDialog> {
  late final _name = TextEditingController(text: widget.initial);

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
        title: Text(widget.title),
        content: SizedBox(
          width: 360,
          child: TextField(
            controller: _name,
            autofocus: true,
            decoration: const InputDecoration(hintText: '相册名称'),
            onSubmitted: (v) => Navigator.pop(context, v),
          ),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context), child: const Text('取消')),
          FilledButton(
            onPressed: () => Navigator.pop(context, _name.text),
            child: Text(widget.action),
          ),
        ],
      );
}

/// Opens [AlbumSharingPanel] in a sheet or dialog. Answers true when this
/// account left the album, so the caller closes it too.
Future<bool> showAlbumSharing(BuildContext context,
    {required ApiService api, required SharedAlbum album}) async {
  Widget panel(BuildContext ctx) => AlbumSharingPanel(
        api: api,
        album: album,
        onLeft: () => Navigator.pop(ctx, true),
      );
  final wide = MediaQuery.sizeOf(context).width >= 700;
  final left = wide
      ? await showDialog<bool>(
          context: context,
          builder: (ctx) => AlertDialog(
            title: Text('共享「${album.name}」'),
            contentPadding: const EdgeInsets.fromLTRB(10, 12, 10, 4),
            content: SizedBox(
                width: 440, child: SingleChildScrollView(child: panel(ctx))),
            actions: [
              TextButton(
                  onPressed: () => Navigator.pop(ctx), child: const Text('完成')),
            ],
          ),
        )
      : await showModalBottomSheet<bool>(
          context: context,
          showDragHandle: true,
          isScrollControlled: true,
          builder: (ctx) => SafeArea(
            child: ConstrainedBox(
              constraints:
                  BoxConstraints(maxHeight: MediaQuery.sizeOf(ctx).height * .8),
              child: SingleChildScrollView(child: panel(ctx)),
            ),
          ),
        );
  return left == true;
}

class AlbumSharingPanel extends StatefulWidget {
  const AlbumSharingPanel(
      {super.key, required this.api, required this.album, this.onLeft});

  final ApiService api;
  final SharedAlbum album;
  final VoidCallback? onLeft;

  @override
  State<AlbumSharingPanel> createState() => _AlbumSharingPanelState();
}

class _AlbumSharingPanelState extends State<AlbumSharingPanel> {
  late bool _everyone = widget.album.forEveryone;
  List<NodeUser> _users = const [];
  List<AlbumMember> _members = const [];
  bool _loading = true;
  bool _failed = false;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _failed = false;
    });
    try {
      final (users, members) = await (
        widget.api.getNodeUsers(),
        widget.api.getAlbumMembers(widget.album.id)
      ).wait;
      if (!mounted) return;
      _users = users;
      _members = members;
    } catch (_) {
      _failed = true;
    }
    if (mounted) setState(() => _loading = false);
  }

  Future<void> _run(Future<void> Function() action) async {
    setState(() => _busy = true);
    try {
      await action();
    } catch (_) {
      if (mounted) _toast(context, '没有改成，请稍后再试');
    }
    if (mounted) setState(() => _busy = false);
  }

  AlbumRole? _roleOf(String userId) {
    for (final m in _members) {
      if (m.userId == userId) return m.role;
    }
    return null;
  }

  Future<void> _setRole(NodeUser user, AlbumRole? role) => _run(() async {
        final api = widget.api;
        _members = role == null
            ? await api.removeAlbumMember(widget.album.id, user.id)
            : await api.setAlbumMember(widget.album.id, user.id, role);
      });

  Future<void> _setEveryone(bool on) => _run(() async {
        await widget.api.setAlbumForEveryone(widget.album.id, on);
        _everyone = on;
      });

  Future<void> _leave(NodeUser me) => _run(() async {
        await widget.api.removeAlbumMember(widget.album.id, me.id);
        widget.onLeft?.call();
      });

  @override
  Widget build(BuildContext context) {
    if (_loading) {
      return const Padding(
        padding: EdgeInsets.all(32),
        child: Center(
            child: SizedBox.square(
                dimension: 22,
                child: CircularProgressIndicator(strokeWidth: 2))),
      );
    }
    if (_failed) {
      return Padding(
        padding: const EdgeInsets.all(20),
        child: Row(children: [
          const Expanded(child: Text('读不到这个相册的共享情况', style: _hintStyle)),
          TextButton(onPressed: _load, child: const Text('重试')),
        ]),
      );
    }
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: widget.album.canManage ? _manage() : _look(),
    );
  }

  List<Widget> _manage() {
    final others =
        _users.where((u) => _roleOf(u.id) != AlbumRole.owner).toList();
    if (others.isEmpty) {
      return const [
        _Note('这台备份电脑还没有其他用户。管理员在「用户管理」里邀请用户后，'
            '就能把相册共享给 TA。'),
      ];
    }
    return [
      SwitchListTile.adaptive(
        key: const ValueKey('album-everyone'),
        title: const Text('共享给所有用户', style: _nameStyle),
        subtitle: const Text('所有用户都能看和添加照片，以后加入的用户也一样', style: _hintStyle),
        value: _everyone,
        onChanged: _busy ? null : _setEveryone,
      ),
      if (!_everyone)
        for (final u in others)
          ListTile(
            key: ValueKey('album-user-${u.id}'),
            leading: const Icon(Icons.person_outline, color: PbColors.text2),
            title: Text(u.isMe ? '${u.name}（你）' : u.name, style: _nameStyle),
            trailing: DropdownButton<AlbumRole?>(
              key: ValueKey('album-role-${u.id}'),
              value: _roleOf(u.id),
              underline: const SizedBox.shrink(),
              onChanged: _busy ? null : (role) => _setRole(u, role),
              items: [
                const DropdownMenuItem(
                    value: null,
                    child: Text('不共享', style: TextStyle(fontSize: 13.5))),
                for (final r in [AlbumRole.viewer, AlbumRole.contributor])
                  DropdownMenuItem(
                      value: r,
                      child: Text(r.label,
                          style: const TextStyle(fontSize: 13.5))),
              ],
            ),
          ),
      const _Note('每个人只能添加和移出自己的照片，你可以移出任何一张。移出相册不会删除原图。'),
    ];
  }

  List<Widget> _look() {
    final me = _users.where((u) => u.isMe).firstOrNull;
    final mine = me != null && _roleOf(me.id) != null;
    return [
      for (final m in _members)
        ListTile(
          leading: Icon(
              m.role == AlbumRole.owner
                  ? Icons.photo_album_outlined
                  : Icons.person_outline,
              color: PbColors.text2),
          title: Text(m.userId == me?.id ? '${m.name}（你）' : m.name,
              style: _nameStyle),
          subtitle: Text(m.role.label, style: _hintStyle),
        ),
      if (_everyone) const _Note('这个相册共享给所有用户。'),
      if (mine && !_everyone)
        Padding(
          padding: const EdgeInsets.fromLTRB(8, 0, 8, 12),
          child: Align(
            alignment: Alignment.centerLeft,
            child: TextButton(
              key: const ValueKey('album-leave'),
              onPressed: _busy ? null : () => _leave(me),
              child:
                  const Text('退出这个相册', style: TextStyle(color: PbColors.coral)),
            ),
          ),
        ),
    ];
  }
}

class _Note extends StatelessWidget {
  const _Note(this.text);
  final String text;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
        child: Text(text, style: _hintStyle),
      );
}

/// Lets the user pick an album, or make one, and puts [photoIds] into it.
/// True once they are in.
Future<bool> showAddToAlbum(BuildContext context,
    {required ApiService api, required List<String> photoIds}) async {
  if (photoIds.isEmpty) return false;
  final List<SharedAlbum> albums;
  try {
    albums = (await api.getAlbums()).where((a) => a.canAdd).toList();
  } catch (_) {
    if (context.mounted) _toast(context, '读不到相册，请稍后再试');
    return false;
  }
  if (!context.mounted) return false;
  // '' stands for a new one.
  final picked = await showModalBottomSheet<String>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    constraints: const BoxConstraints(maxWidth: 560),
    builder: (ctx) => SafeArea(
      child: ConstrainedBox(
        constraints:
            BoxConstraints(maxHeight: MediaQuery.sizeOf(ctx).height * .7),
        child: ListView(
          shrinkWrap: true,
          children: [
            ListTile(
              key: const ValueKey('add-to-new-album'),
              leading: const Icon(Icons.add_rounded, color: PbColors.amber),
              title: const Text('新建相册', style: _nameStyle),
              onTap: () => Navigator.pop(ctx, ''),
            ),
            for (final a in albums)
              ListTile(
                leading: const Icon(Icons.photo_album_outlined,
                    color: PbColors.text2),
                title: Text(a.name, style: _nameStyle),
                subtitle: Text(
                    [
                      '${a.photoCount} 项',
                      if (a.sharingLabel.isNotEmpty) a.sharingLabel,
                    ].join(' · '),
                    style: _hintStyle),
                onTap: () => Navigator.pop(ctx, a.id),
              ),
          ],
        ),
      ),
    ),
  );
  if (picked == null || !context.mounted) return false;
  try {
    var id = picked;
    if (id.isEmpty) {
      final name = await askAlbumName(context);
      if (name == null) return false;
      id = (await api.createAlbum(name)).id;
    }
    await api.addPhotosToAlbum(id, photoIds);
    if (context.mounted) _toast(context, '已加入相册');
    return true;
  } catch (_) {
    if (context.mounted) _toast(context, '没有加进去，请稍后再试');
    return false;
  }
}

/// Whose photo a tile shows, when it is someone else's.
class PhotoOwnerTag extends StatelessWidget {
  const PhotoOwnerTag(this.name, {super.key});
  final String name;

  @override
  Widget build(BuildContext context) => Container(
        constraints: const BoxConstraints(maxWidth: 96),
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
        decoration: BoxDecoration(
          color: PbColors.overlay,
          borderRadius: BorderRadius.circular(9),
        ),
        child: Text(name,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
                color: PbColors.text, fontSize: 10.5, height: 1.25)),
      );
}
