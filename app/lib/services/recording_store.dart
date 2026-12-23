import 'dart:convert';
import 'package:shared_preferences/shared_preferences.dart';
import '../models/recording.dart';

class RecordingStore {
  static const _key = 'recordings_meta';
  final List<Recording> _items = [];

  List<Recording> get all {
    final copy = List<Recording>.from(_items);
    copy.sort((a, b) => b.createdAt.compareTo(a.createdAt));
    return copy;
  }

  Future<void> load() async {
    final prefs = await SharedPreferences.getInstance();
    _items.clear();
    final raw = prefs.getString(_key);
    if (raw == null || raw.isEmpty) return;
    final list = jsonDecode(raw) as List<dynamic>;
    for (final e in list) {
      _items.add(Recording.fromJson(e as Map<String, dynamic>));
    }
  }

  Future<void> _persist() async {
    final prefs = await SharedPreferences.getInstance();
    final raw = jsonEncode(_items.map((r) => r.toJson()).toList());
    await prefs.setString(_key, raw);
  }

  Future<void> add(Recording r) async {
    _items.add(r);
    await _persist();
  }

  Future<void> setStatus(String id, UploadStatus status,
      {String? checksum}) async {
    for (var i = 0; i < _items.length; i++) {
      if (_items[i].id == id) {
        _items[i] = _items[i].copyWith(status: status, checksum: checksum);
        break;
      }
    }
    await _persist();
  }

  Recording? byId(String id) {
    for (final r in _items) {
      if (r.id == id) return r;
    }
    return null;
  }

  /// Adds [r], or replaces the recording with the same id. The recorder
  /// calls this as each segment lands, so a crash leaves the list on disk.
  Future<void> upsert(Recording r) async {
    final i = _items.indexWhere((e) => e.id == r.id);
    if (i < 0) {
      _items.add(r);
    } else {
      _items[i] = r;
    }
    await _persist();
  }

  Future<void> rename(String id, String title) async {
    final r = byId(id);
    if (r == null) return;
    await upsert(r.copyWith(title: title));
  }

  Future<void> remove(String id) async {
    _items.removeWhere((r) => r.id == id);
    await _persist();
  }
}
