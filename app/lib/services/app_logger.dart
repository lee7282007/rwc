import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:path_provider/path_provider.dart';

/// Persistent in-app runtime log.
///
/// TestFlight builds have no console, so backup progress and errors are
/// appended to a file under the app's support directory. The log survives
/// restarts (and crashes — the tail shows what happened right before), keeps
/// one rotation of history, and can be dumped as copyable text.
class AppLogger {
  AppLogger();

  static final AppLogger instance = AppLogger();

  static const int _maxMemoryEntries = 2000;

  /// Bumped on every log; the UI listens to refresh.
  final ValueNotifier<int> revision = ValueNotifier<int>(0);

  final List<String> _entries = [];
  Directory? _dir;
  int _maxFileBytes = 1024 * 1024;
  int _fileBytes = 0;
  Future<void> _writeQueue = Future.value();

  List<String> get entries => List.unmodifiable(_entries);

  File get _file => File('${_dir!.path}/app-log.txt');
  File get _prevFile => File('${_dir!.path}/app-log.1.txt');

  Future<void> init({Directory? directory, int? maxFileBytes}) async {
    _dir = directory ?? await getApplicationSupportDirectory();
    if (maxFileBytes != null) _maxFileBytes = maxFileBytes;

    _entries.clear();
    _fileBytes = 0;
    try {
      if (await _file.exists()) {
        final lines = await _file.readAsLines();
        _fileBytes = await _file.length();
        _entries.addAll(
          lines.length > _maxMemoryEntries
              ? lines.sublist(lines.length - _maxMemoryEntries)
              : lines,
        );
      }
    } catch (_) {
      // A corrupt log must never break app startup.
    }
    revision.value++;
  }

  /// Route uncaught Flutter/platform errors into the log so a crash leaves a
  /// trace that survives the restart.
  void installErrorHooks() {
    final previousFlutterHandler = FlutterError.onError;
    FlutterError.onError = (details) {
      log('crash', 'FlutterError: ${details.exceptionAsString()}');
      previousFlutterHandler?.call(details);
    };
    final previousPlatformHandler = PlatformDispatcher.instance.onError;
    PlatformDispatcher.instance.onError = (error, stack) {
      log('crash', 'Uncaught: $error\n$stack');
      return previousPlatformHandler?.call(error, stack) ?? false;
    };
  }

  void log(String tag, String message) {
    if (_dir == null) {
      debugPrint('[$tag] $message');
      return;
    }
    final now = DateTime.now();
    String two(int v) => v.toString().padLeft(2, '0');
    final ts = '${now.year}-${two(now.month)}-${two(now.day)} '
        '${two(now.hour)}:${two(now.minute)}:${two(now.second)}';
    final line = '$ts [$tag] $message';

    _entries.add(line);
    if (_entries.length > _maxMemoryEntries) {
      _entries.removeRange(0, _entries.length - _maxMemoryEntries);
    }
    revision.value++;

    _writeQueue = _writeQueue.then((_) => _append(line)).catchError((_) {});
  }

  Future<void> _append(String line) async {
    final bytes = '$line\n';
    if (_fileBytes + bytes.length > _maxFileBytes) {
      if (await _prevFile.exists()) await _prevFile.delete();
      if (await _file.exists()) await _file.rename(_prevFile.path);
      _fileBytes = 0;
    }
    await _file.writeAsString(bytes, mode: FileMode.append, flush: true);
    _fileBytes += bytes.length;
  }

  /// Wait until every queued line has hit the disk.
  Future<void> flush() => _writeQueue;

  /// Full copyable text: rotated history plus the current file.
  Future<String> dump() async {
    await flush();
    final buffer = StringBuffer();
    for (final f in [_prevFile, _file]) {
      try {
        if (await f.exists()) buffer.write(await f.readAsString());
      } catch (_) {}
    }
    return buffer.toString();
  }

  Future<void> clear() async {
    await flush();
    _entries.clear();
    _fileBytes = 0;
    for (final f in [_prevFile, _file]) {
      try {
        if (await f.exists()) await f.delete();
      } catch (_) {}
    }
    revision.value++;
  }
}

/// Shorthand used across services.
void appLog(String tag, String message) => AppLogger.instance.log(tag, message);
