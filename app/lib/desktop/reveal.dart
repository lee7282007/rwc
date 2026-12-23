import 'dart:io';

import 'package:path/path.dart' as p;

/// The command that shows [path] selected in the system file manager.
///
/// Linux file managers have no common "select this file" switch, so there the
/// containing folder opens instead.
(String, List<String>) revealCommand(String path, {String? os}) {
  switch (os ?? Platform.operatingSystem) {
    case 'macos':
      return ('open', ['-R', path]);
    case 'windows':
      return ('explorer', ['/select,$path']);
    default:
      return ('xdg-open', [p.dirname(path)]);
  }
}

/// The command that opens [dir] in the system file manager.
(String, List<String>) openFolderCommand(String dir, {String? os}) {
  switch (os ?? Platform.operatingSystem) {
    case 'macos':
      return ('open', [dir]);
    case 'windows':
      return ('explorer', [dir]);
    default:
      return ('xdg-open', [dir]);
  }
}

Future<void> revealInFileManager(String path) async {
  final (exe, args) = revealCommand(path);
  await Process.run(exe, args);
}

Future<void> openFolder(String dir) async {
  final (exe, args) = openFolderCommand(dir);
  await Process.run(exe, args);
}

/// What the reveal action is called on this platform.
String revealLabel({String? os}) {
  switch (os ?? Platform.operatingSystem) {
    case 'macos':
      return '在访达中显示';
    case 'windows':
      return '在资源管理器中显示';
    default:
      return '打开所在文件夹';
  }
}
