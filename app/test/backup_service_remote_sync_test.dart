import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({
      'backed_up_ids': ['local-only'],
    });
  });

  test('loadBackedUpIds merges server backed up asset ids', () async {
    final service = BackupService(
      'http://127.0.0.1:18081',
      deviceId: 'device-1',
      backedUpAssetIdsLoader: () async => ['server-a', 'server-b'],
    );

    await service.loadBackedUpIds();

    expect(service.backedUpIds,
        containsAll(['local-only', 'server-a', 'server-b']));
    final prefs = await SharedPreferences.getInstance();
    expect(
      prefs.getStringList('backed_up_ids'),
      containsAll(['local-only', 'server-a', 'server-b']),
    );
  });
}
