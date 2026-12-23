import 'dart:async';
import 'package:dio/dio.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'node_credentials.dart';

class AuthService {
  static const _keyAccessToken = 'auth_access_token';
  static const _keyRefreshToken = 'auth_refresh_token';
  static const _keyUserId = 'auth_user_id';
  static const _keyEmail = 'auth_email';
  static const _keyPhone = 'auth_phone';
  static const _keyNickname = 'auth_nickname';
  static const _keyNetworkUser = 'auth_network_user';

  static const _appKey = 'change-me-app-key';
  static const defaultRegistryUrl = 'https://registry.example.com';

  final Dio _dio;
  final String registryUrl;

  AuthService({String? registryUrl})
      : registryUrl = registryUrl ?? defaultRegistryUrl,
        _dio = Dio(BaseOptions(
          baseUrl: registryUrl ?? defaultRegistryUrl,
          connectTimeout: const Duration(seconds: 10),
          receiveTimeout: const Duration(seconds: 15),
          headers: {'X-App-Key': _appKey},
        ));

  // ── Registration ──

  Future<AuthResult> registerEmail(String email, String password,
      {String nickname = '', String device = ''}) async {
    final resp = await _dio.post('/api/auth/register', data: {
      'email': email,
      'password': password,
      'nickname': nickname,
      'device': device,
    });
    final result = AuthResult.fromJson(resp.data);
    await _saveTokens(result);
    return result;
  }

  Future<AuthResult> registerPhone(String phone, String code,
      {String nickname = '', String device = ''}) async {
    final resp = await _dio.post('/api/auth/register', data: {
      'phone': phone,
      'code': code,
      'nickname': nickname,
      'device': device,
    });
    final result = AuthResult.fromJson(resp.data);
    await _saveTokens(result);
    return result;
  }

  // ── Login ──

  Future<AuthResult> loginEmail(String email, String password,
      {String device = ''}) async {
    final resp = await _dio.post('/api/auth/login', data: {
      'email': email,
      'password': password,
      'device': device,
    });
    final result = AuthResult.fromJson(resp.data);
    await _saveTokens(result);
    return result;
  }

  Future<AuthResult> loginPhone(String phone, String code,
      {String device = ''}) async {
    final resp = await _dio.post('/api/auth/login', data: {
      'phone': phone,
      'code': code,
      'device': device,
    });
    final result = AuthResult.fromJson(resp.data);
    await _saveTokens(result);
    return result;
  }

  // ── SMS Code ──

  Future<void> sendCode(String phone) async {
    await _dio.post('/api/auth/send-code', data: {'phone': phone});
  }

  // ── Token Refresh ──

  Future<AuthResult?> refresh() async {
    final prefs = await SharedPreferences.getInstance();
    final refreshToken = prefs.getString(_keyRefreshToken);
    if (refreshToken == null || refreshToken.isEmpty) return null;

    try {
      final resp = await _dio.post('/api/auth/refresh', data: {
        'refresh_token': refreshToken,
      });
      final result = AuthResult.fromJson(resp.data);
      await _saveTokens(result);
      return result;
    } catch (_) {
      return null;
    }
  }

  // ── State ──

  Future<bool> isLoggedIn() async {
    final prefs = await SharedPreferences.getInstance();
    final token = prefs.getString(_keyAccessToken);
    return token != null && token.isNotEmpty;
  }

  Future<String?> getAccessToken() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyAccessToken);
  }

  Future<String?> getRefreshToken() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyRefreshToken);
  }

  Future<String?> getUserId() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_keyUserId);
  }

  Future<Map<String, String?>> getUserInfo() async {
    final prefs = await SharedPreferences.getInstance();
    return {
      'user_id': prefs.getString(_keyUserId),
      'email': prefs.getString(_keyEmail),
      'phone': prefs.getString(_keyPhone),
      'nickname': prefs.getString(_keyNickname),
      'network_user': prefs.getString(_keyNetworkUser),
    };
  }

  Future<void> logout() async {
    NodeCredentials.clear();
    // The node credential belongs to the account signing out; left in prefs it
    // would come back on the next launch (main.dart:23) and file this phone's
    // uploads under the previous account.
    await NodeCredentials.saveDeviceToken('');
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_keyAccessToken);
    await prefs.remove(_keyRefreshToken);
    await prefs.remove(_keyUserId);
    await prefs.remove(_keyEmail);
    await prefs.remove(_keyPhone);
    await prefs.remove(_keyNickname);
    await prefs.remove(_keyNetworkUser);
  }

  Future<void> _saveTokens(AuthResult result) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_keyAccessToken, result.accessToken);
    // Node requests read the token from a cache; refresh it here so a fresh
    // sign-in takes effect without restarting the app.
    NodeCredentials.configure(() => AuthService().getAccessToken());
    unawaited(NodeCredentials.refresh());
    await prefs.setString(_keyRefreshToken, result.refreshToken);
    if (result.user != null) {
      await prefs.setString(_keyUserId, result.user!.id);
      await prefs.setString(_keyEmail, result.user!.email);
      await prefs.setString(_keyPhone, result.user!.phone);
      await prefs.setString(_keyNickname, result.user!.nickname);
      await prefs.setString(_keyNetworkUser, result.user!.networkUser);
    }
  }
}

class AuthResult {
  final String accessToken;
  final String refreshToken;
  final AuthUser? user;

  AuthResult({
    required this.accessToken,
    required this.refreshToken,
    this.user,
  });

  factory AuthResult.fromJson(Map<String, dynamic> json) {
    return AuthResult(
      accessToken: json['access_token'] as String? ?? '',
      refreshToken: json['refresh_token'] as String? ?? '',
      user: json['user'] != null
          ? AuthUser.fromJson(json['user'] as Map<String, dynamic>)
          : null,
    );
  }
}

class AuthUser {
  final String id;
  final String email;
  final String phone;
  final String nickname;
  final String networkUser;

  AuthUser({
    required this.id,
    required this.email,
    required this.phone,
    required this.nickname,
    required this.networkUser,
  });

  factory AuthUser.fromJson(Map<String, dynamic> json) {
    return AuthUser(
      id: json['id'] as String? ?? '',
      email: json['email'] as String? ?? '',
      phone: json['phone'] as String? ?? '',
      nickname: json['nickname'] as String? ?? '',
      networkUser: json['network_user'] as String? ?? '',
    );
  }
}
