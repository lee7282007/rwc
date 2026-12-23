import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../services/app_logger.dart';
import '../services/connection_service.dart';
import 'dispatch_client.dart';
import 'dispatch_screen.dart';

/// 调度助手's notifications on the iPhone: what the assistant says while
/// the app is closed arrives as an Apple push, sent by the 主节点 (see
/// PushNotifications.swift and the node's push.go). Tapping one opens 助手.
///
/// The owner is asked once, the first time 助手 opens; after that each start
/// gives the node the phone's current token again (Apple may change it).
class DispatchPush {
  DispatchPush._();

  static const _channel = MethodChannel('renwocun/push');
  static const _prefKey = 'dispatch_push_on';

  /// The app's navigator, for opening 助手 from a tapped notification.
  static final navigatorKey = GlobalKey<NavigatorState>();

  static bool _assistantOpen = false;

  /// Takes a tap made before Dart was listening, and registers again when
  /// the owner already said yes.
  static Future<void> init() async {
    if (!Platform.isIOS) return;
    _channel.setMethodCallHandler(_onCall);
    await _takeOpened();
    final prefs = await SharedPreferences.getInstance();
    if (prefs.getBool(_prefKey) ?? false) unawaited(_register());
  }

  /// 助手 opened: ask for notifications (only the first time does iOS show
  /// the question).
  static Future<void> enable() async {
    if (!Platform.isIOS) return;
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_prefKey, true);
    await _register();
  }

  /// While 助手 is on screen its news shows there, not as a banner.
  static void assistantVisible(bool visible) {
    _assistantOpen = visible;
    if (!Platform.isIOS) return;
    _channel.invokeMethod('setAssistantVisible', visible).catchError((_) {});
  }

  static Future<void> _register() async {
    try {
      final granted = await _channel.invokeMethod<bool>('register');
      if (granted != true) appLog('push', '没有允许通知');
    } on MissingPluginException {
      // No native side (tests): nothing to register.
    } on PlatformException catch (e) {
      appLog('push', '申请通知失败 ${e.message}');
    }
  }

  static Future<dynamic> _onCall(MethodCall call) async {
    switch (call.method) {
      case 'token':
        final args = (call.arguments as Map).cast<String, dynamic>();
        await _sendToken(args['token'] as String, args['env'] as String);
      case 'failed':
        appLog('push', '向苹果登记推送失败 ${call.arguments}');
      case 'openedAvailable':
        await _takeOpened();
    }
    return null;
  }

  static Future<void> _sendToken(String token, String env) async {
    final store = await pairedDispatchStore();
    if (store is! DispatchClient) return;
    try {
      await store.registerPush(token,
          env: env, deviceId: await ConnectionService().getDeviceId());
      appLog('push', '已登记推送 env=$env');
    } catch (e) {
      // The next start tries again.
      appLog('push', '登记推送失败 $e');
    }
  }

  static Future<void> _takeOpened() async {
    try {
      final what = await _channel.invokeMethod<String>('takeOpened');
      if (what == 'dispatch') unawaited(_openAssistant());
    } on MissingPluginException {
      // Nothing can be waiting.
    } on PlatformException {
      // Same.
    }
  }

  /// Opens 助手 once the app's screens are up (a cold start is still
  /// signing in for a moment).
  static Future<void> _openAssistant() async {
    for (var i = 0; i < 40 && navigatorKey.currentState == null; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 250));
    }
    final nav = navigatorKey.currentState;
    if (nav == null || _assistantOpen) return;
    unawaited(
        nav.push(MaterialPageRoute(builder: (_) => const DispatchScreen())));
  }
}
