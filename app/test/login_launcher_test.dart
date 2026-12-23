import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/login_launcher.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  late Directory home;
  late List<List<String>> launchctlCalls;

  LoginLauncher launcher(
          {String exe = '/Applications/RWC.app/Contents/MacOS/rwc_app'}) =>
      LoginLauncher(
        home: home.path,
        executable: exe,
        launchctl: (args) async => launchctlCalls.add(args),
      );

  setUp(() {
    home = Directory.systemTemp.createTempSync('login_launcher_test');
    launchctlCalls = [];
    SharedPreferences.setMockInitialValues({});
  });
  tearDown(() => home.deleteSync(recursive: true));

  test(
      'writes a LaunchAgent that starts at login and relaunches only on a crash',
      () async {
    final l = launcher();
    await l.enable();

    final plist = await l.plistFile.readAsString();
    expect(
        l.plistFile.path, endsWith('Library/LaunchAgents/com.rwc.node.plist'));
    expect(
        plist,
        contains(
            '<string>/Applications/RWC.app/Contents/MacOS/rwc_app</string>'));
    expect(plist, contains('<key>RunAtLoad</key>\n  <true/>'));
    // SuccessfulExit=false: a deliberate quit stays quit, a crash comes back.
    expect(plist, contains('<key>SuccessfulExit</key>\n    <false/>'));
    expect(await l.isEnabled(), isTrue);
  });

  test('the generated plist is valid for launchd', () async {
    if (!Platform.isMacOS) return;
    final l = launcher(
        exe: '/Users/me/Apps & Tools/Photo<Box>.app/Contents/MacOS/rwc_app');
    await l.enable();

    final lint = await Process.run('plutil', ['-lint', l.plistFile.path]);
    expect(lint.exitCode, 0, reason: '${lint.stdout}${lint.stderr}');
  });

  test('disabling removes the agent and stops launchd relaunching it',
      () async {
    final l = launcher();
    await l.enable();
    await l.disable();

    expect(await l.isEnabled(), isFalse);
    expect(launchctlCalls.single.first, 'bootout');
    expect(launchctlCalls.single.last, endsWith('/com.rwc.node'));
  });

  test('turns itself on the first time the app runs', () async {
    final prefs = await SharedPreferences.getInstance();
    await launcher().syncOnStartup(prefs);

    expect(await launcher().isEnabled(), isTrue);
  });

  // Once someone has switched it off, a later launch must not switch it back.
  test('respects a user who turned it off', () async {
    final prefs = await SharedPreferences.getInstance();
    await launcher().syncOnStartup(prefs);
    await launcher().setEnabled(false, prefs);

    await launcher().syncOnStartup(prefs);

    expect(await launcher().isEnabled(), isFalse);
  });

  test('follows the app when it has been moved', () async {
    final prefs = await SharedPreferences.getInstance();
    await launcher(exe: '/old/place/rwc_app').syncOnStartup(prefs);

    final moved = launcher(exe: '/new/place/rwc_app');
    await moved.syncOnStartup(prefs);

    final plist = await moved.plistFile.readAsString();
    expect(plist, contains('/new/place/rwc_app'));
    expect(plist, isNot(contains('/old/place/rwc_app')));
  });
}
