import 'dart:async';
import 'dart:io';

import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:rwc_app/desktop/wechat_key_refresh.dart';
import 'package:rwc_app/desktop/wechat_keys.dart';

/// Writes an executable shell script standing in for rwc-wxkey. The real
/// helper is never run in tests.
String fakeHelper(Directory dir, String body) {
  final f = File(p.join(dir.path, 'rwc-wxkey'))
    ..writeAsStringSync('#!/bin/sh\n$body\n');
  Process.runSync('chmod', ['755', f.path]);
  return f.path;
}

Future<ProcessResult> Function(String, List<String>) pgrep(bool running,
        {List<List<String>>? calls}) =>
    (exe, args) async {
      calls?.add([exe, ...args]);
      return ProcessResult(1, running ? 0 : 1, '', '');
    };

/// A helper process that says one progress line, then works until killed,
/// when it reports cancelled and exits.
class _FakeHelper implements Process {
  _FakeHelper() {
    scheduleMicrotask(
        () => _say('{"event":"progress","step":"read","message":"正在读取微信…"}'));
  }

  final _exit = Completer<int>();
  final _out = StreamController<List<int>>();
  final signals = <ProcessSignal>[];

  void _say(String line) => _out.add(utf8.encode('$line\n'));

  @override
  int get pid => 1;
  @override
  Stream<List<int>> get stdout => _out.stream;
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  Future<int> get exitCode => _exit.future;

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    signals.add(signal);
    if (_exit.isCompleted) return false;
    _say('{"event":"error","code":"cancelled","message":"已取消"}');
    _out.close();
    _exit.complete(4);
    return true;
  }
}

void main() {
  // The settings page runs the refresh in the widget test zone: once the
  // helper is gone, nothing may wait on a timer.
  testWidgets('cancel ends the refresh under fake time', (t) async {
    final proc = _FakeHelper();
    final r =
        WechatKeyRefresher(helper: 'h', startProcess: (_, __) async => proc);
    final events = <KeyRefreshEvent>[];
    r.refresh().listen(events.add);
    await t.pump(const Duration(milliseconds: 100));
    expect(events.single.kind, KeyRefreshKind.progress);
    r.cancel();
    await t.pump(const Duration(milliseconds: 100));
    expect(proc.signals, [ProcessSignal.sigterm]);
    expect(events.last.code, 'cancelled');
  });

  group('WechatKeysInfo', () {
    test('reads keys from the node status', () {
      final k = WechatKeysInfo.fromStatus({
        'keys': {'state': 'bad', 'since': 1792300000, 'dbs_failing': 3},
      })!;
      expect(k.state, 'bad');
      expect(k.dbsFailing, 3);
      expect(k.since, DateTime.fromMillisecondsSinceEpoch(1792300000 * 1000));
      expect(k.needsRefresh, isTrue);
    });

    test('ok, absent or a node that does not say: no refresh', () {
      expect(
          WechatKeysInfo.fromStatus({
            'keys': {'state': 'ok', 'since': 1, 'dbs_failing': 0}
          })!
              .needsRefresh,
          isFalse);
      expect(WechatKeysInfo.fromStatus({'enabled': true}), isNull);
      expect(WechatKeysInfo.fromStatus(null), isNull);
      expect(WechatKeysInfo.fromStatus({'keys': 'bad'}), isNull);
    });

    test('missing needs a refresh too', () {
      expect(
          WechatKeysInfo.fromStatus({
            'keys': {'state': 'missing', 'since': 1, 'dbs_failing': 1}
          })!
              .needsRefresh,
          isTrue);
    });
  });

  group('WechatKeyRefresher', () {
    late Directory dir;
    setUp(() => dir = Directory.systemTemp.createTempSync('pb_wxkey'));
    tearDown(() => dir.deleteSync(recursive: true));

    test('checks WeChat with pgrep -x WeChat', () async {
      final calls = <List<String>>[];
      final r = WechatKeyRefresher(
          helper: '/nowhere', runProcess: pgrep(true, calls: calls));
      expect(await r.wechatRunning(), isTrue);
      expect(calls.single, ['pgrep', '-x', 'WeChat']);
      expect(
          await WechatKeyRefresher(helper: '/nowhere', runProcess: pgrep(false))
              .wechatRunning(),
          isFalse);
    });

    test('a pgrep that cannot run does not block the refresh', () async {
      final r = WechatKeyRefresher(
          helper: '/nowhere',
          runProcess: (_, __) async =>
              throw const ProcessException('pgrep', []));
      expect(await r.wechatRunning(), isTrue);
    });

    test('runs refresh --json and passes progress and done through', () async {
      final helper = fakeHelper(dir, r'''
[ "$1 $2" = "refresh --json" ] || { echo "bad args: $*" >&2; exit 9; }
echo '{"event":"progress","step":"read","message":"正在读取微信…"}'
echo 'not json, a developer note'
echo '{"event":"progress","step":"keys","message":"已获取 12 个数据库的密钥"}'
echo '{"event":"done","ok":true,"dbs":12}'
''');
      final events =
          await WechatKeyRefresher(helper: helper).refresh().toList();
      expect(events.map((e) => e.kind), [
        KeyRefreshKind.progress,
        KeyRefreshKind.progress,
        KeyRefreshKind.done,
      ]);
      expect(events[0].message, '正在读取微信…');
      expect(events[1].message, '已获取 12 个数据库的密钥');
      expect(events[2].dbs, 12);
    });

    test('an error event carries the helper message', () async {
      final helper = fakeHelper(dir, r'''
echo '{"event":"error","code":"not_logged_in","message":"请先登录微信，再点重新获取密钥"}'
exit 3
''');
      final events =
          await WechatKeyRefresher(helper: helper).refresh().toList();
      expect(events.last.kind, KeyRefreshKind.error);
      expect(events.last.code, 'not_logged_in');
      expect(events.last.message, '请先登录微信，再点重新获取密钥');
    });

    test('a helper that exits without a final event failed', () async {
      final helper = fakeHelper(dir, 'echo garbage; exit 2');
      final events =
          await WechatKeyRefresher(helper: helper).refresh().toList();
      expect(events.single.kind, KeyRefreshKind.error);
      expect(events.single.code, 'failed');
      expect(events.single.message, isNotEmpty);
    });

    test('done with a non-zero exit is not trusted', () async {
      final helper = fakeHelper(dir, r'''
echo '{"event":"done","ok":true,"dbs":3}'
exit 1
''');
      final events =
          await WechatKeyRefresher(helper: helper).refresh().toList();
      expect(events.last.kind, KeyRefreshKind.error);
      expect(events.last.code, 'failed');
    });

    test('a helper that cannot start failed', () async {
      final events =
          await WechatKeyRefresher(helper: p.join(dir.path, 'missing'))
              .refresh()
              .toList();
      expect(events.single.kind, KeyRefreshKind.error);
      expect(events.single.code, 'failed');
    });

    test('取消 sends SIGTERM and the helper reports cancelled', () async {
      final helper = fakeHelper(dir, r'''
trap 'echo "{\"event\":\"error\",\"code\":\"cancelled\",\"message\":\"已取消\"}"; exit 4' TERM
echo '{"event":"progress","step":"wait","message":"正在等待微信…"}'
while true; do sleep 0.1; done
''');
      final r = WechatKeyRefresher(helper: helper);
      final events = <KeyRefreshEvent>[];
      final done = Completer<void>();
      r.refresh().listen((e) {
        events.add(e);
        if (e.kind == KeyRefreshKind.progress) r.cancel();
      }, onDone: done.complete);
      await done.future.timeout(const Duration(seconds: 10));
      expect(events.last.kind, KeyRefreshKind.error);
      expect(events.last.code, 'cancelled');
    });

    test('a helper that ignores SIGTERM still ends as cancelled', () async {
      final helper = fakeHelper(dir, r'''
trap '' TERM
echo '{"event":"progress","step":"wait","message":"正在等待微信…"}'
while true; do sleep 0.1; done
''');
      final r = WechatKeyRefresher(
          helper: helper, killGrace: const Duration(milliseconds: 300));
      final events = <KeyRefreshEvent>[];
      final done = Completer<void>();
      r.refresh().listen((e) {
        events.add(e);
        if (e.kind == KeyRefreshKind.progress) r.cancel();
      }, onDone: done.complete);
      await done.future.timeout(const Duration(seconds: 10));
      expect(events.last.code, 'cancelled');
    });

    test('gives up after the timeout', () async {
      final helper = fakeHelper(dir, r'''
echo '{"event":"progress","step":"wait","message":"正在等待微信…"}'
while true; do sleep 0.1; done
''');
      final events = await WechatKeyRefresher(
              helper: helper, timeout: const Duration(milliseconds: 500))
          .refresh()
          .toList()
          .timeout(const Duration(seconds: 10));
      expect(events.last.kind, KeyRefreshKind.error);
      expect(events.last.code, 'timeout');
      expect(events.last.message, contains('超时'));
    });
  });

  group('WechatKeyRefreshFlow', () {
    late Directory dir;
    setUp(() => dir = Directory.systemTemp.createTempSync('pb_wxkey'));
    tearDown(() => dir.deleteSync(recursive: true));

    WechatKeyRefreshFlow flow(
      String helper, {
      bool running = true,
      required Future<Map<String, dynamic>> Function() syncNow,
      required Future<Map<String, dynamic>> Function() status,
      Duration syncWait = const Duration(seconds: 2),
    }) =>
        WechatKeyRefreshFlow(
          refresher:
              WechatKeyRefresher(helper: helper, runProcess: pgrep(running)),
          syncNow: syncNow,
          status: status,
          pollEvery: const Duration(milliseconds: 20),
          syncWait: syncWait,
        );

    Map<String, dynamic> keys(String state) => {
          'keys': {'state': state, 'since': 1, 'dbs_failing': 0}
        };

    test('WeChat not running: says so and never starts the helper', () async {
      final marker = File(p.join(dir.path, 'ran'));
      final helper = fakeHelper(dir, 'touch "${marker.path}"');
      final f = flow(helper,
          running: false,
          syncNow: () async => throw StateError('no sync'),
          status: () async => throw StateError('no status'));
      await f.run();
      expect(f.phase, KeyRefreshPhase.failed);
      expect(f.message, '请先打开并登录微信');
      expect(marker.existsSync(), isFalse);
    });

    test('done → POST /wechat/sync → keys ok → 微信备份已恢复', () async {
      final helper = fakeHelper(dir, r'''
echo '{"event":"progress","step":"read","message":"正在读取微信…"}'
echo '{"event":"done","ok":true,"dbs":3}'
''');
      var synced = 0;
      var polls = 0;
      final messages = <String>[];
      final f = flow(helper,
          syncNow: () async {
            synced++;
            return keys('bad'); // the pass is still behind
          },
          status: () async => keys(++polls >= 3 ? 'ok' : 'bad'));
      f.addListener(() => messages.add(f.message));
      await f.run();
      expect(synced, 1);
      expect(f.phase, KeyRefreshPhase.restored);
      expect(f.message, '微信备份已恢复');
      expect(messages, containsAllInOrder(['正在读取微信…', '已获取密钥，正在同步…']));
    });

    test('the sync answer itself can say ok', () async {
      final helper =
          fakeHelper(dir, r'''echo '{"event":"done","ok":true,"dbs":3}' ''');
      final f = flow(helper,
          syncNow: () async => keys('ok'), status: () async => keys('bad'));
      await f.run();
      expect(f.phase, KeyRefreshPhase.restored);
    });

    test('keys still not ok after the wait: says sync is still going',
        () async {
      final helper =
          fakeHelper(dir, r'''echo '{"event":"done","ok":true,"dbs":3}' ''');
      final f = flow(helper,
          syncNow: () async => keys('bad'),
          status: () async => keys('bad'),
          syncWait: const Duration(milliseconds: 200));
      await f.run();
      expect(f.phase, KeyRefreshPhase.syncPending);
      expect(f.message, isNot('微信备份已恢复'));
    });

    test('a helper error shows its message', () async {
      final helper = fakeHelper(dir, r'''
echo '{"event":"error","code":"permission_denied","message":"请在弹出的系统窗口里点允许，然后再试一次"}'
exit 5
''');
      var synced = false;
      final f = flow(helper,
          syncNow: () async {
            synced = true;
            return keys('ok');
          },
          status: () async => keys('ok'));
      await f.run();
      expect(f.phase, KeyRefreshPhase.failed);
      expect(f.message, '请在弹出的系统窗口里点允许，然后再试一次');
      expect(synced, isFalse);
    });

    test('cancel while the helper runs ends cancelled', () async {
      final helper = fakeHelper(dir, r'''
trap 'echo "{\"event\":\"error\",\"code\":\"cancelled\",\"message\":\"已取消\"}"; exit 4' TERM
echo '{"event":"progress","step":"wait","message":"正在等待微信…"}'
while true; do sleep 0.1; done
''');
      late WechatKeyRefreshFlow f;
      f = flow(helper,
          syncNow: () async => keys('ok'), status: () async => keys('ok'));
      f.addListener(() {
        if (f.message == '正在等待微信…') f.cancel();
      });
      await f.run().timeout(const Duration(seconds: 10));
      expect(f.phase, KeyRefreshPhase.cancelled);
    });
  });
}
