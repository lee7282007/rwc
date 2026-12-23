import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';
import 'package:photo_manager/photo_manager.dart';

import 'document_protector.dart';

/// Reads a photo's text, or returns null when it can't be read right now.
typedef TextProvider = Future<String?> Function(AssetEntity asset);

/// The platform recogniser. Only iOS implements the channel; elsewhere
/// nothing is scanned and nothing is protected.
class DocumentTextChannel {
  @visibleForTesting
  static const channel = MethodChannel('renwocun/document_scan');

  static Future<String?> recognize(AssetEntity asset) async {
    if (!Platform.isIOS || asset.type != AssetType.image) return null;
    try {
      return await channel
          .invokeMethod<String>('recognizeText', {'assetId': asset.id});
    } on MissingPluginException {
      return null;
    } catch (_) {
      return null;
    }
  }
}

/// Which local photos are personal documents, so "free up space" leaves them
/// on the phone.
///
/// Each photo is read once and the verdict kept on disk. A first pass over a
/// large library takes a while — a fraction of a second per photo — and runs
/// in the background while the app is open, newest first; after that only new
/// photos are read. A photo that can't be read yet (an iCloud-only original)
/// is left for a later pass rather than recorded as "not a document".
class DocumentIndex extends ChangeNotifier {
  DocumentIndex({required TextProvider textOf, required File store})
      : _textOf = textOf,
        _store = store;

  static Future<DocumentIndex> open() async {
    final dir = await getApplicationSupportDirectory();
    final index = DocumentIndex(
      textOf: DocumentTextChannel.recognize,
      store: File('${dir.path}/document_index.json'),
    );
    await index.load();
    return index;
  }

  final TextProvider _textOf;
  final File _store;

  /// Verdict per scanned asset id: a kind name, or "" for "not a document".
  final Map<String, String> _verdicts = {};
  bool _loaded = false;
  bool _updating = false;
  List<AssetEntity>? _latest;
  int _pending = 0;

  /// Recognition is CPU work the phone would throttle in the background, and
  /// the app is suspended there anyway; the screen pauses it when it leaves the
  /// foreground and calls [update] again on return.
  bool paused = false;

  int get scannedCount => _verdicts.length;
  int get pendingCount => _pending;
  bool get isUpdating => _updating;

  DocumentKind? kindOf(String id) => DocumentKind.fromName(_verdicts[id]);
  bool isProtected(String id) => (_verdicts[id] ?? '').isNotEmpty;

  Set<String> get protectedIds => {
        for (final e in _verdicts.entries)
          if (e.value.isNotEmpty) e.key
      };

  Future<void> load() async {
    if (_loaded) return;
    _loaded = true;
    try {
      if (!await _store.exists()) return;
      final data =
          jsonDecode(await _store.readAsString()) as Map<String, dynamic>;
      (data['verdicts'] as Map<String, dynamic>? ?? {})
          .forEach((id, v) => _verdicts[id] = v as String);
    } catch (_) {
      _verdicts.clear();
    }
  }

  /// Scans what hasn't been scanned; the newest call's list wins.
  Future<void> update(List<AssetEntity> assets) async {
    _latest = assets;
    if (_updating) return;
    _updating = true;
    try {
      await load();
      List<AssetEntity>? done;
      while (!identical(done, _latest)) {
        final current = _latest!;
        await _updateOnce(current);
        done = current;
      }
    } finally {
      _updating = false;
      _pending = 0;
      notifyListeners();
    }
  }

  Future<void> _updateOnce(List<AssetEntity> assets) async {
    final present = {for (final a in assets) a.id};
    _verdicts.removeWhere((id, _) => !present.contains(id));

    final todo = assets
        .where((a) => a.type == AssetType.image && !_verdicts.containsKey(a.id))
        .toList()
      ..sort((a, b) => b.createDateTime.compareTo(a.createDateTime));
    _pending = todo.length;

    var since = 0;
    for (final asset in todo) {
      if (paused || !identical(assets, _latest)) break;
      final text = await _textOf(asset);
      _pending--;
      if (text == null) continue; // unreadable now; try another time
      final kind = classifyDocumentText(text);
      _verdicts[asset.id] = kind?.name ?? '';
      if (++since >= 50) {
        since = 0;
        await _save();
        notifyListeners();
      }
      // Give the UI room between recognitions; each takes a noticeable
      // fraction of a second of CPU.
      await Future<void>.delayed(const Duration(milliseconds: 30));
    }
    await _save();
  }

  Future<void> _save() async {
    try {
      await _store.parent.create(recursive: true);
      await _store.writeAsString(jsonEncode({'v': 1, 'verdicts': _verdicts}),
          flush: true);
    } catch (_) {}
  }
}
