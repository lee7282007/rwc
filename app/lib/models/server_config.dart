/// New simplified QR payload — only pairing info, no addresses.
class PairingToken {
  final String instanceId; // Server's instance UUID
  final String token; // HMAC token (changes every 30s)
  final int timestamp; // Time window

  PairingToken({
    required this.instanceId,
    required this.token,
    required this.timestamp,
  });

  factory PairingToken.fromJson(Map<String, dynamic> json) {
    return PairingToken(
      instanceId: json['id'] as String,
      token: json['k'] as String,
      timestamp: json['t'] as int,
    );
  }

  /// Check if this is a new-format QR (no 's' key = no server address).
  static bool isNewFormat(Map<String, dynamic> json) {
    return !json.containsKey('s');
  }
}

/// Legacy QR payload for backward compatibility.
class ServerConfig {
  final String id;
  final String token;
  final int timestamp;
  final String server;

  ServerConfig({
    required this.id,
    required this.token,
    required this.timestamp,
    required this.server,
  });

  factory ServerConfig.fromJson(Map<String, dynamic> json) {
    return ServerConfig(
      id: json['id'] as String,
      token: json['k'] as String,
      timestamp: json['t'] as int,
      server: json['s'] as String,
    );
  }
}
