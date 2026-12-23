import 'dart:io';

import 'mesh_models.dart';

/// Starts a program and reports its exit code, or null while it is still
/// running after [wait] (a viewer that stayed open).
typedef StartViewer = Future<int?> Function(String exe, List<String> args);

Future<int?> _start(String exe, List<String> args) async {
  final p = await Process.start(exe, args);
  // Nothing reads the viewer's output; let it go so it never blocks.
  p.stdout.drain<void>();
  p.stderr.drain<void>();
  return p.exitCode
      .then<int?>((c) => c)
      .timeout(const Duration(seconds: 3), onTimeout: () => null);
}

/// The command that opens RustDesk here on a session: the far side's
/// RustDesk, offered on a 127.0.0.1 port, with the password rwc set
/// on it.
List<String> desktopViewerCommand(MeshDesktopSession s) =>
    [s.viewer, '--connect', s.address, '--password', s.password];

/// Opens RustDesk on a session. False when it is not on this computer or
/// did not start; the caller then shows the address.
Future<bool> openDesktopViewer(MeshDesktopSession s,
    {StartViewer? start}) async {
  if (s.viewer.isEmpty) return false;
  final cmd = desktopViewerCommand(s);
  try {
    final code = await (start ?? _start)(cmd.first, cmd.sublist(1));
    return code == null || code == 0;
  } catch (_) {
    return false;
  }
}

/// Opens a Mac's 系统设置 › 隐私与安全性 at [pane], e.g.
/// Privacy_ScreenCapture or Privacy_Accessibility.
Future<void> openPrivacySettings(String pane) async {
  try {
    await Process.run('open',
        ['x-apple.systempreferences:com.apple.preference.security?$pane']);
  } catch (_) {}
}
