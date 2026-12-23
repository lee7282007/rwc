import 'package:flutter/material.dart';

import '../services/auth_service.dart';
import '../services/members_service.dart';
import '../theme/pb_theme.dart';

/// What the owner is told about privacy, under the roster.
const membersOwnerFootnote = '各用户备份的照片，默认只有自己看得到。'
    '你可以在电脑上的「全部用户」视图里看所有用户的照片，方便管理空间。'
    '用户的录音、备忘录、通讯录和日程，你看不到。';

/// What a member is told, in place of the roster they may not read.
const membersUserNotice = '你是这台备份电脑的用户。'
    '管理员能在电脑上的「全部用户」视图里看到你备份的照片和视频，用来管理空间；'
    '你的录音、备忘录、通讯录和日程只有你自己能看。';

/// The users of one storage node: its users and pending invitations,
/// with invite and remove for the owner. Phone and desktop both show it.
class MembersPanel extends StatefulWidget {
  const MembersPanel({
    super.key,
    required this.nodeId,
    required this.service,
    this.myUserId,
    this.onChanged,
  });

  /// The registry id of the node these users share; null when the phone
  /// has not picked a backup server yet.
  final String? nodeId;
  final MembersService service;

  /// This account, to mark its own row; defaults to the signed-in one.
  final Future<String?> Function()? myUserId;

  /// Told after an invite or removal, with the roster as it now stands.
  final ValueChanged<MemberRoster>? onChanged;

  @override
  State<MembersPanel> createState() => _MembersPanelState();
}

class _MembersPanelState extends State<MembersPanel> {
  MemberRoster? _roster;
  bool _loading = true;
  bool _notOwner = false;
  String? _error;
  String? _me;
  bool _busy = false;

  static const _name = TextStyle(
      color: PbColors.text, fontSize: 14.5, fontWeight: FontWeight.w600);
  static const _hint = TextStyle(color: PbColors.text2, fontSize: 12.5);
  static const _note =
      TextStyle(color: PbColors.text3, fontSize: 12, height: 17 / 12);

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(MembersPanel old) {
    super.didUpdateWidget(old);
    if (old.nodeId != widget.nodeId) _load();
  }

  Future<void> _load() async {
    final nodeId = widget.nodeId;
    if (nodeId == null || nodeId.isEmpty) {
      setState(() => _loading = false);
      return;
    }
    setState(() {
      _loading = true;
      _error = null;
      _notOwner = false;
    });
    try {
      _me ??= await (widget.myUserId ?? () => AuthService().getUserId())();
      final roster = await widget.service.roster(nodeId);
      if (!mounted) return;
      setState(() {
        _roster = roster;
        _loading = false;
      });
    } on NotNodeOwner {
      if (mounted) {
        setState(() {
          _notOwner = true;
          _loading = false;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = e.toString();
          _loading = false;
        });
      }
    }
  }

  Future<void> _run(Future<void> Function() action) async {
    setState(() => _busy = true);
    try {
      await action();
      final roster = await widget.service.roster(widget.nodeId!);
      if (!mounted) return;
      setState(() => _roster = roster);
      widget.onChanged?.call(roster);
    } catch (e) {
      _toast(e.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  void _toast(String text) {
    if (!mounted) return;
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(SnackBar(content: Text(text)));
  }

  Future<void> _invite() async {
    final phone = await showDialog<String>(
      context: context,
      builder: (_) => const _InviteDialog(),
    );
    if (phone == null || phone.trim().isEmpty) return;
    await _run(() async {
      final outcome = await widget.service.invite(widget.nodeId!, phone);
      _toast(outcome == InviteOutcome.joined
          ? '已加入'
          : '已邀请。等 TA 用这个手机号注册任我存后，会自动加入');
    });
  }

  Future<void> _remove(NodeMember m) async {
    final ok = await _confirm(
      '移除 ${m.displayName}？',
      '移除后，TA 不能再备份到这台电脑，也看不到共享给 TA 的相册。'
          'TA 已经备份的照片仍保留在这台电脑上。',
      '移除',
    );
    if (ok) await _run(() => widget.service.remove(widget.nodeId!, m.userId));
  }

  Future<void> _cancel(NodeInvite inv) async {
    final ok = await _confirm('撤回对 ${inv.phone} 的邀请？', '', '撤回');
    if (ok) {
      await _run(
          () => widget.service.cancelInvite(widget.nodeId!, inv.rawPhone));
    }
  }

  Future<bool> _confirm(String title, String body, String action) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(title),
        content: body.isEmpty ? null : Text(body),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消')),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(action, style: const TextStyle(color: PbColors.coral)),
          ),
        ],
      ),
    );
    return ok == true;
  }

  @override
  Widget build(BuildContext context) {
    if (_loading) {
      return const Padding(
        padding: EdgeInsets.all(20),
        child: Center(
            child: SizedBox(
                width: 20,
                height: 20,
                child: CircularProgressIndicator(strokeWidth: 2))),
      );
    }
    final nodeId = widget.nodeId;
    if (nodeId == null || nodeId.isEmpty) {
      return const _Message('先选一台备份服务器，再邀请其他用户一起备份到它。');
    }
    if (_notOwner) return const _Message(membersUserNotice);
    if (_error != null) {
      return Padding(
        padding: const EdgeInsets.all(14),
        child: Row(children: [
          Expanded(child: Text(_error!, style: _hint)),
          TextButton(onPressed: _load, child: const Text('重试')),
        ]),
      );
    }
    final roster = _roster ?? const MemberRoster();
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        for (final m in roster.members)
          ListTile(
            key: ValueKey('members-member-${m.userId}'),
            contentPadding: const EdgeInsets.symmetric(horizontal: 14),
            leading: Icon(
                m.isOwner ? Icons.shield_outlined : Icons.person_outline,
                color: m.isOwner ? PbColors.amber : PbColors.text2),
            title: Text(m.userId == _me ? '${m.displayName}（你）' : m.displayName,
                style: _name),
            subtitle: Text(m.isOwner ? '管理员' : '用户', style: _hint),
            trailing: m.isOwner
                ? null
                : IconButton(
                    tooltip: '移除',
                    icon: const Icon(Icons.person_remove_outlined,
                        color: PbColors.text3),
                    onPressed: _busy ? null : () => _remove(m),
                  ),
          ),
        for (final inv in roster.invites)
          ListTile(
            key: ValueKey('members-invite-${inv.rawPhone}'),
            contentPadding: const EdgeInsets.symmetric(horizontal: 14),
            leading: const Icon(Icons.mark_email_unread_outlined,
                color: PbColors.text3),
            title: Text('已邀请 ${inv.phone}', style: _name),
            subtitle: const Text('等 TA 用这个手机号注册任我存后自动加入', style: _hint),
            trailing: IconButton(
              tooltip: '撤回邀请',
              icon: const Icon(Icons.close_rounded, color: PbColors.text3),
              onPressed: _busy ? null : () => _cancel(inv),
            ),
          ),
        Padding(
          padding: const EdgeInsets.fromLTRB(8, 4, 8, 0),
          child: Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              key: const ValueKey('members-invite'),
              onPressed: _busy ? null : _invite,
              icon: const Icon(Icons.person_add_alt_1_rounded,
                  color: PbColors.amber),
              label: const Text('邀请用户',
                  style: TextStyle(
                      color: PbColors.amber, fontWeight: FontWeight.w600)),
            ),
          ),
        ),
        const Padding(
          padding: EdgeInsets.fromLTRB(14, 4, 14, 14),
          child: Text(membersOwnerFootnote, style: _note),
        ),
      ],
    );
  }
}

class _Message extends StatelessWidget {
  const _Message(this.text);
  final String text;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.all(14),
        child: Text(text,
            style: const TextStyle(
                color: PbColors.text2, fontSize: 13, height: 19 / 13)),
      );
}

class _InviteDialog extends StatefulWidget {
  const _InviteDialog();

  @override
  State<_InviteDialog> createState() => _InviteDialogState();
}

class _InviteDialogState extends State<_InviteDialog> {
  final _phone = TextEditingController();

  @override
  void dispose() {
    _phone.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('邀请用户'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text('填 TA 登录任我存用的手机号。还没注册也可以先邀请，TA 注册后自动加入。',
              style: TextStyle(fontSize: 13, height: 19 / 13)),
          const SizedBox(height: 12),
          TextField(
            key: const ValueKey('members-invite-phone'),
            controller: _phone,
            autofocus: true,
            keyboardType: TextInputType.phone,
            decoration: const InputDecoration(hintText: '手机号'),
            onSubmitted: (v) => Navigator.pop(context, v),
          ),
        ],
      ),
      actions: [
        TextButton(
            onPressed: () => Navigator.pop(context), child: const Text('取消')),
        TextButton(
          key: const ValueKey('members-invite-send'),
          onPressed: () => Navigator.pop(context, _phone.text),
          child: const Text('邀请'),
        ),
      ],
    );
  }
}
