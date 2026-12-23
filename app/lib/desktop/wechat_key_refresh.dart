import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

import 'wechat_keys.dart';

/// Starts a process; [Process.start] outside tests.
typedef StartProcess = Future<Process> Function(
    String executable, List<String> arguments);

/// Runs a process to the end; [Process.run] outside tests.
typedef RunProcess = Future<ProcessResult> Function(
    String executable, List<String> arguments);

enum KeyRefreshKind { progress, done, error }

/// One line of the key helper's output, or the outcome the app makes of it.
@immutable
class KeyRefreshEvent {
  const KeyRefreshEvent(this.kind,
      {this.step = '', this.message = '', this.code = '', this.dbs = 0});

  const KeyRefreshEvent.error(String code, String message)
      : this(KeyRefreshKind.error, code: code, message: message);

  final KeyRefreshKind kind;
  final String step;
  final String message;

  /// The error code: wechat_not_running, not_logged_in, permission_denied,
  /// unsupported_version, cancelled or failed from the helper; timeout from
  /// the app.
  final String code;

  /// How many databases got a key (done only).
  final int dbs;

  /// Parses one JSON line; null for anything else (the helper's stdout is
  /// JSON lines, but a stray line must not break the refresh).
  static KeyRefreshEvent? parse(String line) {
    Object? doc;
    try {
      doc = jsonDecode(line);
    } catch (_) {
      return null;
    }
    if (doc is! Map) return null;
    String str(String k) => doc is Map && doc[k] is String ? doc[k] : '';
    switch (doc['event']) {
      case 'progress':
        return KeyRefreshEvent(KeyRefreshKind.progress,
            step: str('step'), message: str('message'));
      case 'done':
        if (doc['ok'] != true) return null;
        return KeyRefreshEvent(KeyRefreshKind.done,
            dbs: (doc['dbs'] as num?)?.toInt() ?? 0);
      case 'error':
        return KeyRefreshEvent(KeyRefreshKind.error,
            code: str('code').isEmpty ? 'failed' : str('code'),
            message: str('message'));
    }
    return null;
  }
}

const _failedMessage = '获取密钥没有完成，请稍后再试';
const _cancelledMessage = '已取消';
const _timeoutMessage = '获取密钥超时，请确认微信已打开并登录后再试';

/// Runs the 微信 plugin's key helper: `<helper> refresh --json`.
///
/// The helper's stdout is JSON lines of progress, then one done or error.
/// Its stderr is developer diagnostics: drained, never shown or logged. It
/// is stopped with SIGTERM on [cancel] or after [timeout], then SIGKILL if it
/// has not gone after [killGrace].
class WechatKeyRefresher {
  WechatKeyRefresher({
    required this.helper,
    StartProcess? startProcess,
    RunProcess? runProcess,
    this.timeout = const Duration(minutes: 5),
    this.killGrace = const Duration(seconds: 10),
  })  : _start = startProcess ?? Process.start,
        _run = runProcess ?? Process.run;

  final String helper;
  final Duration timeout;
  final Duration killGrace;
  final StartProcess _start;
  final RunProcess _run;

  Process? _process;
  Timer? _killTimer;
  bool _cancelled = false;
  bool _timedOut = false;

  /// Whether WeChat is running (process `WeChat`). When pgrep itself cannot
  /// run, the helper is left to say.
  Future<bool> wechatRunning() async {
    try {
      final r = await _run('pgrep', ['-x', 'WeChat']);
      return r.exitCode == 0;
    } catch (_) {
      return true;
    }
  }

  /// Runs the helper once: its progress events, then exactly one done or
  /// error.
  Stream<KeyRefreshEvent> refresh() {
    final out = StreamController<KeyRefreshEvent>();
    unawaited(_refresh(out));
    return out.stream;
  }

  Future<void> _refresh(StreamController<KeyRefreshEvent> out) async {
    final Process proc;
    try {
      proc = await _start(helper, const ['refresh', '--json']);
    } catch (_) {
      out.add(const KeyRefreshEvent.error('failed', _failedMessage));
      await out.close();
      return;
    }
    _process = proc;
    if (_cancelled) _terminate();
    final deadline = Timer(timeout, () {
      _timedOut = true;
      _terminate();
    });
    unawaited(proc.stderr.drain<void>().catchError((_) {}));

    KeyRefreshEvent? last;
    final lines = Completer<void>();
    final sub = proc.stdout
        .transform(const Utf8Decoder(allowMalformed: true))
        .transform(const LineSplitter())
        .listen((line) {
      final e = KeyRefreshEvent.parse(line);
      if (e == null || last != null) return;
      if (e.kind == KeyRefreshKind.progress) {
        out.add(e);
      } else {
        last = e;
      }
    }, onDone: lines.complete, onError: (_) {}, cancelOnError: false);

    final code = await proc.exitCode;
    // A child the helper left behind may hold stdout open: read what is
    // already there, then stop.
    await lines.future.timeout(const Duration(seconds: 1), onTimeout: () {});
    // Stop reading only a stdout still open; cancelling one that is done
    // can wait on the transformers for nothing.
    if (!lines.isCompleted) unawaited(sub.cancel());
    deadline.cancel();
    _killTimer?.cancel();
    _process = null;

    out.add(_outcome(last, code));
    await out.close();
  }

  KeyRefreshEvent _outcome(KeyRefreshEvent? last, int exitCode) {
    if (_timedOut) {
      return const KeyRefreshEvent.error('timeout', _timeoutMessage);
    }
    if (_cancelled) {
      final msg = last?.kind == KeyRefreshKind.error && last!.message.isNotEmpty
          ? last.message
          : _cancelledMessage;
      return KeyRefreshEvent.error('cancelled', msg);
    }
    if (last != null && last.kind == KeyRefreshKind.done && exitCode == 0) {
      return last;
    }
    if (last != null && last.kind == KeyRefreshKind.error) {
      return last.message.isEmpty
          ? KeyRefreshEvent.error(last.code, _failedMessage)
          : last;
    }
    return const KeyRefreshEvent.error('failed', _failedMessage);
  }

  /// Stops the helper (取消): SIGTERM, so it can clean up.
  void cancel() {
    if (_cancelled) return;
    _cancelled = true;
    _terminate();
  }

  void _terminate() {
    final proc = _process;
    if (proc == null) return;
    proc.kill(ProcessSignal.sigterm);
    _killTimer?.cancel();
    _killTimer = Timer(killGrace, () => proc.kill(ProcessSignal.sigkill));
  }
}

enum KeyRefreshPhase {
  idle,
  checking,
  running,
  syncing,
  restored,
  syncPending,
  failed,
  cancelled,
}

/// The 重新获取密钥 button's flow: check WeChat runs, run the helper and
/// show its progress, then ask the node to sync and wait for the keys to be
/// ok again.
class WechatKeyRefreshFlow extends ChangeNotifier {
  WechatKeyRefreshFlow({
    required this.refresher,
    required this.syncNow,
    required this.status,
    this.pollEvery = const Duration(seconds: 3),
    this.syncWait = const Duration(minutes: 2),
  });

  final WechatKeyRefresher refresher;

  /// POST /wechat/sync.
  final Future<Map<String, dynamic>> Function() syncNow;

  /// GET /wechat/status.
  final Future<Map<String, dynamic>> Function() status;
  final Duration pollEvery;

  /// How long to wait for keys.state ok after the helper is done.
  final Duration syncWait;

  KeyRefreshPhase _phase = KeyRefreshPhase.idle;
  String _message = '';
  bool _disposed = false;

  KeyRefreshPhase get phase => _phase;
  String get message => _message;

  /// Still working: the dialog shows a spinner.
  bool get busy =>
      _phase == KeyRefreshPhase.checking ||
      _phase == KeyRefreshPhase.running ||
      _phase == KeyRefreshPhase.syncing;

  /// 取消 is offered while the helper may run.
  bool get canCancel =>
      _phase == KeyRefreshPhase.checking || _phase == KeyRefreshPhase.running;

  void _set(KeyRefreshPhase phase, String message) {
    _phase = phase;
    _message = message;
    if (!_disposed) notifyListeners();
  }

  Future<void> run() async {
    _set(KeyRefreshPhase.checking, '正在检查微信…');
    if (!await refresher.wechatRunning()) {
      _set(KeyRefreshPhase.failed, '请先打开并登录微信');
      return;
    }
    if (_phase == KeyRefreshPhase.cancelled) return;
    _set(KeyRefreshPhase.running, '正在获取密钥…');
    KeyRefreshEvent? outcome;
    await for (final e in refresher.refresh()) {
      if (e.kind == KeyRefreshKind.progress) {
        if (e.message.isNotEmpty) _set(KeyRefreshPhase.running, e.message);
      } else {
        outcome = e;
      }
    }
    if (outcome == null || outcome.kind == KeyRefreshKind.error) {
      final code = outcome?.code ?? 'failed';
      _set(
          code == 'cancelled'
              ? KeyRefreshPhase.cancelled
              : KeyRefreshPhase.failed,
          outcome?.message ?? _failedMessage);
      return;
    }
    await _resync();
  }

  Future<void> _resync() async {
    _set(KeyRefreshPhase.syncing, '已获取密钥，正在同步…');
    bool isOk(Map<String, dynamic> s) =>
        WechatKeysInfo.fromStatus(s)?.state == 'ok';
    // The node's own pass may answer first; status polls cover a pass that
    // takes longer than the request.
    final synced = syncNow().then(isOk, onError: (_) => false);
    final clock = Stopwatch()..start();
    var ok = await _okWithin(synced, pollEvery);
    while (!ok && clock.elapsed < syncWait && !_disposed) {
      try {
        ok = isOk(await status());
      } catch (_) {
        // The node busy syncing: ask again.
      }
      if (!ok) ok = await _okWithin(synced, pollEvery);
    }
    if (ok) {
      _set(KeyRefreshPhase.restored, '微信备份已恢复');
    } else {
      _set(KeyRefreshPhase.syncPending, '已获取密钥，聊天记录还在同步，稍后会自动恢复');
    }
  }

  /// True as soon as [synced] says ok, else false after [wait].
  static Future<bool> _okWithin(Future<bool> synced, Duration wait) {
    final done = Completer<bool>();
    final timer = Timer(wait, () {
      if (!done.isCompleted) done.complete(false);
    });
    synced.then((ok) {
      if (ok && !done.isCompleted) {
        timer.cancel();
        done.complete(true);
      }
    });
    return done.future;
  }

  /// 取消: stops WeChat check or the helper; no effect once syncing.
  void cancel() {
    if (_phase == KeyRefreshPhase.checking) {
      _set(KeyRefreshPhase.cancelled, _cancelledMessage);
    }
    refresher.cancel();
  }

  @override
  void dispose() {
    _disposed = true;
    refresher.cancel();
    super.dispose();
  }
}
