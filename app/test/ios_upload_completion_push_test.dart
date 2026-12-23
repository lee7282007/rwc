import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/ios_background_upload_service.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  tearDown(IosBackgroundUploadService.stopListening);

  Future<void> platformCall(String method, Object? args) async {
    final codec = IosBackgroundUploadService.channel.codec;
    await TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .handlePlatformMessage(
      IosBackgroundUploadService.channel.name,
      codec.encodeMethodCall(MethodCall(method, args)),
      (_) {},
    );
  }

  // The native session announces each finished upload; the grid must learn
  // of it from that call, not from the next four-second poll.
  test('a native completion reaches the listener at once', () async {
    final seen = <String>[];
    IosBackgroundUploadService.listenForCompletions(
        (event, id) => seen.add('$event:$id'));

    await platformCall('uploadCompleted', 'asset-1');
    await platformCall('uploadFailed', 'asset-2');
    await platformCall('somethingElse', 'asset-3');

    expect(seen, ['uploadCompleted:asset-1', 'uploadFailed:asset-2']);
  });
}
