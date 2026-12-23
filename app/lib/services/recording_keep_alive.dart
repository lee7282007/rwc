import 'dart:io';

import 'package:flutter/services.dart';

/// Keeps the app allowed to use the microphone while a meeting is recorded.
///
/// iOS needs nothing at run time: the background audio mode in Info.plist
/// covers it. Android lets a backgrounded app keep the microphone only while
/// a foreground service of the microphone type runs, shown as an ongoing
/// notification (RecordingService.kt).
abstract class RecordingKeepAlive {
  Future<void> begin();
  Future<void> end();

  static RecordingKeepAlive forPlatform() =>
      Platform.isAndroid ? AndroidRecordingKeepAlive() : const NoKeepAlive();
}

class NoKeepAlive implements RecordingKeepAlive {
  const NoKeepAlive();
  @override
  Future<void> begin() async {}
  @override
  Future<void> end() async {}
}

class AndroidRecordingKeepAlive implements RecordingKeepAlive {
  static const channel = MethodChannel('renwocun/recording_service');

  @override
  Future<void> begin() => _call('start');

  @override
  Future<void> end() => _call('stop');

  Future<void> _call(String method) async {
    try {
      await channel.invokeMethod<void>(method);
    } on MissingPluginException {
      // An older native side: recording still works in the foreground.
    } on PlatformException {
      // Same: without the service Android may pause the microphone in the
      // background, but a foreground recording is unaffected.
    }
  }
}
