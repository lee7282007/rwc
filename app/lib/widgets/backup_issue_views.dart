import 'package:flutter/material.dart';
import 'package:intl/intl.dart';

import '../services/backup_issue_store.dart';
import '../theme/pb_theme.dart';
import '../services/photo_selection.dart' show formatBytes;

/// The reason, in plain Chinese, that an item is not backed up.
String backupIssueReason(BackupIssue issue, {required bool isVideo}) {
  final size = issue.bytes > 0 ? formatBytes(issue.bytes) : null;
  final item = isVideo ? '视频' : '照片';
  final sent = issue.sent;
  final progress = sent != null && sent > 0 && size != null
      ? '已传 ${formatBytes(sent)} / $size'
      : null;
  switch (issue.code) {
    case BackupIssueCode.noSpace:
      final free = issue.free;
      final left = free != null ? '（剩余 ${formatBytes(free)}）' : '';
      if (size == null) return '未备份：手机剩余空间不足，无法导出原件$left';
      final which = isVideo ? '这段 $size $item' : '这张 $size $item';
      return '未备份：手机剩余空间不足，备份$which需要约 $size 临时空间$left';
    case BackupIssueCode.icloudDownload:
      return size == null ? '未备份：原件在 iCloud，需先下载' : '未备份：原件在 iCloud，需先下载 $size';
    case BackupIssueCode.icloudUnavailable:
      return '未备份：无法从 iCloud 下载原件，请检查网络和 iCloud 后重试';
    case BackupIssueCode.truncatedExport:
      return '未备份：导出的原件不完整，已丢弃，重试会重新导出';
    case BackupIssueCode.exportFailed:
      return issue.detail.contains('timed out')
          ? '未备份：导出原件超时，请让任我存留在前台后重试'
          : '未备份：无法读取原件，请稍后重试';
    case BackupIssueCode.network:
      return progress != null ? '未备份：上传中断，$progress' : '未备份：上传中断，网络连接失败';
    case BackupIssueCode.nodeNoSpace:
      if (size == null) return '未备份：电脑上的移动硬盘空间不足';
      final which = isVideo ? '这段 $size $item' : '这张 $size $item';
      return '未备份：电脑上的移动硬盘空间不足，放不下$which';
  }
  final status = BackupIssueCode.httpStatus(issue.code);
  if (status == 401 || status == 403) {
    return '未备份：存储节点拒绝了上传（HTTP $status），请重新登录后重试';
  }
  if (status != null) {
    final tail = progress != null ? '，$progress' : '';
    return '未备份：存储节点返回错误（HTTP $status）$tail';
  }
  return '未备份：${issue.code}';
}

/// Whether a grid tile shows the "!" badge: there is a recorded reason, the
/// item is not backed up, and it is not uploading right now (the ring wins).
bool showBackupIssueBadge({
  required BackupIssue? issue,
  required bool backedUp,
  required bool uploading,
}) =>
    issue != null && !backedUp && !uploading;

/// The small coral "!" drawn on a tile that a backup run gave up on.
class BackupIssueBadge extends StatelessWidget {
  const BackupIssueBadge({super.key, this.onTap});

  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    return Semantics(
      button: true,
      label: '未备份，查看原因',
      child: GestureDetector(
        onTap: onTap,
        behavior: HitTestBehavior.opaque,
        // A bigger hit area than the dot itself.
        child: Padding(
          padding: const EdgeInsets.all(4),
          child: Container(
            width: 18,
            height: 18,
            alignment: Alignment.center,
            decoration: BoxDecoration(
              color: PbColors.coral,
              shape: BoxShape.circle,
              border: Border.all(color: PbColors.bg, width: 1.5),
            ),
            child: const Text(
              '!',
              style: TextStyle(
                color: Color(0xFF2B0B04),
                fontSize: 12,
                height: 1,
                fontWeight: FontWeight.w800,
              ),
            ),
          ),
        ),
      ),
    );
  }
}

String _when(DateTime at) => DateFormat('M月d日 HH:mm').format(at.toLocal());

String _attemptsLine(BackupIssue issue) =>
    '已尝试 ${issue.attempts} 次 · 最近 ${_when(issue.lastAt)}';

/// The sheet a badge opens: the reason and a 重试 button.
class BackupIssueSheet extends StatelessWidget {
  const BackupIssueSheet({
    super.key,
    required this.issue,
    required this.isVideo,
    required this.onRetry,
  });

  final BackupIssue issue;
  final bool isVideo;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 4, 20, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(
              backupIssueReason(issue, isVideo: isVideo),
              style: const TextStyle(
                color: PbColors.text,
                fontSize: 16,
                height: 1.4,
                fontWeight: FontWeight.w600,
              ),
            ),
            const SizedBox(height: 8),
            Text(
              _attemptsLine(issue),
              style: const TextStyle(fontSize: 12, color: PbColors.text2),
            ),
            if (issue.detail.isNotEmpty) ...[
              const SizedBox(height: 2),
              Text(
                issue.detail,
                maxLines: 3,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontSize: 11, color: PbColors.text3),
              ),
            ],
            const SizedBox(height: 16),
            FilledButton(
              onPressed: () {
                Navigator.of(context).pop();
                onRetry();
              },
              child: const Text('重试'),
            ),
          ],
        ),
      ),
    );
  }
}

Future<void> showBackupIssueSheet(
  BuildContext context, {
  required BackupIssue issue,
  required bool isVideo,
  required VoidCallback onRetry,
}) =>
    showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (_) =>
          BackupIssueSheet(issue: issue, isVideo: isVideo, onRetry: onRetry),
    );

/// The progress line's 「K 项未能备份 · 查看」.
class BackupIssuesSummaryLink extends StatelessWidget {
  const BackupIssuesSummaryLink({
    super.key,
    required this.count,
    required this.onTap,
    this.color = PbColors.coral,
  });

  final int count;
  final VoidCallback onTap;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      behavior: HitTestBehavior.opaque,
      child: Text(
        '$count 项未能备份 · 查看',
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(
          fontSize: 13,
          height: 1,
          fontWeight: FontWeight.w700,
          color: color,
        ),
      ),
    );
  }
}

/// One row of the 「未能备份」 list.
@immutable
class BackupIssueEntry {
  const BackupIssueEntry({
    required this.assetId,
    required this.label,
    required this.isVideo,
    required this.issue,
  });

  final String assetId;
  final String label;
  final bool isVideo;
  final BackupIssue issue;
}

/// Everything not backed up, with its reason and a 重试 per row.
class BackupIssuesListSheet extends StatelessWidget {
  const BackupIssuesListSheet({
    super.key,
    required this.entries,
    required this.onRetry,
    required this.onRetryAll,
  });

  final List<BackupIssueEntry> entries;
  final void Function(String assetId) onRetry;
  final VoidCallback onRetryAll;

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 12, 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    '${entries.length} 项未能备份',
                    style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 17,
                        fontWeight: FontWeight.w700),
                  ),
                ),
                if (entries.length > 1)
                  TextButton(
                    onPressed: () {
                      Navigator.of(context).pop();
                      onRetryAll();
                    },
                    child: const Text('全部重试'),
                  ),
              ],
            ),
          ),
          Flexible(
            child: ListView.separated(
              shrinkWrap: true,
              itemCount: entries.length,
              separatorBuilder: (_, __) => const Divider(height: 1),
              itemBuilder: (_, i) {
                final e = entries[i];
                return ListTile(
                  leading: Icon(
                    e.isVideo ? Icons.videocam_outlined : Icons.photo_outlined,
                  ),
                  title: Text(
                    e.label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                  ),
                  subtitle:
                      Text(backupIssueReason(e.issue, isVideo: e.isVideo)),
                  trailing: TextButton(
                    onPressed: () => onRetry(e.assetId),
                    child: const Text('重试'),
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}

Future<void> showBackupIssuesListSheet(
  BuildContext context, {
  required List<BackupIssueEntry> entries,
  required void Function(String assetId) onRetry,
  required VoidCallback onRetryAll,
}) =>
    showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      constraints: BoxConstraints(
        maxHeight: MediaQuery.of(context).size.height * 0.7,
      ),
      builder: (_) => BackupIssuesListSheet(
        entries: entries,
        onRetry: onRetry,
        onRetryAll: onRetryAll,
      ),
    );
