import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/backup_service.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  const channel = MethodChannel('com.fluttercandies/photo_manager');

  Future<List<MethodCall>> resolveWithMockedChannel(AssetEntity asset) async {
    final calls = <MethodCall>[];
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      if (call.method == 'getFullFile') return '/tmp/fake_asset';
      return null;
    });
    addTearDown(() => messenger.setMockMethodCallHandler(channel, null));
    await backupFileForAsset(asset);
    return calls;
  }

  test('requests the origin file for videos (no AVAssetExportSession)',
      () async {
    final video = AssetEntity(
      id: 'video-1',
      typeInt: AssetType.video.index,
      width: 1920,
      height: 1080,
    );

    final calls = await resolveWithMockedChannel(video);
    final fileCall = calls.singleWhere((c) => c.method == 'getFullFile');
    expect(fileCall.arguments['isOrigin'], isTrue);
  });

  test('requests the origin file for images too (no HEIC→JPEG conversion)',
      () async {
    final image = AssetEntity(
      id: 'image-1',
      typeInt: AssetType.image.index,
      width: 4032,
      height: 3024,
    );

    final calls = await resolveWithMockedChannel(image);
    final fileCall = calls.singleWhere((c) => c.method == 'getFullFile');
    expect(fileCall.arguments['isOrigin'], isTrue);
  });

  test('iosBackupTempFileDeletable only matches export-cache paths', () {
    expect(
      iosBackupTempFileDeletable(
          '/private/var/mobile/Containers/Data/Application/X/tmp/.video/A_o_IMG_5805.MOV'),
      isTrue,
    );
    expect(
      iosBackupTempFileDeletable(
          '/private/var/mobile/Containers/Data/Application/X/tmp/.image/B_o_IMG_1.JPG'),
      isTrue,
    );
    // An Android-style real media path must never be deletable.
    expect(
      iosBackupTempFileDeletable('/storage/emulated/0/DCIM/Camera/IMG_1.jpg'),
      isFalse,
    );
  });
}
