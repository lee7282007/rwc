import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/node_credentials.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    NodeCredentials.resetForTest();
  });
  tearDown(NodeCredentials.resetForTest);

  group('mediaRequestHeaders', () {
    test('carries every credential the caller has', () {
      final headers = mediaRequestHeaders(
        deviceId: 'dev-1',
        localToken: 'local-secret',
        accessToken: 'account-tok',
        deviceToken: 'device-tok',
      );

      expect(headers['X-Device-ID'], 'dev-1');
      expect(headers['X-Local-Token'], 'local-secret');
      expect(headers['Authorization'], 'Bearer account-tok');
      expect(headers['X-Device-Token'], 'device-tok');
    });

    test('omits what it does not have rather than sending empty values', () {
      final headers = mediaRequestHeaders(deviceId: 'dev-1');

      expect(headers.keys, ['X-Device-ID']);
    });

    test('treats blank credentials as absent', () {
      final headers = mediaRequestHeaders(
        deviceId: '  ',
        accessToken: '   ',
        deviceToken: '',
      );

      expect(headers, isEmpty);
    });
  });

  group('ApiService.mediaHeaders', () {
    // Images are fetched by widgets and by the thumbnail batcher, none of which
    // go through Dio's interceptor. If these headers were thinner than the API
    // ones, enforcement would lock the grid out while the rest of the app kept
    // working.
    test('sends the same credentials the API calls do', () async {
      NodeCredentials.configure(() async => 'account-tok');
      await NodeCredentials.refresh();
      await NodeCredentials.saveDeviceToken('device-tok');

      final headers = ApiService('http://node:18081',
              deviceId: 'dev-1', localToken: 'local-secret')
          .mediaHeaders;

      expect(headers['Authorization'], 'Bearer account-tok');
      expect(headers['X-Device-Token'], 'device-tok');
      expect(headers['X-Local-Token'], 'local-secret');
      expect(headers['X-Device-ID'], 'dev-1');
    });

    // The device credential is verified against the node's own database, so it
    // still works when the account token has gone stale and the registry can't
    // be reached to refresh it.
    test('still carries the device credential with no account token', () {
      final api = ApiService('http://node:18081');

      expect(api.mediaHeaders.containsKey('Authorization'), isFalse);

      NodeCredentials.setDeviceTokenForTest('device-tok');
      expect(api.mediaHeaders['X-Device-Token'], 'device-tok');
    });
  });
}
