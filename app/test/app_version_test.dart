import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/ios_background_upload_service.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  final messenger =
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  final channel = IosBackgroundUploadService.channel;

  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  void mock(Object? Function(MethodCall) handler) {
    messenger.setMockMethodCallHandler(channel, (call) async => handler(call));
  }

  test('formats version and build the way the settings row shows it', () async {
    mock((call) {
      expect(call.method, 'appVersion');
      return {'version': '0.2.1', 'build': '65'};
    });

    expect(await IosBackgroundUploadService().appVersion(), '0.2.1 (65)');
  });

  test('falls back to whichever half the platform returned', () async {
    mock((_) => {'version': '0.2.1', 'build': ''});
    expect(await IosBackgroundUploadService().appVersion(), '0.2.1');

    mock((_) => {'version': '', 'build': '65'});
    expect(await IosBackgroundUploadService().appVersion(), '65');
  });

  test('returns empty when the platform has nothing to report', () async {
    mock((_) => {'version': '', 'build': ''});
    expect(await IosBackgroundUploadService().appVersion(), '');
  });

  // An older build without the appVersion handler must not break the screen.
  test('survives MissingPluginException', () async {
    mock((_) => throw MissingPluginException('no appVersion'));
    expect(await IosBackgroundUploadService().appVersion(), '');
  });

  test('survives a malformed reply', () async {
    mock((_) => {'unexpected': 1});
    expect(await IosBackgroundUploadService().appVersion(), '');
  });
}
