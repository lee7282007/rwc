import 'dart:io';

import 'package:path/path.dart' as p;
import 'package:shared_preferences/shared_preferences.dart';

/// Runs launchctl; injectable so tests never touch the user's launchd.
typedef LaunchctlRunner = Future<void> Function(List<String> args);

/// Starts the app at login, and relaunches it if it crashes, on macOS.
///
/// The app hosts the storage node, so when it isn't running nobody's phone can
/// back up. Nothing started it after a reboot — one reboot left the node down
/// for five days — and nothing brought it back after a crash.
///
/// A LaunchAgent covers both: `RunAtLoad` starts it at login, and `KeepAlive`
/// with `SuccessfulExit = false` relaunches it only when it dies abnormally. A
/// deliberate ⌘Q exits cleanly and stays quit.
class LoginLauncher {
  LoginLauncher({
    required this.home,
    required this.executable,
    LaunchctlRunner? launchctl,
  }) : _launchctl = launchctl ?? _runLaunchctl;

  /// The launcher for the app that is running right now.
  factory LoginLauncher.forCurrentApp() => LoginLauncher(
        home: Platform.environment['HOME'] ?? '',
        executable: Platform.resolvedExecutable,
      );

  static const label = 'com.rwc.node';
  static const _initializedKey = 'launch_at_login_initialized';

  static bool get supported => Platform.isMacOS;

  final String home;
  final String executable;
  final LaunchctlRunner _launchctl;

  File get plistFile =>
      File(p.join(home, 'Library', 'LaunchAgents', '$label.plist'));

  Future<bool> isEnabled() => plistFile.exists();

  Future<void> enable() async {
    await plistFile.parent.create(recursive: true);
    await plistFile.writeAsString(plistFor(executable), flush: true);
  }

  Future<void> disable() async {
    if (await plistFile.exists()) await plistFile.delete();
    // Also stop launchd from relaunching this session, if it had loaded it.
    final uid = await _currentUid();
    if (uid != null) await _launchctl(['bootout', 'gui/$uid/$label']);
  }

  /// Called at every launch. Turns the launcher on the first time the app runs
  /// — a storage node that doesn't survive a reboot isn't much of one — while
  /// leaving it alone once the user has made a choice, and keeps the path
  /// current if the app has been moved since.
  Future<void> syncOnStartup(SharedPreferences prefs) async {
    if (!(prefs.getBool(_initializedKey) ?? false)) {
      await enable();
      await prefs.setBool(_initializedKey, true);
      return;
    }
    if (await isEnabled() &&
        !(await plistFile.readAsString()).contains(_xmlEscape(executable))) {
      await enable();
    }
  }

  /// Records a choice made in settings, so startup won't override it.
  Future<void> setEnabled(bool enabled, SharedPreferences prefs) async {
    await prefs.setBool(_initializedKey, true);
    enabled ? await enable() : await disable();
  }

  static String plistFor(String executable) => '''
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>$label</string>
  <key>ProgramArguments</key>
  <array>
    <string>${_xmlEscape(executable)}</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>30</integer>
  <key>ProcessType</key>
  <string>Interactive</string>
  <key>LimitLoadToSessionType</key>
  <string>Aqua</string>
</dict>
</plist>
''';

  static String _xmlEscape(String s) => s
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;');

  static Future<String?> _currentUid() async {
    try {
      final r = await Process.run('id', ['-u']);
      final uid = (r.stdout as String).trim();
      return uid.isEmpty ? null : uid;
    } catch (_) {
      return null;
    }
  }

  static Future<void> _runLaunchctl(List<String> args) async {
    try {
      await Process.run('launchctl', args);
    } catch (_) {
      // Not loaded, or launchctl unavailable: nothing to stop.
    }
  }
}
