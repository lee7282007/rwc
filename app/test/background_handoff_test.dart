import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/screens/home_screen.dart';

void main() {
  group('homeShouldHandOffToBackgroundQueue', () {
    test('hands off a P2P (loopback) run when backgrounded', () {
      expect(
        homeShouldHandOffToBackgroundQueue(
          state: AppLifecycleState.paused,
          backupEnabled: true,
          serverUrl: 'http://127.0.0.1:60821',
        ),
        isTrue,
      );
    });

    test('hands off a LAN-direct run too — unreachable once suspended', () {
      // Regression: this returned false, so an overnight lock on Wi-Fi handed
      // over nothing and backup stalled until the app was reopened.
      expect(
        homeShouldHandOffToBackgroundQueue(
          state: AppLifecycleState.paused,
          backupEnabled: true,
          serverUrl: 'http://192.168.1.12:18081',
        ),
        isTrue,
      );
    });

    test('leaves a relay run alone — it already feeds the native queue', () {
      expect(
        homeShouldHandOffToBackgroundQueue(
          state: AppLifecycleState.paused,
          backupEnabled: true,
          serverUrl: 'https://registry.example.com',
        ),
        isFalse,
      );
    });

    test('only on paused, not on resumed/inactive', () {
      for (final state in [
        AppLifecycleState.resumed,
        AppLifecycleState.inactive,
      ]) {
        expect(
          homeShouldHandOffToBackgroundQueue(
            state: state,
            backupEnabled: true,
            serverUrl: 'http://127.0.0.1:60821',
          ),
          isFalse,
          reason: '$state must not trigger a handoff',
        );
      }
    });

    test('no handoff when backup is off or no server', () {
      expect(
        homeShouldHandOffToBackgroundQueue(
          state: AppLifecycleState.paused,
          backupEnabled: false,
          serverUrl: 'http://127.0.0.1:60821',
        ),
        isFalse,
      );
      expect(
        homeShouldHandOffToBackgroundQueue(
          state: AppLifecycleState.paused,
          backupEnabled: true,
          serverUrl: null,
        ),
        isFalse,
      );
    });
  });
}
