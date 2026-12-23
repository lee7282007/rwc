/// Where a recording is in its life.
///
/// [recording]: segments on disk, not yet merged into one file (still
/// recording, or the app died while it was). [processing]: stopped and kept
/// on the phone as its segments; joining and checksumming run in the
/// background, and meanwhile it plays and takes a name. [pending]: one file,
/// waiting to upload. [uploaded]: the node has it. [failed]: the last upload
/// failed; it is retried on its own (RecordingSync).
enum UploadStatus { recording, processing, pending, uploaded, failed }

const String defaultRecordingTitle = '会议';

/// What one piece of a meeting is.
enum CaptureKind { audio, video, photo }

/// One file captured during a meeting: an audio segment, a video clip or a
/// photo. A meeting's pieces are ordered by [startedAt] alone.
class CaptureItem {
  final String id;
  final CaptureKind kind;

  /// The file on the phone.
  final String path;

  /// When this piece began, UTC.
  final DateTime startedAt;

  /// 0 for a photo, and for an audio segment still being written.
  final int durationMs;

  /// Empty until the file is closed.
  final String checksum;

  const CaptureItem({
    required this.id,
    required this.kind,
    required this.path,
    required this.startedAt,
    this.durationMs = 0,
    this.checksum = '',
  });

  CaptureItem copyWith({String? path, int? durationMs, String? checksum}) =>
      CaptureItem(
        id: id,
        kind: kind,
        path: path ?? this.path,
        startedAt: startedAt,
        durationMs: durationMs ?? this.durationMs,
        checksum: checksum ?? this.checksum,
      );

  /// A video or a photo: a file of its own, uploaded to the photo library.
  bool get isVisual => kind != CaptureKind.audio;

  Map<String, dynamic> toJson() => {
        'id': id,
        'kind': kind.name,
        'path': path,
        'startedAt': startedAt.toIso8601String(),
        'durationMs': durationMs,
        'checksum': checksum,
      };

  /// The entry for this item in the node's meeting upload.
  Map<String, dynamic> toManifest() => {
        'id': id,
        'kind': kind.name,
        'started_at': startedAt.toUtc().toIso8601String(),
        'duration_ms': durationMs,
        if (isVisual) 'checksum': checksum,
      };

  factory CaptureItem.fromJson(Map<String, dynamic> j) => CaptureItem(
        id: j['id'] as String,
        kind: CaptureKind.values.byName(j['kind'] as String),
        path: j['path'] as String,
        startedAt: DateTime.parse(j['startedAt'] as String),
        durationMs: (j['durationMs'] as int?) ?? 0,
        checksum: (j['checksum'] as String?) ?? '',
      );

  @override
  bool operator ==(Object other) =>
      other is CaptureItem &&
      other.id == id &&
      other.kind == kind &&
      other.path == path &&
      other.startedAt == startedAt &&
      other.durationMs == durationMs &&
      other.checksum == checksum;

  @override
  int get hashCode =>
      Object.hash(id, kind, path, startedAt, durationMs, checksum);

  @override
  String toString() => 'CaptureItem($id, ${kind.name}, $path)';
}

class Recording {
  final String id;
  final String filename;

  /// The merged file. Empty while [status] is [UploadStatus.recording].
  final String path;
  final int durationMs;

  /// When recording began, UTC.
  final DateTime createdAt;
  final UploadStatus status;
  final String checksum;

  /// What the person called it; it becomes the file name on the node.
  final String title;

  /// Everything captured, in time order. While recording, audio items are
  /// segments still to be joined; once joined into [path], one per stretch
  /// of unbroken audio. Video and photo items are whole files and stay.
  final List<CaptureItem> items;

  /// Audio segment files written so far, in order. Only meaningful while
  /// [status] is [UploadStatus.recording].
  List<String> get segments => [
        for (final i in items)
          if (i.kind == CaptureKind.audio) i.path
      ];

  /// The phone's UTC offset when recording began, so the node names the file
  /// by the time the person saw.
  final int tzOffsetMin;

  /// Put back together after the app stopped mid-recording.
  final bool recovered;

  /// The node's id for it once uploaded.
  final String? remoteId;

  /// Videos and photos the node has confirmed it holds, byte for byte (same
  /// checksum): only these may be freed from the phone.
  final Set<String> onNode;

  /// The phone's copies were deleted after the node confirmed it has them;
  /// the meeting stays listed and plays from the node.
  final bool freed;

  /// The node has every file of this meeting, so the phone's may go.
  bool get safeToFree =>
      status == UploadStatus.uploaded &&
      remoteId != null &&
      visualItems.every((i) => onNode.contains(i.id));

  Recording({
    required this.id,
    required this.filename,
    required this.path,
    required this.durationMs,
    required this.createdAt,
    required this.status,
    required this.checksum,
    this.title = defaultRecordingTitle,
    List<CaptureItem> items = const [],
    int? tzOffsetMin,
    this.recovered = false,
    this.remoteId,
    Set<String> onNode = const {},
    this.freed = false,
  })  : items = _inTimeOrder(items),
        onNode = Set.unmodifiable(onNode),
        tzOffsetMin = tzOffsetMin ?? DateTime.now().timeZoneOffset.inMinutes;

  /// Sorted by start time; pieces that began at the same instant keep the
  /// order they were given in.
  static List<CaptureItem> _inTimeOrder(List<CaptureItem> items) {
    final indexed = items.indexed.toList()
      ..sort((a, b) {
        final c = a.$2.startedAt.compareTo(b.$2.startedAt);
        return c != 0 ? c : a.$1.compareTo(b.$1);
      });
    return List.unmodifiable([for (final e in indexed) e.$2]);
  }

  Recording copyWith({
    String? filename,
    String? path,
    int? durationMs,
    UploadStatus? status,
    String? checksum,
    String? title,
    List<CaptureItem>? items,
    int? tzOffsetMin,
    bool? recovered,
    String? remoteId,
    Set<String>? onNode,
    bool? freed,
  }) =>
      Recording(
        id: id,
        filename: filename ?? this.filename,
        path: path ?? this.path,
        durationMs: durationMs ?? this.durationMs,
        createdAt: createdAt,
        status: status ?? this.status,
        checksum: checksum ?? this.checksum,
        title: title ?? this.title,
        items: items ?? this.items,
        tzOffsetMin: tzOffsetMin ?? this.tzOffsetMin,
        recovered: recovered ?? this.recovered,
        remoteId: remoteId ?? this.remoteId,
        onNode: onNode ?? this.onNode,
        freed: freed ?? this.freed,
      );

  Map<String, dynamic> toJson() => {
        'id': id,
        'filename': filename,
        'path': path,
        'durationMs': durationMs,
        'createdAt': createdAt.toIso8601String(),
        'status': status.name,
        'checksum': checksum,
        'title': title,
        'items': [for (final i in items) i.toJson()],
        'tzOffsetMin': tzOffsetMin,
        'recovered': recovered,
        if (remoteId != null) 'remoteId': remoteId,
        if (onNode.isNotEmpty) 'onNode': onNode.toList(),
        if (freed) 'freed': true,
      };

  factory Recording.fromJson(Map<String, dynamic> j) {
    final createdAt = DateTime.parse(j['createdAt'] as String);
    final items = j['items'] as List<dynamic>?;
    return Recording(
      id: j['id'] as String,
      filename: j['filename'] as String,
      path: j['path'] as String,
      durationMs: j['durationMs'] as int,
      createdAt: createdAt,
      status: UploadStatus.values.byName(j['status'] as String),
      checksum: j['checksum'] as String,
      title: (j['title'] as String?) ?? defaultRecordingTitle,
      items: items != null
          ? [
              for (final i in items)
                CaptureItem.fromJson(i as Map<String, dynamic>)
            ]
          : _legacySegments(j['segments'] as List<dynamic>?, createdAt),
      tzOffsetMin: j['tzOffsetMin'] as int?,
      recovered: (j['recovered'] as bool?) ?? false,
      remoteId: j['remoteId'] as String?,
      onNode: {
        for (final id in (j['onNode'] as List<dynamic>? ?? const []))
          id as String
      },
      freed: (j['freed'] as bool?) ?? false,
    );
  }

  /// Builds before meetings had items saved a plain list of audio segment
  /// paths. Their start times were never kept; all that matters is that they
  /// stay in order, which equal times and list order give.
  static List<CaptureItem> _legacySegments(
          List<dynamic>? segments, DateTime createdAt) =>
      [
        for (final (n, s) in (segments ?? const []).indexed)
          CaptureItem(
            id: audioItemId(n),
            kind: CaptureKind.audio,
            path: s as String,
            startedAt: createdAt,
          )
      ];

  /// 'aud-000', 'aud-001', …: the n-th audio segment of a meeting.
  static String audioItemId(int n) => itemId(CaptureKind.audio, n);

  /// 'vid-000' / 'pic-000': the n-th video or photo of a meeting.
  static String itemId(CaptureKind kind, int n) {
    final prefix = switch (kind) {
      CaptureKind.audio => 'aud',
      CaptureKind.video => 'vid',
      CaptureKind.photo => 'pic',
    };
    return '$prefix-${n.toString().padLeft(3, '0')}';
  }

  /// How many items of [kind] the meeting has.
  int countOf(CaptureKind kind) => items.where((i) => i.kind == kind).length;

  /// Videos and photos taken during the meeting.
  List<CaptureItem> get visualItems => [
        for (final i in items)
          if (i.isVisual) i
      ];
}
