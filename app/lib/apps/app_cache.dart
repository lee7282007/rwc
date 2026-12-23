import 'dart:async';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';

import 'app_client.dart';

final RegExp _segment = RegExp(r'^[A-Za-z0-9_\-][A-Za-z0-9_.\-]*$');
final RegExp _appId = RegExp(r'^[a-z][a-z0-9]*(\.[a-z0-9][a-z0-9-]*)+$');

/// Whether an app file path is safe to write under an app's folder: the
/// node's own rule (relative, no hidden or ".." part).
bool safeAppPath(String path) =>
    path.isNotEmpty &&
    path.length <= 200 &&
    path.split('/').every((s) => _segment.hasMatch(s));

/// The app versions on this phone: `Application Support/apps/<id>/<rev>/`,
/// each file checked against the node's sha256. A version never changes,
/// so one downloaded in full is kept until a newer one replaces it, and an
/// app opens without the node.
class AppCache {
  AppCache(this.store, {Directory? root}) : _root = root;

  final AppsStore store;
  Directory? _root;
  final Map<String, Future<Directory>> _inFlight = {};

  static const _complete = '.complete';

  Future<Directory> _rootDir() async {
    return _root ??= Directory(
        p.join((await getApplicationSupportDirectory()).path, 'apps'));
  }

  /// The folder of a version already downloaded in full, else null.
  Future<Directory?> cached(String id, int rev) async {
    if (!_appId.hasMatch(id)) return null;
    final dir = Directory(p.join((await _rootDir()).path, id, '$rev'));
    return File(p.join(dir.path, _complete)).existsSync() ? dir : null;
  }

  /// The folder of a version, downloading it first when needed.
  Future<Directory> ensure(String id, int rev) {
    final key = '$id@$rev';
    return _inFlight[key] ??= _ensure(id, rev).whenComplete(() {
      // A block, not an arrow: remove() returns this very future, and
      // whenComplete would wait on it.
      _inFlight.remove(key);
    });
  }

  Future<Directory> _ensure(String id, int rev) async {
    if (!_appId.hasMatch(id)) {
      throw const AppCallException('bad_request', '应用 id 不合法');
    }
    final have = await cached(id, rev);
    if (have != null) return have;

    final appDir = Directory(p.join((await _rootDir()).path, id));
    final dir = Directory(p.join(appDir.path, '$rev'));
    final partial = Directory(p.join(appDir.path, '$rev.partial'));
    if (partial.existsSync()) partial.deleteSync(recursive: true);
    partial.createSync(recursive: true);

    final files = await store.files(id, rev);
    for (final f in files) {
      if (!safeAppPath(f.path)) {
        throw AppCallException('bad_request', '文件路径不合法：${f.path}');
      }
      final data = await store.raw(id, rev, f.path);
      if (sha256.convert(data).toString() != f.sha256) {
        throw AppCallException('internal', '${f.path} 下载不完整，请重试');
      }
      final out = File(p.join(partial.path, f.path));
      out.parent.createSync(recursive: true);
      await out.writeAsBytes(data, flush: true);
    }
    await File(p.join(partial.path, _complete)).writeAsString('$rev');
    if (dir.existsSync()) dir.deleteSync(recursive: true);
    partial.renameSync(dir.path);
    _prune(appDir, keep: rev);
    return dir;
  }

  /// Keeps the version just downloaded and the newest one before it (for an
  /// instant rollback), and drops the rest.
  void _prune(Directory appDir, {required int keep}) {
    final revs = <int>[];
    for (final e in appDir.listSync()) {
      final n = int.tryParse(p.basename(e.path));
      if (e is Directory && n != null && n != keep) revs.add(n);
    }
    revs.sort();
    final older = revs.where((r) => r < keep).toList();
    final kept = older.isEmpty ? null : older.last;
    for (final r in revs) {
      if (r == kept) continue;
      try {
        Directory(p.join(appDir.path, '$r')).deleteSync(recursive: true);
      } catch (_) {}
    }
  }

  /// Drops every version of an app, as when it is removed.
  Future<void> forget(String id) async {
    if (!_appId.hasMatch(id)) return;
    final dir = Directory(p.join((await _rootDir()).path, id));
    if (dir.existsSync()) dir.deleteSync(recursive: true);
  }
}
