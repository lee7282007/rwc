import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:rwc_app/services/ios_background_upload_service.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'dart:io';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({
      'backed_up_ids': ['already-backed'],
      'queued_backup_ids': ['asset-a', 'asset-b'],
    });
  });

  test('drainCompletedUploads merges completed ids and clears queued ids',
      () async {
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(IosBackgroundUploadService.channel,
        (call) async {
      if (call.method == 'drainCompletedAssetIds') return ['asset-a'];
      if (call.method == 'drainFailedAssetIds') return ['asset-b'];
      if (call.method == 'drainFailureDetails') {
        return {'asset-b': 'status=400 error=HTTP 400'};
      }
      fail('unexpected method ${call.method}');
    });
    addTearDown(() => messenger.setMockMethodCallHandler(
        IosBackgroundUploadService.channel, null));

    final service = IosBackgroundUploadService();

    final completed = await service.drainCompletedUploads();

    final prefs = await SharedPreferences.getInstance();
    expect(completed, ['asset-a']);
    expect(prefs.getStringList('backed_up_ids'),
        containsAll(['already-backed', 'asset-a']));
    expect(prefs.getStringList('queued_backup_ids'), isEmpty);
  });

  // Native failures used to be logged and forgotten, so the grid could not say
  // why an item never got backed up.
  test('drain stores native failure details in the ledger', () async {
    SharedPreferences.setMockInitialValues({
      'queued_backup_ids': ['vid-1', 'img-2'],
    });
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(IosBackgroundUploadService.channel,
        (call) async {
      if (call.method == 'drainCompletedAssetIds') return <String>[];
      if (call.method == 'drainFailedAssetIds') return ['vid-1', 'img-2'];
      if (call.method == 'drainFailureDetails') {
        return {
          'vid-1': 'status=0 error=HTTP 404 sent=100663296 size=2012560604',
          'img-2': 'status=0 error=The network connection was lost.',
        };
      }
      fail('unexpected method ${call.method}');
    });
    addTearDown(() => messenger.setMockMethodCallHandler(
        IosBackgroundUploadService.channel, null));

    await IosBackgroundUploadService().drainCompletedUploads();

    final issues = await BackupIssueStore().load();
    expect(issues['vid-1']!.code, 'http_404');
    expect(issues['vid-1']!.sent, 100663296);
    expect(issues['vid-1']!.bytes, 2012560604);
    expect(issues['vid-1']!.detail,
        'status=0 error=HTTP 404 sent=100663296 size=2012560604');
    expect(issues['img-2']!.code, 'network');
  });

  test('drain clears the ledger entry of an upload that completed', () async {
    SharedPreferences.setMockInitialValues({
      'queued_backup_ids': ['vid-1'],
    });
    await BackupIssueStore().record('vid-1', code: BackupIssueCode.network);
    await BackupIssueStore().record('other', code: BackupIssueCode.network);
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(IosBackgroundUploadService.channel,
        (call) async {
      if (call.method == 'drainCompletedAssetIds') return ['vid-1'];
      if (call.method == 'drainFailedAssetIds') return <String>[];
      fail('unexpected method ${call.method}');
    });
    addTearDown(() => messenger.setMockMethodCallHandler(
        IosBackgroundUploadService.channel, null));

    await IosBackgroundUploadService().drainCompletedUploads();

    expect((await BackupIssueStore().load()).keys, ['other']);
  });

  test('backup filename replaces upload.bin with a real extension', () {
    final image = AssetEntity(
      id: 'asset-image',
      typeInt: AssetType.image.index,
      width: 10,
      height: 10,
      title: 'upload.bin',
    );
    final video = AssetEntity(
      id: 'asset-video',
      typeInt: AssetType.video.index,
      width: 10,
      height: 10,
      title: 'upload.bin',
    );

    expect(
      backupFilenameForAsset(image, File('/tmp/IMG_0001.HEIC')),
      'upload.heic',
    );
    expect(
      backupFilenameForAsset(video, File('/tmp/clip')),
      'upload.mp4',
    );
  });
}
