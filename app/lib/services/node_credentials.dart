import 'dart:async';

import 'package:shared_preferences/shared_preferences.dart';

/// The account credential that node requests carry.
///
/// [ApiService] is constructed ad hoc in a dozen places, and image widgets need
/// the token synchronously (they build headers inside `build`). So rather than
/// threading a token through every call site, the token lives here: an async
/// provider supplies it, and a synchronously-readable cache serves the paths
/// that can't await.
class NodeCredentials {
  static Future<String?> Function()? _provider;
  static String _cached = '';

  /// Wire up where tokens come from. Called once at startup.
  static void configure(Future<String?> Function() provider) {
    _provider = provider;
  }

  /// The last known token, readable without awaiting. Empty until [refresh]
  /// has run at least once.
  static String get cachedToken => _cached;

  /// Re-read the token from the provider. Call at startup and after login or
  /// logout, so the cache doesn't serve a stale credential.
  static Future<String> refresh() async {
    final provider = _provider;
    if (provider == null) return _cached;
    try {
      _cached = (await provider())?.trim() ?? '';
    } catch (_) {
      // Keep whatever we had; a transient storage error shouldn't sign the
      // user out of their own node.
    }
    return _cached;
  }

  /// Current token, refreshing first when nothing is cached yet.
  static Future<String> token() async {
    if (_cached.isNotEmpty) return _cached;
    return refresh();
  }

  /// Forget the cached token (sign-out).
  static void clear() {
    _cached = '';
    _deviceToken = '';
  }

  // ── Device credential ──
  //
  // Issued by the node at device registration and stored here. Unlike the
  // account token it does not expire and is verified against the node's own
  // database, so background uploads keep working while the app is suspended
  // and while the registry is unreachable.

  static const _deviceTokenKey = 'node_device_token';
  static String _deviceToken = '';

  /// Device credential, readable without awaiting. Empty until loaded.
  static String get deviceToken => _deviceToken;

  static Future<void> saveDeviceToken(String token) async {
    _deviceToken = token.trim();
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_deviceTokenKey, _deviceToken);
  }

  /// Load the stored device credential into the cache. Call at startup.
  static Future<String> loadDeviceToken() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      _deviceToken = prefs.getString(_deviceTokenKey)?.trim() ?? '';
    } catch (_) {
      // Keep whatever is cached.
    }
    return _deviceToken;
  }

  /// Test seam: set the device credential without touching storage.
  static void setDeviceTokenForTest(String token) => _deviceToken = token;

  /// Test seam.
  static void resetForTest() {
    _provider = null;
    _cached = '';
    _deviceToken = '';
  }
}
