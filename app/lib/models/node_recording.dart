/// A meeting recording as the storage node lists it.
class NodeRecording {
  final String id;
  final String title;
  final String relPath;
  final int size;
  final int durationMs;
  final DateTime recordedAt;
  final int tzOffsetMin;
  final String deviceId;

  /// Absolute path on the node's disk; only sent to the desktop app.
  final String path;

  const NodeRecording({
    required this.id,
    required this.title,
    required this.relPath,
    required this.size,
    required this.durationMs,
    required this.recordedAt,
    required this.tzOffsetMin,
    required this.deviceId,
    required this.path,
  });

  /// The start time as the recording phone's clock showed it, as a UTC value
  /// holding that wall time — format it, don't convert it.
  DateTime get recordedAtLocal =>
      recordedAt.toUtc().add(Duration(minutes: tzOffsetMin));

  factory NodeRecording.fromJson(Map<String, dynamic> j) => NodeRecording(
        id: j['id'] as String,
        title: (j['title'] as String?) ?? '',
        relPath: (j['rel_path'] as String?) ?? '',
        size: (j['size'] as num?)?.toInt() ?? 0,
        durationMs: (j['duration_ms'] as num?)?.toInt() ?? 0,
        recordedAt: DateTime.parse(j['recorded_at'] as String),
        tzOffsetMin: (j['tz_offset_min'] as num?)?.toInt() ?? 0,
        deviceId: (j['device_id'] as String?) ?? '',
        path: (j['path'] as String?) ?? '',
      );
}

/// The node's recordings and the folder they live in.
class RecordingList {
  final List<NodeRecording> items;
  final String folder;
  const RecordingList({required this.items, required this.folder});

  factory RecordingList.fromJson(Map<String, dynamic> j) => RecordingList(
        items: [
          for (final r in (j['recordings'] as List<dynamic>? ?? const []))
            NodeRecording.fromJson(r as Map<String, dynamic>)
        ],
        folder: (j['folder'] as String?) ?? '',
      );
}
