import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../services/app_logger.dart';
import '../theme/pb_theme.dart';

/// Copyable runtime log viewer — the only way to see backup diagnostics on a
/// TestFlight build.
class LogsScreen extends StatefulWidget {
  const LogsScreen({super.key});

  @override
  State<LogsScreen> createState() => _LogsScreenState();
}

class _LogsScreenState extends State<LogsScreen> {
  final _scroll = ScrollController();

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _copyAll() async {
    // Copy exactly what's on screen — the in-memory buffer. dump() reads the
    // log FILE, whose appends are best-effort and swallow errors, so on a
    // device where file writes fail it returned empty and we copied nothing
    // while still claiming success. The in-memory entries are the source of
    // truth for what the user sees (and are far smaller than the rotated file,
    // which iOS can silently fail to place on the clipboard).
    var text = AppLogger.instance.entries.join('\n');
    if (text.isEmpty) {
      // Memory empty (e.g. right after a cold start) — fall back to the file.
      text = await AppLogger.instance.dump();
    }
    if (text.isEmpty) text = '(空)';
    var ok = true;
    try {
      await Clipboard.setData(ClipboardData(text: text));
    } catch (_) {
      ok = false;
    }
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(ok ? '已复制 ${text.length} 字到剪贴板' : '复制失败,请重试'),
      ),
    );
  }

  Future<void> _clear() async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('清空日志？'),
        content: const Text('清空后无法恢复。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('清空'),
          ),
        ],
      ),
    );
    if (confirmed == true) {
      await AppLogger.instance.clear();
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('运行日志'),
        actions: [
          IconButton(
            tooltip: '复制全部',
            icon: const Icon(Icons.copy_all_rounded),
            onPressed: _copyAll,
          ),
          IconButton(
            tooltip: '清空',
            icon: const Icon(Icons.delete_outline_rounded),
            onPressed: _clear,
          ),
        ],
      ),
      body: ValueListenableBuilder<int>(
        valueListenable: AppLogger.instance.revision,
        builder: (context, _, __) {
          final entries = AppLogger.instance.entries;
          if (entries.isEmpty) {
            return const Center(
              child: Text('暂无日志', style: TextStyle(color: PbColors.text2)),
            );
          }
          return SelectionArea(
            child: ListView.builder(
              controller: _scroll,
              reverse: true,
              padding: const EdgeInsets.fromLTRB(12, 8, 12, 24),
              itemCount: entries.length,
              itemBuilder: (context, i) {
                final line = entries[entries.length - 1 - i];
                final isError = line.contains('[crash]') ||
                    line.contains('fail') ||
                    line.contains('error');
                return Padding(
                  padding: const EdgeInsets.symmetric(vertical: 2),
                  child: Text(
                    line,
                    style: TextStyle(
                      fontSize: 12,
                      height: 1.35,
                      fontFamily: PbFonts.mono,
                      fontFamilyFallback: PbFonts.phoneMonoFallback,
                      color: isError ? PbColors.coral : null,
                    ),
                  ),
                );
              },
            ),
          );
        },
      ),
      floatingActionButton: FloatingActionButton.extended(
        onPressed: _copyAll,
        icon: const Icon(Icons.copy_rounded),
        label: const Text('复制全部'),
      ),
    );
  }
}
