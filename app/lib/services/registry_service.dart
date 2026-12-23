import 'dart:convert';
import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;
import 'auth_service.dart';
import 'connection_service.dart';

class RegistryService {
  static const String _appKey = 'change-me-app-key';
  final String baseUrl;
  final http.Client _client;
  String? _accessToken;

  RegistryService({required this.baseUrl, http.Client? client})
      : _client = client ?? http.Client();

  static ServerNode? selectPairedServer(
    List<ServerNode> servers, {
    required String pairedIP,
    required String instanceId,
  }) {
    if (servers.isEmpty) return null;

    if (instanceId.isNotEmpty) {
      for (final server in servers) {
        if (server.nodeId == instanceId && server.nodeAddress.isNotEmpty) {
          return server;
        }
      }
    }

    if (pairedIP.isNotEmpty) {
      for (final server in servers) {
        if (server.nodeAddress == pairedIP) return server;
      }
    }

    for (final server in servers) {
      if (server.nodeAddress.isNotEmpty) return server;
    }

    return servers.first;
  }

  /// Load access token from stored auth state.
  Future<void> loadToken() async {
    final authService = AuthService();
    _accessToken = await authService.getAccessToken();
  }

  Map<String, String> get _headers {
    final headers = {
      'Content-Type': 'application/json',
      'X-App-Key': _appKey,
    };
    if (_accessToken != null && _accessToken!.isNotEmpty) {
      headers['Authorization'] = 'Bearer $_accessToken';
    }
    return headers;
  }

  /// Choose the right API path based on whether we have a token.
  String _path(String base) {
    if (_accessToken != null && _accessToken!.isNotEmpty) {
      return '$baseUrl$base';
    }
    // Fallback to legacy path
    return '$baseUrl/api/v0${base.replaceFirst('/api', '')}';
  }

  /// Verify a pairing token from QR code, returns server's node address.
  Future<VerifyTokenResult?> verifyToken(
      String instanceId, String token, int timestamp) async {
    try {
      await loadToken();
      final resp = await _client.post(
        Uri.parse(_path('/api/verify-token')),
        headers: _headers,
        body: jsonEncode({
          'instance_id': instanceId,
          'token': token,
          'timestamp': timestamp,
        }),
      );
      if (resp.statusCode != 200) return null;
      final data = jsonDecode(resp.body);
      if (data['valid'] != true) return null;
      return VerifyTokenResult(
        serverIP: data['node_address'] ?? '',
        servicePort: (data['service_port'] as num?)?.toInt(),
      );
    } catch (e) {
      debugPrint('RegistryService.verifyToken error: $e');
      return null;
    }
  }

  /// Send heartbeat to Registry.
  Future<void> heartbeat(String nodeId) async {
    try {
      await loadToken();
      await _client.post(
        Uri.parse(_path('/api/heartbeat')),
        headers: _headers,
        body: jsonEncode({'node_id': nodeId}),
      );
    } catch (e) {
      debugPrint('RegistryService.heartbeat error: $e');
    }
  }

  /// Report this node's node address to Registry.
  Future<bool> reportIP({
    required String nodeId,
    required String nodeAddress,
  }) async {
    try {
      await loadToken();
      final resp = await _client.post(
        Uri.parse(_path('/api/report-ip')),
        headers: _headers,
        body: jsonEncode({
          'node_id': nodeId,
          'node_address': nodeAddress,
        }),
      );
      return resp.statusCode == 200;
    } catch (e) {
      debugPrint('RegistryService.reportIP error: $e');
      return false;
    }
  }

  /// Discover peers in the same instance.
  Future<List<DiscoverNode>> discover(String instanceId, String nodeId) async {
    try {
      await loadToken();
      final path = (_accessToken != null && _accessToken!.isNotEmpty)
          ? '$baseUrl/api/discover'
          : '$baseUrl/api/v0/discover';
      final resp = await _client.get(
        Uri.parse('$path?instance_id=$instanceId&node_id=$nodeId'),
        headers: _headers,
      );
      if (resp.statusCode != 200) return [];
      final data = jsonDecode(resp.body);
      final nodes = data['nodes'] as List? ?? [];
      return nodes.map((n) => DiscoverNode.fromJson(n)).toList();
    } catch (e) {
      debugPrint('RegistryService.discover error: $e');
      return [];
    }
  }

  /// Returns all server nodes belonging to the authenticated user's account.
  Future<List<ServerNode>> getServers() async {
    try {
      await loadToken();
      if (_accessToken == null || _accessToken!.isEmpty) return [];
      final resp = await _client.get(
        Uri.parse('$baseUrl/api/servers'),
        headers: _headers,
      );
      if (resp.statusCode != 200) return [];
      final data = jsonDecode(resp.body);
      final servers = data['servers'] as List? ?? [];
      return servers.map((s) => ServerNode.fromJson(s)).toList();
    } catch (e) {
      debugPrint('RegistryService.getServers error: $e');
      return [];
    }
  }

  /// Returns all nodes belonging to the authenticated user (with last_seen).
  Future<List<RegistryNode>> getNodes() async {
    try {
      await loadToken();
      if (_accessToken == null || _accessToken!.isEmpty) return [];
      final resp = await _client.get(
        Uri.parse('$baseUrl/api/nodes'),
        headers: _headers,
      );
      if (resp.statusCode != 200) return [];
      final data = jsonDecode(resp.body);
      final nodes = data['nodes'] as List? ?? [];
      return nodes
          .map((n) => RegistryNode.fromJson(n as Map<String, dynamic>))
          .toList();
    } catch (e) {
      debugPrint('RegistryService.getNodes error: $e');
      return [];
    }
  }

  /// Enroll this device as a phone node.
  Future<bool> enroll({
    required String nodeId,
    required String instanceId,
    required String nodeName,
  }) async {
    await loadToken();
    try {
      final resp = await _client.post(
        Uri.parse(_path('/api/enroll')),
        headers: _headers,
        body: jsonEncode({
          'node_id': nodeId,
          'instance_id': instanceId,
          'node_type': 'phone',
          'node_name': nodeName,
          'platform': 'ios',
        }),
      );
      if (resp.statusCode != 200) {
        debugPrint(
            'RegistryService.enroll failed: ${resp.statusCode} ${resp.body}');
        return false;
      }
      return true;
    } catch (e) {
      debugPrint('RegistryService.enroll error: $e');
      return false;
    }
  }
}

class VerifyTokenResult {
  final String serverIP;
  final int servicePort;
  VerifyTokenResult({
    required this.serverIP,
    int? servicePort,
  }) : servicePort = servicePort ?? ConnectionService.defaultServicePort;
}

class DiscoverNode {
  final String nodeId;
  final String instanceId;
  final String nodeType;
  final String nodeName;
  final String platform;
  final String nodeAddress;
  final int servicePort;

  DiscoverNode({
    required this.nodeId,
    required this.instanceId,
    required this.nodeType,
    required this.nodeName,
    required this.platform,
    required this.nodeAddress,
    int? servicePort,
  }) : servicePort = servicePort ?? ConnectionService.defaultServicePort;

  factory DiscoverNode.fromJson(Map<String, dynamic> json) {
    return DiscoverNode(
      nodeId: json['node_id'] ?? '',
      instanceId: json['instance_id'] ?? '',
      nodeType: json['node_type'] ?? '',
      nodeName: json['node_name'] ?? '',
      platform: json['platform'] ?? '',
      nodeAddress: json['node_address'] ?? '',
      servicePort: (json['service_port'] as num?)?.toInt(),
    );
  }
}

class ServerNode {
  final String nodeId;
  final String nodeName;
  final String platform;
  final String nodeAddress;
  final int servicePort;
  final bool backupEnabled;
  final String? lastSeen;

  ServerNode({
    required this.nodeId,
    required this.nodeName,
    required this.platform,
    required this.nodeAddress,
    int? servicePort,
    this.backupEnabled = false,
    this.lastSeen,
  }) : servicePort = servicePort ?? ConnectionService.defaultServicePort;

  factory ServerNode.fromJson(Map<String, dynamic> json) {
    return ServerNode(
      nodeId: json['node_id'] ?? '',
      nodeName: json['node_name'] ?? '',
      platform: json['platform'] ?? '',
      nodeAddress: json['node_address'] ?? '',
      servicePort: (json['service_port'] as num?)?.toInt(),
      backupEnabled: json['backup_enabled'] == true,
      lastSeen: json['last_seen'] as String?,
    );
  }

  bool get isReady => nodeAddress.isNotEmpty;
  String get baseUrl =>
      ConnectionService.buildServerUrl(nodeAddress, servicePort: servicePort);
}

class RegistryNode {
  final String nodeId;
  final String nodeName;
  final String nodeType;
  final String platform;
  final String nodeAddress;
  final int servicePort;
  final bool backupEnabled;
  final DateTime? lastSeen;

  RegistryNode({
    required this.nodeId,
    required this.nodeName,
    required this.nodeType,
    required this.platform,
    required this.nodeAddress,
    int? servicePort,
    this.backupEnabled = false,
    this.lastSeen,
  }) : servicePort = servicePort ?? ConnectionService.defaultServicePort;

  factory RegistryNode.fromJson(Map<String, dynamic> json) {
    return RegistryNode(
      nodeId: json['node_id'] as String? ?? '',
      nodeName: json['node_name'] as String? ?? '',
      nodeType: json['node_type'] as String? ?? '',
      platform: json['platform'] as String? ?? '',
      nodeAddress: json['node_address'] as String? ?? '',
      servicePort: (json['service_port'] as num?)?.toInt(),
      backupEnabled: json['backup_enabled'] == true,
      lastSeen: json['last_seen'] != null
          ? DateTime.tryParse(json['last_seen'] as String)
          : null,
    );
  }

  bool get isOnline {
    if (lastSeen == null) return false;
    return DateTime.now().difference(lastSeen!).inMinutes < 5;
  }

  bool get hasIP => nodeAddress.isNotEmpty;
  String get baseUrl =>
      ConnectionService.buildServerUrl(nodeAddress, servicePort: servicePort);
}
