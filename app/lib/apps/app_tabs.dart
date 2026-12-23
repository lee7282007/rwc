import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../services/connection_service.dart';
import 'app_cache.dart';
import 'app_client.dart';
import 'app_models.dart';

/// The owner's apps and tab layout for the whole phone app: read from the
/// node when the app starts, comes back to the foreground or changes node,
/// and kept so the tabs show at once (and offline) on the next start.
class AppTabs extends ChangeNotifier {
  AppTabs._();

  static final AppTabs instance = AppTabs._();

  static const _prefsKey = 'apps_snapshot_v1';

  AppsSnapshot? _snapshot;
  AppsStore? _store;
  AppCache? _cache;
  bool _started = false;
  Future<void>? _refreshing;

  /// For tests: a store, and optionally a snapshot to start from.
  @visibleForTesting
  void debugUse(AppsStore? store, {AppsSnapshot? snapshot}) {
    _store = store;
    _cache = store == null ? null : AppCache(store);
    _snapshot = snapshot;
    _started = true;
    notifyListeners();
  }

  AppsSnapshot? get snapshot => _snapshot;

  /// The tabs to show, 我的 last.
  List<String> get tabs => resolveTabs(_snapshot);

  AppsStore? get store => _store;
  AppCache? get cache => _cache;

  InstalledApp? app(String id) => _snapshot?.app(id);

  /// Loads the kept snapshot, then reads the node; again whenever the node
  /// changes.
  Future<void> start() async {
    if (_started) return;
    _started = true;
    try {
      final prefs = await SharedPreferences.getInstance();
      final raw = prefs.getString(_prefsKey);
      if (raw != null) {
        _snapshot = AppsSnapshot.fromJson((jsonDecode(raw) as Map).cast());
        notifyListeners();
      }
    } catch (_) {}
    ConnectionService.serverChanged.addListener(_nodeChanged);
    unawaited(refresh());
  }

  void _nodeChanged() {
    _store = null;
    _cache = null;
    unawaited(refresh());
  }

  /// Reads the apps and tabs from the node; keeps what it had when the node
  /// cannot be reached.
  Future<void> refresh() => _refreshing ??= _refresh().whenComplete(() {
        _refreshing = null;
      });

  Future<void> _refresh() async {
    try {
      if (_store == null) {
        _store = await pairedAppsStore();
        _cache = _store == null ? null : AppCache(_store!);
      }
      final store = _store;
      if (store == null) return;
      final s = await store.snapshot();
      _snapshot = s;
      notifyListeners();
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_prefsKey, jsonEncode(s.toJson()));
    } catch (_) {
      // Offline or an older node without apps: keep the last layout.
    }
  }

  /// Takes a changed app in at once, without waiting for a refresh.
  void put(InstalledApp app) {
    final s = _snapshot ?? const AppsSnapshot();
    _snapshot = AppsSnapshot(
      apps: [for (final a in s.apps) a.id == app.id ? app : a],
      tabs: s.tabs,
    );
    notifyListeners();
  }
}
