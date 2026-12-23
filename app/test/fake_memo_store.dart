import 'package:rwc_app/models/memo.dart';
import 'package:rwc_app/services/memo_client.dart';

/// The node's 备忘录 in memory, behaving as the node does.
class FakeMemos implements MemoStore {
  final List<Memo> items = [];
  final List<MemoWorker> seen = [];
  int _next = 1;
  int _nextLog = 100;
  bool offline = false;

  /// What "now" is for what this fake writes.
  DateTime clock = DateTime(2026, 11, 5, 11);

  Memo _make(String text,
          {MemoStatus status = MemoStatus.todo,
          String assignee = '',
          String createdBy = memoOwnerAuthor,
          String claimedBy = '',
          DateTime? acceptedAt,
          List<MemoLog> logs = const []}) =>
      Memo(
        id: _next++,
        text: text,
        status: status,
        assignee: assignee,
        createdBy: createdBy,
        claimedBy: claimedBy,
        createdAt: DateTime(2026, 11, 5, 9),
        updatedAt: DateTime(2026, 11, 5, 9),
        doneAt: status == MemoStatus.done ? DateTime(2026, 11, 5, 10) : null,
        acceptedAt: acceptedAt,
        logCount: logs.length,
        lastLog: logs.isEmpty ? null : logs.last,
        logs: logs,
      );

  Memo seed(String text,
      {MemoStatus status = MemoStatus.todo,
      String assignee = '',
      String createdBy = memoOwnerAuthor,
      String claimedBy = '',
      DateTime? acceptedAt,
      List<MemoLog> logs = const []}) {
    final m = _make(text,
        status: status,
        assignee: assignee,
        createdBy: createdBy,
        claimedBy: claimedBy,
        acceptedAt: acceptedAt,
        logs: logs);
    items.add(m);
    return m;
  }

  void worker(String name, DateTime lastSeen) =>
      seen.add(MemoWorker(name: name, lastSeen: lastSeen));

  void _check() {
    if (offline) throw StateError('offline');
  }

  Memo _replace(int id, Memo Function(Memo) f) {
    final i = items.indexWhere((m) => m.id == id);
    items[i] = f(items[i]);
    return items[i];
  }

  Memo byId(int id) => items.firstWhere((m) => m.id == id);

  @override
  Future<List<Memo>> list() async {
    _check();
    return List.of(items);
  }

  @override
  Future<Memo> get(int id) async {
    _check();
    return byId(id);
  }

  @override
  Future<Memo> create(String text, {String assignee = ''}) async {
    _check();
    final m = _make(text, assignee: assignee);
    items.add(m);
    return m;
  }

  @override
  Future<Memo> setStatus(int id, MemoStatus status) async {
    _check();
    return _replace(
        id,
        (m) => m.copyWith(
              status: status,
              claimedBy: status == MemoStatus.todo ? '' : null,
              doneAt: () => status == MemoStatus.done ? clock : null,
              acceptedAt: () => status == MemoStatus.done ? m.acceptedAt : null,
            ));
  }

  @override
  Future<Memo> update(int id, {String? text, String? assignee}) async {
    _check();
    return _replace(id, (m) => m.copyWith(text: text, assignee: assignee));
  }

  @override
  Future<void> delete(int id) async {
    _check();
    items.removeWhere((m) => m.id == id);
  }

  @override
  Future<MemoLog> addLog(int id, String text) async {
    _check();
    final log = MemoLog(
        id: _nextLog++, author: memoOwnerAuthor, text: text, createdAt: clock);
    _replace(
        id,
        (m) => m.copyWith(
              logs: [...m.logs, log],
              status: m.isWaiting ? MemoStatus.doing : null,
              replied: m.isActive && m.claimedBy.isNotEmpty ? true : null,
            ));
    return log;
  }

  @override
  Future<List<MemoWorker>> workers() async {
    _check();
    return List.of(seen);
  }

  @override
  Future<List<Memo>> feed(String worker) async {
    _check();
    return items
        .where((m) =>
            m.claimedBy == worker ||
            (m.claimedBy.isEmpty && m.assignee == worker))
        .toList();
  }

  @override
  Future<Memo> accept(int id) async {
    _check();
    if (!byId(id).isDone) throw StateError('not done');
    return _replace(id, (m) => m.copyWith(acceptedAt: () => clock));
  }

  @override
  Future<Memo> reopen(int id, String reason) async {
    _check();
    if (!byId(id).isDone) throw StateError('not done');
    final log = MemoLog(
        id: _nextLog++,
        author: memoOwnerAuthor,
        text: '没做好，重开：$reason',
        createdAt: clock);
    return _replace(
        id,
        (m) => m.copyWith(
              status: m.claimedBy.isEmpty ? MemoStatus.todo : MemoStatus.doing,
              doneAt: () => null,
              acceptedAt: () => null,
              replied: m.claimedBy.isNotEmpty,
              logs: [...m.logs, log],
            ));
  }
}
