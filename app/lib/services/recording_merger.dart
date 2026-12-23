import 'package:flutter/services.dart';

/// Outcome of joining a recording's segments into one file.
class MergeResult {
  final bool ok;
  final int durationMs;

  /// Segments that made it in. A crash can leave the last one unreadable;
  /// it is skipped rather than failing the whole meeting.
  final int usedSegments;

  const MergeResult(
      {required this.ok, this.durationMs = 0, this.usedSegments = 0});
}

abstract class SegmentMerger {
  Future<MergeResult> merge(List<String> segments, String outPath);
}

/// Joins segments on iOS with AVFoundation (RecordingMerger.swift). The
/// audio is copied, not re-encoded, so a two-hour meeting takes seconds.
class ChannelSegmentMerger implements SegmentMerger {
  static const channel = MethodChannel('renwocun/recording_merge');

  @override
  Future<MergeResult> merge(List<String> segments, String outPath) async {
    try {
      final r = await channel.invokeMapMethod<String, dynamic>(
          'merge', {'segments': segments, 'out': outPath});
      if (r == null) return const MergeResult(ok: false);
      return MergeResult(
        ok: r['ok'] == true,
        durationMs: (r['durationMs'] as num?)?.toInt() ?? 0,
        usedSegments: (r['used'] as num?)?.toInt() ?? 0,
      );
    } on MissingPluginException {
      return const MergeResult(ok: false);
    } on PlatformException {
      return const MergeResult(ok: false);
    }
  }
}
