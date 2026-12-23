import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

/// What the phone's home screen asked the app to do: the 开始录音 widget, or
/// 开始录音 in the icon's long-press menu. Native code (LaunchActions.swift)
/// holds a request until Dart takes it, so one made before the app was
/// running is not lost.
class LaunchActions {
  LaunchActions._();

  static const _channel = MethodChannel('renwocun/launch_actions');

  /// True while a 开始录音 request waits for the 音频 page to act on it.
  static final ValueNotifier<bool> startRecording = ValueNotifier(false);

  /// Takes a request made before Dart was listening, and listens for more.
  static Future<void> init() async {
    _channel.setMethodCallHandler((call) async {
      if (call.method == 'actionAvailable') await _take();
    });
    await _take();
  }

  static Future<void> _take() async {
    try {
      final action = await _channel.invokeMethod<String>('takePending');
      if (action != null) handle(action);
    } on MissingPluginException {
      // No native side (Android, desktop, tests): nothing can be waiting.
    } on PlatformException {
      // Same: nothing to take.
    }
  }

  /// Acts on [action] as if the home screen had sent it.
  @visibleForTesting
  static void handle(String action) {
    if (action == 'record') startRecording.value = true;
  }

  /// The 音频 page has acted on the request.
  static void done() => startRecording.value = false;
}
