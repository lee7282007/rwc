import 'dart:async';
import 'dart:convert';
import 'dart:math';
import 'dart:io';
import 'dart:ui' show AppExitResponse;

import 'package:flutter/foundation.dart';
import 'package:flutter/widgets.dart' show AppLifecycleListener;
import 'package:path/path.dart' as p;

import '../services/app_logger.dart';

/// Starts a process; injectable so tests can stand in for the real node.
typedef ProcessStarter = Future<Process> Function(
  String executable,
  List<String> arguments, {
  String? workingDirectory,
  Map<String, String>? environment,
});

/// Builds the NO_PROXY value the node should run with.
///
/// This Mac runs a system proxy, and a node launched from an environment that
/// carries HTTP_PROXY sends its registry traffic through it — which showed up
/// in the node's log as a run of "registry error 502" from the proxy, with
/// heartbeats stopping for a minute at a time. The node's own services are
/// reached directly; whatever else the proxy is for is none of its business.
String noProxyFor(Iterable<String> hosts, {String? existing}) {
  final entries = <String>[
    'localhost',
    '127.0.0.1',
    '::1',
    ...hosts.map((h) => h.trim()).where((h) => h.isNotEmpty),
  ];
  if (existing != null) {
    entries.addAll(existing.split(',').map((e) => e.trim()));
  }
  final seen = <String>{};
  return entries.where((e) => e.isNotEmpty && seen.add(e)).join(',');
}

/// The host part of a URL, or the value itself when it isn't one.
String hostOf(String urlOrHost) {
  final parsed = Uri.tryParse(urlOrHost);
  if (parsed != null && parsed.host.isNotEmpty) return parsed.host;
  return urlOrHost.split(':').first;
}

/// How long to wait before relaunching a node that exited on its own.
///
/// Quick at first, because most exits are one-offs, then backing off so a node
/// that dies on startup doesn't spin.
Duration serverRestartDelay(int consecutiveCrashes) {
  const steps = [2, 5, 15, 30, 60];
  return Duration(
      seconds: steps[consecutiveCrashes.clamp(0, steps.length - 1)]);
}

/// Manages the Go server as a child process on desktop platforms.
class ServerManager extends ChangeNotifier {
  ServerManager({
    ProcessStarter? startProcess,
    String? binaryPath,
    Future<void> Function()? waitForReady,
    Duration Function(int consecutiveCrashes)? restartDelay,
    Duration stopGrace = const Duration(seconds: 5),
  })  : _startProcess = startProcess ?? Process.start,
        _binaryOverride = binaryPath,
        _waitForReadyOverride = waitForReady,
        _restartDelay = restartDelay ?? serverRestartDelay,
        _stopGrace = stopGrace;

  final ProcessStarter _startProcess;
  final String? _binaryOverride;
  final Future<void> Function()? _waitForReadyOverride;
  final Duration Function(int) _restartDelay;

  /// How long a node asked to stop gets to shut down cleanly before it is
  /// killed.
  final Duration _stopGrace;

  /// Set by [stop]; distinguishes a deliberate stop from the node dying.
  bool _stopRequested = false;
  bool _disposed = false;

  /// The node's exit is reported asynchronously and can land after the app has
  /// already disposed this manager on quit.
  void _notify() {
    if (!_disposed) notifyListeners();
  }

  int _consecutiveCrashes = 0;
  Timer? _restartTimer;

  /// A node that stayed up this long before exiting counts as a fresh failure,
  /// not the latest in a crash loop.
  static const _stableUptime = Duration(minutes: 5);

  /// Secret handed to the spawned node so it can tell this app apart from
  /// relayed or P2P traffic. Regenerated on every launch.
  String? _localToken;
  String? get localToken => _localToken;

  static String _newLocalToken() {
    final rnd = Random.secure();
    return List.generate(32, (_) => rnd.nextInt(256))
        .map((b) => b.toRadixString(16).padLeft(2, '0'))
        .join();
  }

  Process? _process;
  bool _running = false;
  final List<String> _logs = [];
  static const int maxLogs = 500;

  bool get isRunning => _running;
  List<String> get logs => List.unmodifiable(_logs);
  String get serverUrl => 'http://127.0.0.1:$_port';
  static const int _defaultPort = 18081;
  static const int _portSearchSize = 40;
  int _port = _defaultPort;

  /// Resolve the path to the Go server binary.
  String get _binaryPath {
    if (_binaryOverride != null) return _binaryOverride;
    final exeDir = p.dirname(Platform.resolvedExecutable);
    if (Platform.isWindows) {
      return p.join(exeDir, 'rwc-server.exe');
    } else {
      return p.join(exeDir, 'rwc-server');
    }
  }

  /// Start the Go server subprocess.
  Future<void> start() async {
    if (_running) return;
    _stopRequested = false;
    _restartTimer?.cancel();

    _port = _defaultPort;
    if (Platform.environment['RWC_ALLOW_EXTERNAL_SERVER_REUSE'] == '1' &&
        await _isServerAlreadyRunning()) {
      _addLog('[ServerManager] Server already running on 127.0.0.1:$_port');
      _running = true;
      _notify();
      _startExternalHealthCheck();
      return;
    }

    try {
      _port = await _findAvailablePort();
    } catch (e) {
      _addLog('[ServerManager] Failed to reserve internal port: $e');
      _running = false;
      _notify();
      return;
    }

    final binary = _binaryPath;
    if (!File(binary).existsSync()) {
      _addLog('[ServerManager] Binary not found: $binary');
      _addLog(
          '[ServerManager] Running in dev mode — assuming server is managed externally');
      _running = true;
      _notify();
      return;
    }

    _addLog('[ServerManager] Starting server: $binary');
    try {
      final environment = Map<String, String>.from(Platform.environment);
      environment['RWC_PORT'] = _port.toString();
      environment['RWC_FRONTEND_ACTIVE'] = '1';
      environment.putIfAbsent(
          'REGISTRY_URL', () => 'https://registry.example.com');
      environment.putIfAbsent(
          'RWC_REMOTE_BACKUP_PUBLIC_ADDRESS', () => 'registry.example.com');
      environment.putIfAbsent('RWC_REMOTE_BACKUP_PUBLIC_PORT', () => '443');
      environment.putIfAbsent(
          'RWC_REMOTE_BACKUP_SSH_HOST', () => 'registry.example.com');
      // Keep the node's own traffic off the system proxy.
      final noProxy = noProxyFor(
        [
          hostOf(environment['REGISTRY_URL'] ?? ''),
          environment['RWC_REMOTE_BACKUP_PUBLIC_ADDRESS'] ?? '',
          environment['RWC_REMOTE_BACKUP_SSH_HOST'] ?? '',
        ],
        existing: environment['NO_PROXY'] ?? environment['no_proxy'],
      );
      environment['NO_PROXY'] = noProxy;
      environment['no_proxy'] = noProxy;

      // Secret shared only with the node we spawn, so the desktop app can be
      // recognised as local. The source address can't serve that purpose: the
      // reverse tunnel and the P2P bridge both deliver remote requests from
      // 127.0.0.1.
      // Kept for the whole app session: the desktop UI holds on to it, so a
      // node relaunched after a crash must accept the same secret.
      _localToken ??= _newLocalToken();
      environment['RWC_LOCAL_TOKEN'] = _localToken!;
      // The node watches this app's pid and stops by itself once the app is
      // gone, for when the app is killed or crashes and can't stop it.
      final process = await _startProcess(
          binary, ['--no-browser', '--parent-pid', '$pid'],
          workingDirectory: p.dirname(binary), environment: environment);
      _process = process;
      final startedAt = DateTime.now();
      _running = true;
      _record('Server started (pid ${process.pid})');
      _notify();

      process.stdout
          .transform(utf8.decoder)
          .transform(const LineSplitter())
          .listen((line) {
        _addLog(line);
        // The port is not read back from the log. We chose it, handed it over
        // as RWC_PORT, and the node binds exactly that — while the old
        // regex took the first ":digits" in the line, which is part of the
        // timestamp, and pointed the whole desktop UI at a port nothing serves.
        if (line.contains('Listening on') && !line.contains(':$_port')) {
          _record(
              'Node reports a different port than requested ($_port): $line');
        }
      });

      process.stderr
          .transform(utf8.decoder)
          .transform(const LineSplitter())
          .listen((line) {
        _addLog('[ERR] $line');
      });

      process.exitCode.then((code) => _onExit(process, code, startedAt));

      // Wait for server to be ready
      await (_waitForReadyOverride ?? _waitForReady)();
    } catch (e) {
      _record('Failed to start server: $e');
      _running = false;
      _notify();
      _scheduleRestart('failed to start');
    }
  }

  void _onExit(Process process, int code, DateTime startedAt) {
    // A process we already replaced or deliberately stopped.
    if (!identical(_process, process)) return;
    _process = null;
    _running = false;
    _notify();

    final uptime = DateTime.now().difference(startedAt);
    if (_stopRequested) {
      _record('Server stopped (code $code)');
      return;
    }
    if (uptime >= _stableUptime) _consecutiveCrashes = 0;
    _scheduleRestart('exited with code $code after ${_describe(uptime)}');
  }

  /// Nothing else brings the node back: until this existed, a node that died
  /// stayed down until someone noticed and reopened the app.
  void _scheduleRestart(String reason) {
    if (_stopRequested) return;
    final delay = _restartDelay(_consecutiveCrashes++);
    _record('Server $reason; restarting in ${_describe(delay)}');
    _restartTimer?.cancel();
    _restartTimer = Timer(delay, () {
      if (!_stopRequested) start();
    });
  }

  static String _describe(Duration d) {
    if (d.inHours > 0) return '${d.inHours}h${d.inMinutes % 60}m';
    if (d.inMinutes > 0) return '${d.inMinutes}m${d.inSeconds % 60}s';
    return '${d.inSeconds}s';
  }

  /// Lifecycle events go to the persistent app log as well as the live view,
  /// so a stop overnight can still be explained the next morning.
  void _record(String message) {
    _addLog('[ServerManager] $message');
    AppLogger.instance.log('node', message);
  }

  Future<int> _findAvailablePort() async {
    for (int port = _defaultPort;
        port < _defaultPort + _portSearchSize;
        port++) {
      ServerSocket? socket;
      try {
        socket = await ServerSocket.bind(InternetAddress.loopbackIPv4, port);
        return port;
      } catch (_) {
        continue;
      } finally {
        await socket?.close();
      }
    }
    throw StateError('No available internal RWC port');
  }

  /// Wait until the server responds to HTTP requests.
  Future<void> _waitForReady() async {
    final client = HttpClient();
    for (int i = 0; i < 30; i++) {
      try {
        final req =
            await client.getUrl(Uri.parse('$serverUrl/api/system/status'));
        final resp = await req.close();
        await resp.drain<void>();
        if (resp.statusCode == 200) {
          _addLog('[ServerManager] Server is ready');
          client.close();
          return;
        }
      } catch (_) {
        // Not ready yet
      }
      await Future.delayed(const Duration(milliseconds: 200));
    }
    _addLog('[ServerManager] Timeout waiting for server');
    client.close();
  }

  /// Stop the server process: ask it to shut down, wait until it has (up to
  /// the stop grace), and kill it if it hasn't by then.
  Future<void> stop() async {
    _stopRequested = true;
    _restartTimer?.cancel();
    final process = _process;
    if (process == null) return;
    _addLog('[ServerManager] Stopping server...');
    process.kill(ProcessSignal.sigterm);
    if (!await _exitsWithin(process, _stopGrace)) {
      _record('Server still running ${_describe(_stopGrace)} after the stop '
          'request; killing it');
      process.kill(ProcessSignal.sigkill);
      await _exitsWithin(process, const Duration(seconds: 2));
    }
    if (identical(_process, process)) _process = null;
    _running = false;
    _notify();
  }

  static Future<bool> _exitsWithin(Process process, Duration limit) =>
      process.exitCode.then((_) => true).timeout(limit, onTimeout: () => false);

  AppLifecycleListener? _exitListener;

  /// Stops the node before the app exits. Quitting used to leave it running
  /// on its own for minutes, still holding the backup port. Closing the
  /// window on macOS only hides it and leaves the node running; this is for
  /// quitting.
  void stopWhenAppExits() {
    _exitListener ??= AppLifecycleListener(onExitRequested: () async {
      _record('App is quitting; stopping the server');
      await stop();
      return AppExitResponse.exit;
    });
  }

  /// Check if a server is already responding on the port.
  Future<bool> _isServerAlreadyRunning() async {
    final client = HttpClient();
    try {
      final req =
          await client.getUrl(Uri.parse('$serverUrl/api/system/status'));
      req.headers.set('Connection', 'close');
      final resp = await req.close().timeout(const Duration(seconds: 2));
      await resp.drain<void>();
      return resp.statusCode == 200;
    } catch (_) {
      return false;
    } finally {
      client.close();
    }
  }

  Timer? _healthTimer;

  /// Periodically check that the external server is still alive.
  void _startExternalHealthCheck() {
    _healthTimer?.cancel();
    _healthTimer = Timer.periodic(const Duration(seconds: 10), (_) async {
      if (_process != null) {
        // Server was started by us, exit code listener handles status
        _healthTimer?.cancel();
        return;
      }
      if (!await _isServerAlreadyRunning()) {
        _addLog('[ServerManager] External server stopped');
        _running = false;
        _healthTimer?.cancel();
        _notify();
      }
    });
  }

  void _addLog(String line) {
    _logs.add(line);
    if (_logs.length > maxLogs) {
      _logs.removeRange(0, _logs.length - maxLogs);
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _stopRequested = true;
    _restartTimer?.cancel();
    _healthTimer?.cancel();
    _exitListener?.dispose();
    _exitListener = null;
    stop();
    super.dispose();
  }
}
