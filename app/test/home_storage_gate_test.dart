import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/screens/home_screen.dart';

// 移动硬盘状态提醒 on the phone: a backup run waits while the node's data
// drive cannot take one, and starts again on its own once the node says the
// drive is fine.

void main() {
  const blocking = ['missing', 'read_only', 'unwritable', 'full'];

  test('no run starts while the drive blocks backup', () {
    for (final state in blocking) {
      expect(homeMayStartBackup(nodeStorageState: state), isFalse,
          reason: state);
    }
  });

  test('a run may start when the drive is fine, low on space or unknown', () {
    for (final state in ['ok', 'low_space', 'unknown', null]) {
      expect(homeMayStartBackup(nodeStorageState: state), isTrue,
          reason: '$state');
    }
  });

  group('homeShouldResumeAfterStorageCheck', () {
    bool resume({
      bool wasBlocked = true,
      String? state = 'ok',
      bool backupEnabled = true,
      bool serverOnline = true,
      bool running = false,
      String? serverUrl = 'https://relay.example:4431',
    }) =>
        homeShouldResumeAfterStorageCheck(
          wasBlocked: wasBlocked,
          nodeStorageState: state,
          backupEnabled: backupEnabled,
          serverOnline: serverOnline,
          isAnyBackupRunning: running,
          serverUrl: serverUrl,
        );

    test('resumes once the drive that blocked is fine again', () {
      expect(resume(), isTrue);
      expect(resume(state: 'low_space'), isTrue);
      expect(resume(state: null), isTrue,
          reason: 'a node that no longer reports its drive blocks nothing');
    });

    test('not when the drive was not blocking before the check', () {
      expect(resume(wasBlocked: false), isFalse);
    });

    test('not while the drive still blocks', () {
      for (final state in blocking) {
        expect(resume(state: state), isFalse, reason: state);
      }
    });

    test('not when a start is not otherwise due', () {
      expect(resume(running: true), isFalse);
      expect(resume(serverOnline: false), isFalse);
      expect(resume(backupEnabled: false), isFalse);
      expect(resume(serverUrl: null), isFalse);
      expect(resume(serverUrl: ''), isFalse);
    });
  });
}
