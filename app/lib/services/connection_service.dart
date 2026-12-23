import 'package:device_info_plus/device_info_plus.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:uuid/uuid.dart';

class ConnectionService {
  static final serverChanged = ValueNotifier<int>(0);
  static const _keyServerUrl = 'server_url'; // kept for backward compat
  static const _keyBackupEnabled = 'backup_enabled';
  static const _keyDeviceId = 'device_id';
  // Registry-selected storage node fields
  static const _keyNodeId = 'node_id';
  static const _keyInstanceId = 'instance_id';
  static const _keyPairedServerIP = 'paired_server_ip';
  static const _keyPairedServerPort = 'paired_server_port';
  static const _keyRegistryUrl = 'registry_url';

  static const defaultRegistryUrl = 'https://registry.example.com';
  static const defaultServicePort = 18081;
  static const publicBackupHost = 'registry.example.com';
  static const publicBackupPort = 443;
  static const _legacyPublicHost = '203.0.113.10';
  static const _legacyPublicPort = 18080;

  static String buildServerUrl(String ip, {int? servicePort}) {
    final address = ip.trim();
    if (address.startsWith('http://') || address.startsWith('https://')) {
      return address.endsWith('/')
          ? address.substring(0, address.length - 1)
          : address;
    }

    final parsed = _splitHostPort(address);
    final port = (servicePort != null && servicePort > 0)
        ? servicePort
        : parsed.port ?? defaultServicePort;
    final host = parsed.host;
    final scheme = port == 443 ? 'https' : 'http';
    final includePort = !(scheme == 'https' && port == 443) &&
        !(scheme == 'http' && port == 80);
    return includePort ? '$scheme://$host:$port' : '$scheme://$host';
  }

  static ({String host, int? port}) _splitHostPort(String address) {
    final lastColon = address.lastIndexOf(':');
    if (lastColon <= 0 || lastColon == address.length - 1) {
      return (host: address, port: null);
    }

    final maybePort = int.tryParse(address.substring(lastColon + 1));
    if (maybePort == null) {
      return (host: address, port: null);
    }
    return (host: address.substring(0, lastColon), port: maybePort);
  }

  /// Get or create a persistent node ID for this device.
  Future<String> getOrCreateNodeId() async {
    final prefs = await SharedPreferences.getInstance();
    var nodeId = prefs.getString(_keyNodeId);
    if (nodeId == null || nodeId.isEmpty) {
      nodeId = const Uuid().v4();
      await prefs.setString(_keyNodeId, nodeId);
    }
    return nodeId;
  }

  Future<String?> getNodeId() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyNodeId);
  }

  Future<String> getRegistryUrl() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyRegistryUrl) ?? defaultRegistryUrl;
  }

  Future<void> setRegistryUrl(String url) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyRegistryUrl, url);
  }

  Future<String?> getInstanceId() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyInstanceId);
  }

  Future<void> setInstanceId(String id) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyInstanceId, id);
  }

  Future<String?> getPairedServerIP() async {
    final prefs = await SharedPreferences.getInstance();
    await _migrateLegacyPublicEndpoint(prefs);
    return prefs.getString(_keyPairedServerIP);
  }

  Future<void> setPairedServerIP(String ip) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyPairedServerIP, ip);
    serverChanged.value++;
  }

  Future<int> getPairedServerPort() async {
    final prefs = await SharedPreferences.getInstance();
    await _migrateLegacyPublicEndpoint(prefs);
    final port = prefs.getInt(_keyPairedServerPort);
    return (port != null && port > 0) ? port : defaultServicePort;
  }

  // Legacy: still used for backward compat and direct server URLs.
  Future<String?> getSavedServer() async {
    final prefs = await SharedPreferences.getInstance();
    await _migrateLegacyPublicEndpoint(prefs);
    // Prefer the selected storage node address.
    final pairedIP = prefs.getString(_keyPairedServerIP);
    if (pairedIP != null && pairedIP.isNotEmpty) {
      return buildServerUrl(
        pairedIP,
        servicePort: prefs.getInt(_keyPairedServerPort),
      );
    }
    return prefs.getString(_keyServerUrl);
  }

  Future<List<String>> getSavedServerCandidates() async {
    final prefs = await SharedPreferences.getInstance();
    await _migrateLegacyPublicEndpoint(prefs);
    final candidates = <String>[];
    final pairedIP = prefs.getString(_keyPairedServerIP);
    if (pairedIP != null && pairedIP.isNotEmpty) {
      candidates.add(buildServerUrl(
        pairedIP,
        servicePort: prefs.getInt(_keyPairedServerPort),
      ));
    }
    final savedUrl = prefs.getString(_keyServerUrl);
    if (savedUrl != null && savedUrl.isNotEmpty) {
      candidates.add(savedUrl);
    }
    return candidates.toSet().toList();
  }

  Future<void> saveServer(String url) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyServerUrl, url);
  }

  /// Save a Registry-selected server before device registration is available.
  Future<void> saveSelectedServer({
    required String instanceId,
    required String serverIP,
    int servicePort = defaultServicePort,
    bool notify = true,
  }) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyInstanceId, instanceId);
    await prefs.setString(_keyPairedServerIP, serverIP);
    await prefs.setInt(_keyPairedServerPort, servicePort);
    await prefs.setString(
      _keyServerUrl,
      buildServerUrl(serverIP, servicePort: servicePort),
    );
    if (notify) serverChanged.value++;
  }

  /// Save pairing result after QR scan and direct connection.
  Future<void> savePairing({
    required String instanceId,
    required String serverIP,
    int servicePort = defaultServicePort,
    required String deviceId,
  }) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyInstanceId, instanceId);
    await prefs.setString(_keyPairedServerIP, serverIP);
    await prefs.setInt(_keyPairedServerPort, servicePort);
    await prefs.setString(_keyDeviceId, deviceId);
    await prefs.setString(
      _keyServerUrl,
      buildServerUrl(serverIP, servicePort: servicePort),
    );
  }

  Future<void> clearServer() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_keyServerUrl);
    await prefs.remove(_keyDeviceId);
    await prefs.remove(_keyInstanceId);
    await prefs.remove(_keyPairedServerIP);
    await prefs.remove(_keyPairedServerPort);
    await prefs.setBool(_keyBackupEnabled, false);
  }

  // The device id doubles as the server-side dedup key, so it must be the
  // SAME across reinstalls — otherwise every reinstall re-uploads the whole
  // library and spawns a duplicate device record. SharedPreferences is wiped
  // on uninstall; the Keychain/Keystore survives it (ToDesk-style stable id).
  static const _secure = FlutterSecureStorage(
    iOptions: IOSOptions(accessibility: KeychainAccessibility.first_unlock),
  );

  Future<String?> getDeviceId() async {
    final secure = await _secure.read(key: _keyDeviceId);
    if (secure != null && secure.isNotEmpty) return secure;

    // One-time migration: an existing install has its id in SharedPreferences.
    // Promote it into the Keychain so it becomes permanent (and keeps the
    // current dedup bucket intact — no re-upload).
    final prefs = await SharedPreferences.getInstance();
    final legacy = prefs.getString(_keyDeviceId);
    if (legacy != null && legacy.isNotEmpty) {
      await _secure.write(key: _keyDeviceId, value: legacy);
      return legacy;
    }
    return null;
  }

  Future<void> saveDeviceId(String id) async {
    await _secure.write(key: _keyDeviceId, value: id);
    // Mirror into prefs for any legacy reader (e.g. foreground isolate).
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyDeviceId, id);
  }

  /// Return the stable device id, creating (and persisting) one if absent.
  /// A fresh id is seeded from the OS device identifier so it stays bound to
  /// this physical device+vendor; iOS forbids reading a true hardware serial,
  /// so IDFV + Keychain is the most durable identity available.
  Future<String> getOrCreateDeviceId() async {
    final existing = await getDeviceId();
    if (existing != null && existing.isNotEmpty) return existing;

    String id;
    try {
      final info = DeviceInfoPlugin();
      if (defaultTargetPlatform == TargetPlatform.iOS) {
        id = (await info.iosInfo).identifierForVendor ?? const Uuid().v4();
      } else if (defaultTargetPlatform == TargetPlatform.android) {
        id = (await info.androidInfo).id;
      } else {
        id = const Uuid().v4();
      }
    } catch (_) {
      id = const Uuid().v4();
    }
    if (id.isEmpty) id = const Uuid().v4();
    await saveDeviceId(id);
    return id;
  }

  Future<bool> isBackupEnabled() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getBool(_keyBackupEnabled) ?? false;
  }

  Future<void> setBackupEnabled(bool enabled) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_keyBackupEnabled, enabled);
  }

  /// Check if we have a paired server.
  Future<bool> isPaired() async {
    final deviceId = await getDeviceId();
    return deviceId != null && deviceId.isNotEmpty;
  }

  Future<void> _migrateLegacyPublicEndpoint(SharedPreferences prefs) async {
    final pairedIP = prefs.getString(_keyPairedServerIP);
    final pairedPort = prefs.getInt(_keyPairedServerPort);
    final savedUrl = prefs.getString(_keyServerUrl);
    final hasLegacyPair = pairedIP == _legacyPublicHost &&
        (pairedPort == null || pairedPort == _legacyPublicPort);
    final hasLegacyUrl =
        savedUrl == 'http://$_legacyPublicHost:$_legacyPublicPort';

    if (!hasLegacyPair && !hasLegacyUrl) return;

    await prefs.setString(_keyPairedServerIP, publicBackupHost);
    await prefs.setInt(_keyPairedServerPort, publicBackupPort);
    await prefs.setString(
      _keyServerUrl,
      buildServerUrl(publicBackupHost, servicePort: publicBackupPort),
    );
  }
}
