import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:ui' show AppExitResponse;

import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/server_manager.dart';

/// What a fake node does when asked to stop.
enum OnTerm { exit, exitLater, ignore }

class FakeProcess implements Process {
  FakeProcess(this.pid, {this.onTerm = OnTerm.exit});

  final OnTerm onTerm;
  final signals = <ProcessSignal>[];
  final _exit = Completer<int>();
  final _out = StreamController<List<int>>();
  final _err = StreamController<List<int>>();

  @override
  final int pid;
  @override
  Stream<List<int>> get stdout => _out.stream;
  @override
  Stream<List<int>> get stderr => _err.stream;
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  Future<int> get exitCode => _exit.future;

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    signals.add(signal);
    if (signal == ProcessSignal.sigkill) {
      if (!_exit.isCompleted) _exit.complete(-9);
    } else if (onTerm == OnTerm.exit) {
      if (!_exit.isCompleted) _exit.complete(-15);
    } else if (onTerm == OnTerm.exitLater) {
      // A node that takes a while to shut down cleanly.
      Timer(const Duration(milliseconds: 1500), () {
        if (!_exit.isCompleted) _exit.complete(0);
      });
    }
    return true;
  }

  void crash(int code) => _exit.complete(code);

  void emitStdout(String line) => _out.add(utf8.encode('$line\n'));
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late File binary;
  late List<FakeProcess> started;
  late List<Map<String, String>?> environments;
  late List<List<String>> arguments;

  ServerManager manager({
    OnTerm onTerm = OnTerm.exit,
    Duration stopGrace = const Duration(seconds: 5),
  }) =>
      ServerManager(
        binaryPath: binary.path,
        waitForReady: () async {},
        restartDelay: (_) => const Duration(milliseconds: 10),
        stopGrace: stopGrace,
        startProcess: (exe, args, {workingDirectory, environment}) async {
          environments.add(environment);
          arguments.add(args);
          final p = FakeProcess(1000 + started.length, onTerm: onTerm);
          started.add(p);
          return p;
        },
      );

  setUp(() {
    final dir = Directory.systemTemp.createTempSync('server_manager_test');
    binary = File('${dir.path}/rwc-server')..writeAsStringSync('');
    started = [];
    environments = [];
    arguments = [];
  });

  test('restart delays back off and then level out', () {
    expect(serverRestartDelay(0), const Duration(seconds: 2));
    expect(serverRestartDelay(1), const Duration(seconds: 5));
    expect(serverRestartDelay(4), const Duration(seconds: 60));
    expect(serverRestartDelay(40), const Duration(seconds: 60));
  });

  // The fix itself: a node that dies on its own comes back without anyone
  // having to notice and reopen the app.
  test('relaunches a node that exits unexpectedly', () async {
    final m = manager();
    await m.start();
    expect(started, hasLength(1));

    started.first.crash(2);
    await Future<void>.delayed(const Duration(milliseconds: 100));

    expect(started, hasLength(2));
    expect(m.isRunning, isTrue);
    m.dispose();
  });

  // The node's own log lines carry a timestamp, and reading a port out of them
  // once aimed the whole desktop UI at a port nothing was serving.
  test('log output never changes the port the app talks to', () async {
    final m = manager();
    await m.start();
    final url = m.serverUrl;

    started.first
        .emitStdout('2026/09/17 04:14:33.769532 Listening on 0.0.0.0:18081');
    started.first.emitStdout(
        '2026/09/17 04:14:33.770000 Open http://localhost:18081 in your browser');
    await Future<void>.delayed(const Duration(milliseconds: 50));

    expect(m.serverUrl, url);
    expect(m.serverUrl, contains(':1808'));
    m.dispose();
  });

  group('keeping the node off the system proxy', () {
    test('covers the registry, the relay and loopback', () {
      final v =
          noProxyFor(['203.0.113.10', 'registry.example.com', '203.0.113.10']);

      expect(
          v.split(','),
          containsAll(<String>[
            '127.0.0.1',
            'localhost',
            '::1',
            '203.0.113.10',
            'registry.example.com'
          ]));
      expect(',$v,'.split('203.0.113.10').length - 1, 1,
          reason: 'no duplicate entries');
    });

    test('keeps whatever the environment already exempted', () {
      final v =
          noProxyFor(['registry.example.com'], existing: '.local,10.0.0.0/8');

      expect(
          v.split(','),
          containsAll(
              <String>['.local', '10.0.0.0/8', 'registry.example.com']));
    });

    test('takes the host out of a registry URL', () {
      expect(hostOf('http://203.0.113.10:18080'), '203.0.113.10');
      expect(hostOf('registry.example.com'), 'registry.example.com');
      expect(hostOf(''), '');
    });

    // The whole point: the spawned node must not inherit the proxy for its own
    // services, whatever the environment it was launched from carries.
    test('the node is started with those exemptions', () async {
      final m = manager();
      await m.start();

      final noProxy = environments.single!['NO_PROXY']!.split(',');
      expect(
          noProxy, containsAll(<String>['127.0.0.1', 'registry.example.com']));
      expect(
          environments.single!['no_proxy'], environments.single!['NO_PROXY']);
      m.dispose();
    });
  });

  test('does not relaunch a node that was stopped on purpose', () async {
    final m = manager();
    await m.start();
    await m.stop();
    await Future<void>.delayed(const Duration(milliseconds: 100));

    expect(started, hasLength(1));
    expect(m.isRunning, isFalse);
  });

  // The desktop UI keeps the secret it was given at startup. A relaunched node
  // with a new one would stop recognising the app it runs under.
  test('a relaunched node keeps the same local secret', () async {
    final m = manager();
    await m.start();
    started.first.crash(1);
    await Future<void>.delayed(const Duration(milliseconds: 100));

    expect(environments, hasLength(2));
    expect(environments[1]!['RWC_LOCAL_TOKEN'],
        environments[0]!['RWC_LOCAL_TOKEN']);
    expect(m.localToken, environments[0]!['RWC_LOCAL_TOKEN']);
    m.dispose();
  });

  test('keeps relaunching through repeated crashes', () async {
    final m = manager();
    await m.start();
    for (var i = 0; i < 3; i++) {
      started.last.crash(1);
      await Future<void>.delayed(const Duration(milliseconds: 100));
    }

    expect(started, hasLength(4));
    m.dispose();
  });

  group('the node stops with the app', () {
    // An app that is killed or crashes can't stop its node; the node watches
    // the app's pid and stops by itself.
    test('the node is told which app it stops with', () async {
      final m = manager();
      await m.start();

      final args = arguments.single;
      expect(args, contains('--no-browser'));
      final i = args.indexOf('--parent-pid');
      expect(i, isNot(-1));
      expect(args[i + 1], '$pid');
      m.dispose();
    });

    // Quitting the app used to leave the node running on its own for
    // minutes, holding the backup port.
    test('quitting the app stops the node before the app exits', () async {
      final m = manager();
      await m.start();
      m.stopWhenAppExits();

      final response = await WidgetsBinding.instance.handleRequestAppExit();

      expect(response, AppExitResponse.exit);
      expect(started.single.signals, [ProcessSignal.sigterm]);
      expect(m.isRunning, isFalse);
      await Future<void>.delayed(const Duration(milliseconds: 100));
      expect(started, hasLength(1), reason: 'not relaunched');
      m.dispose();
    });

    test('a node that is still shutting down cleanly is waited for', () async {
      final m = manager(onTerm: OnTerm.exitLater);
      await m.start();
      final watch = Stopwatch()..start();

      await m.stop();

      expect(watch.elapsed, greaterThanOrEqualTo(const Duration(seconds: 1)));
      expect(started.single.signals, [ProcessSignal.sigterm],
          reason: 'not killed while it was shutting down within the grace');
      expect(m.isRunning, isFalse);
    });

    test('a node that does not stop is killed after the grace', () async {
      final m = manager(
          onTerm: OnTerm.ignore, stopGrace: const Duration(milliseconds: 100));
      await m.start();

      await m.stop();

      expect(started.single.signals,
          [ProcessSignal.sigterm, ProcessSignal.sigkill]);
      expect(m.isRunning, isFalse);
      expect(await started.single.exitCode, -9);
    });

    test('a disposed manager no longer answers the exit request', () async {
      final m = manager();
      await m.start();
      m.stopWhenAppExits();
      m.dispose();
      await Future<void>.delayed(const Duration(milliseconds: 10));
      final signalsAfterDispose = started.single.signals.length;

      await WidgetsBinding.instance.handleRequestAppExit();

      expect(started.single.signals, hasLength(signalsAfterDispose));
    });
  });
}
