import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() => SharedPreferences.setMockInitialValues({}));

  // A progress callback fires every few dozen KB. Each one used to trigger a
  // general notification, and the home screen answered every one by rebuilding
  // the whole timeline — the main reason backup made the phone feel slow.
  test('byte progress does not fire the general listeners', () {
    final service = BackupService('http://127.0.0.1:18081', deviceId: 'd');
    var general = 0;
    var ring = 0;
    service.addListener(() => general++);
    service.uploadProgress.addListener(() => ring++);

    for (var sent = 0; sent <= 1000; sent += 50) {
      service.reportUploadProgress(sent, 1000);
    }

    expect(general, 0, reason: 'the timeline must not rebuild per chunk');
    expect(ring, greaterThan(0), reason: 'the ring must still move');
    expect(service.uploadProgress.value, 1.0);
    expect(service.currentProgress, 1.0);
  });

  test('progress is clamped and survives an unknown total', () {
    final service = BackupService('http://127.0.0.1:18081', deviceId: 'd');
    service.reportUploadProgress(500, 1000);
    expect(service.uploadProgress.value, 0.5);
    // Dio reports total -1 when the length is unknown; keep the last one.
    service.reportUploadProgress(700, -1);
    expect(service.uploadProgress.value, 0.7);
    service.reportUploadProgress(5000, 1000);
    expect(service.uploadProgress.value, 1.0);
  });
}
