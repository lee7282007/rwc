/// One item of the 备忘录, as the node keeps it (server/model/memo.go).
/// [waiting] is 等你决定: the AI tool on it asked the owner something; the
/// owner's note answers and puts it back to [doing].
enum MemoStatus { todo, doing, waiting, done }

/// Who wrote an item or a note when it was the owner rather than an AI tool.
const String memoOwnerAuthor = '我';

class MemoLog {
  final int id;
  final String author;
  final String text;
  final DateTime createdAt;

  const MemoLog({
    required this.id,
    required this.author,
    required this.text,
    required this.createdAt,
  });

  bool get byOwner => author == memoOwnerAuthor;

  factory MemoLog.fromJson(Map<String, dynamic> j) => MemoLog(
        id: (j['id'] as num).toInt(),
        author: (j['author'] as String?) ?? '',
        text: (j['text'] as String?) ?? '',
        createdAt: DateTime.parse(j['created_at'] as String),
      );
}

/// A question an AI tool put to the owner (its ask_owner note): the question
/// and the answers it offered, from "…\n可选：A / B".
class MemoQuestion {
  final String text;
  final List<String> options;
  const MemoQuestion(this.text, this.options);

  factory MemoQuestion.parse(String note) {
    const marker = '\n可选：';
    final at = note.lastIndexOf(marker);
    if (at < 0) return MemoQuestion(note.trim(), const []);
    final options = note
        .substring(at + marker.length)
        .split(' / ')
        .map((o) => o.trim())
        .where((o) => o.isNotEmpty)
        .toList();
    return MemoQuestion(note.substring(0, at).trim(), options);
  }
}

class Memo {
  final int id;
  final String text;
  final MemoStatus status;

  /// Who should do it, e.g. "Mac mini · Claude Code"; empty for anyone.
  final String assignee;

  /// "我", or the AI tool that wrote it.
  final String createdBy;

  /// Who took it, while in progress or once done.
  final String claimedBy;
  final DateTime createdAt;
  final DateTime updatedAt;
  final DateTime? doneAt;

  /// When the owner looked a done item over and put it away.
  final DateTime? acceptedAt;
  final int logCount;

  /// While someone is on it, the owner wrote last: the AI tool has a reply
  /// it has not answered yet.
  final bool replied;

  /// The newest note, null when there is none.
  final MemoLog? lastLog;

  /// Oldest first; filled in when one memo, or one computer's, is fetched.
  final List<MemoLog> logs;

  const Memo({
    required this.id,
    required this.text,
    required this.status,
    this.assignee = '',
    this.createdBy = memoOwnerAuthor,
    this.claimedBy = '',
    required this.createdAt,
    required this.updatedAt,
    this.doneAt,
    this.acceptedAt,
    this.logCount = 0,
    this.replied = false,
    this.lastLog,
    this.logs = const [],
  });

  bool get isDone => status == MemoStatus.done;

  /// An AI tool asked and waits for the owner's answer.
  bool get isWaiting => status == MemoStatus.waiting;

  /// Taken and not finished: waiting on the owner, or in progress.
  bool get isActive =>
      status == MemoStatus.doing || status == MemoStatus.waiting;

  /// Done and looked over by the owner.
  bool get isAccepted => isDone && acceptedAt != null;

  /// Written by an AI tool, not by the owner.
  bool get byAgent => createdBy.isNotEmpty && createdBy != memoOwnerAuthor;

  /// When anything last happened to it.
  DateTime get lastActivity => lastLog?.createdAt.isAfter(updatedAt) == true
      ? lastLog!.createdAt
      : updatedAt;

  /// The question its AI tool is waiting on the owner for, if any: its
  /// newest note by that tool.
  MemoQuestion? get question {
    if (!isWaiting) return null;
    final source = logs.isNotEmpty ? logs : [if (lastLog != null) lastLog!];
    for (final l in source.reversed) {
      if (l.author == claimedBy) return MemoQuestion.parse(l.text);
    }
    return null;
  }

  Memo copyWith({
    MemoStatus? status,
    String? text,
    String? assignee,
    String? claimedBy,
    DateTime? updatedAt,
    DateTime? Function()? doneAt,
    DateTime? Function()? acceptedAt,
    bool? replied,
    List<MemoLog>? logs,
  }) {
    final newLogs = logs ?? this.logs;
    return Memo(
      id: id,
      text: text ?? this.text,
      status: status ?? this.status,
      assignee: assignee ?? this.assignee,
      createdBy: createdBy,
      claimedBy: claimedBy ?? this.claimedBy,
      createdAt: createdAt,
      updatedAt: updatedAt ?? this.updatedAt,
      doneAt: doneAt != null ? doneAt() : this.doneAt,
      acceptedAt: acceptedAt != null ? acceptedAt() : this.acceptedAt,
      logCount: logs != null ? newLogs.length : logCount,
      replied: replied ?? this.replied,
      lastLog: logs != null ? (newLogs.isEmpty ? null : newLogs.last) : lastLog,
      logs: newLogs,
    );
  }

  factory Memo.fromJson(Map<String, dynamic> j) => Memo(
        id: (j['id'] as num).toInt(),
        text: (j['text'] as String?) ?? '',
        status: MemoStatus.values.asNameMap()[j['status']] ?? MemoStatus.todo,
        assignee: (j['assignee'] as String?) ?? '',
        createdBy: (j['created_by'] as String?) ?? memoOwnerAuthor,
        claimedBy: (j['claimed_by'] as String?) ?? '',
        createdAt: DateTime.parse(j['created_at'] as String),
        updatedAt: DateTime.parse(j['updated_at'] as String),
        doneAt: j['done_at'] == null
            ? null
            : DateTime.parse(j['done_at'] as String),
        acceptedAt: j['accepted_at'] == null
            ? null
            : DateTime.parse(j['accepted_at'] as String),
        logCount: (j['log_count'] as num?)?.toInt() ?? 0,
        replied: (j['replied'] as bool?) ?? false,
        lastLog: j['last_log'] == null
            ? null
            : MemoLog.fromJson(j['last_log'] as Map<String, dynamic>),
        logs: [
          for (final l in (j['logs'] as List<dynamic>? ?? const []))
            MemoLog.fromJson(l as Map<String, dynamic>)
        ],
      );
}

/// An AI tool on one of the owner's computers, as the memo last saw it.
class MemoWorker {
  final String name;
  final DateTime lastSeen;
  const MemoWorker({required this.name, required this.lastSeen});

  factory MemoWorker.fromJson(Map<String, dynamic> j) => MemoWorker(
        name: (j['name'] as String?) ?? '',
        lastSeen: DateTime.parse(j['last_seen'] as String),
      );
}
