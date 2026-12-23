import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:rwc_app/services/auth_service.dart';
import 'package:rwc_app/services/node_credentials.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    NodeCredentials.resetForTest();
  });
  tearDown(NodeCredentials.resetForTest);

  test('serves the token from the provider', () async {
    NodeCredentials.configure(() async => 'tok-1');
    expect(await NodeCredentials.token(), 'tok-1');
    expect(NodeCredentials.cachedToken, 'tok-1');
  });

  test('caches so every request does not re-read storage', () async {
    var calls = 0;
    NodeCredentials.configure(() async {
      calls++;
      return 'tok-1';
    });

    for (var i = 0; i < 20; i++) {
      await NodeCredentials.token();
    }
    expect(calls, 1);
  });

  test('refresh picks up a new token after login', () async {
    var current = 'old';
    NodeCredentials.configure(() async => current);
    expect(await NodeCredentials.token(), 'old');

    current = 'new';
    expect(await NodeCredentials.refresh(), 'new');
    expect(NodeCredentials.cachedToken, 'new');
  });

  test('cachedToken is empty before any refresh', () {
    NodeCredentials.configure(() async => 'tok');
    // Image widgets read this synchronously during build; it must not throw or
    // block, just report that nothing is known yet.
    expect(NodeCredentials.cachedToken, '');
  });

  test('trims whitespace and treats a null token as absent', () async {
    NodeCredentials.configure(() async => '  tok  ');
    expect(await NodeCredentials.token(), 'tok');

    NodeCredentials.resetForTest();
    NodeCredentials.configure(() async => null);
    expect(await NodeCredentials.token(), '');
  });

  // A transient storage failure must not look like a sign-out — that would
  // strip credentials off a working backup run.
  test('keeps the cached token when the provider throws', () async {
    var shouldThrow = false;
    NodeCredentials.configure(() async {
      if (shouldThrow) throw StateError('prefs unavailable');
      return 'tok-1';
    });
    await NodeCredentials.refresh();

    shouldThrow = true;
    expect(await NodeCredentials.refresh(), 'tok-1');
  });

  test('clear forgets the token on sign-out', () async {
    NodeCredentials.configure(() async => 'tok-1');
    await NodeCredentials.refresh();
    expect(NodeCredentials.cachedToken, 'tok-1');

    NodeCredentials.clear();
    expect(NodeCredentials.cachedToken, '');
  });

  test('reports empty when nothing is configured', () async {
    expect(await NodeCredentials.token(), '');
    expect(NodeCredentials.cachedToken, '');
  });

  group('device credential', () {
    test('is kept separately from the account token', () async {
      NodeCredentials.configure(() async => 'account-tok');
      await NodeCredentials.refresh();
      await NodeCredentials.saveDeviceToken('device-tok');

      // Background uploads must send the device credential, never the account
      // token — the whole point is that it doesn't expire.
      expect(NodeCredentials.deviceToken, 'device-tok');
      expect(NodeCredentials.cachedToken, 'account-tok');
    });

    test('survives a restart via storage', () async {
      await NodeCredentials.saveDeviceToken('device-tok');
      NodeCredentials.resetForTest();
      expect(NodeCredentials.deviceToken, '');

      expect(await NodeCredentials.loadDeviceToken(), 'device-tok');
      expect(NodeCredentials.deviceToken, 'device-tok');
    });

    test('is dropped on sign-out', () async {
      await NodeCredentials.saveDeviceToken('device-tok');
      NodeCredentials.clear();
      expect(NodeCredentials.deviceToken, '');
    });

    // Left in prefs, the previous account's credential would come back on the
    // next launch and file this phone's uploads under that account.
    test('sign-out also drops the stored credential', () async {
      await NodeCredentials.saveDeviceToken('device-tok');

      await AuthService().logout();
      NodeCredentials.resetForTest(); // an app restart
      expect(await NodeCredentials.loadDeviceToken(), '');
    });

    test('reads empty when none was ever issued', () async {
      expect(await NodeCredentials.loadDeviceToken(), '');
    });
  });
}
