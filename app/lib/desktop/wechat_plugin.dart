import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

/// The 微信 plugin: WeChat support that is not in the main install package.
/// Its folder holds `manifest.json` and the helpers it names; for now only
/// `helpers.keys`, the tool that fetches WeChat's database keys again after
/// WeChat is reinstalled (重新获取密钥). The app never ships that helper.
///
/// ```
/// ~/Library/Application Support/RWC/plugins/wechat/
///   manifest.json
///   bin/rwc-wxkey
/// ```
class WechatPlugin {
  const WechatPlugin({
    required this.root,
    required this.keysHelper,
    this.version = '',
  });

  /// The plugin folder.
  final String root;

  /// The absolute path of the key helper, inside [root].
  final String keysHelper;

  /// The manifest's version, or '' when it gives none.
  final String version;

  /// The plugin folder under [home] (the user's home by default).
  static String defaultRoot({String? home}) => p.join(
        home ?? Platform.environment['HOME'] ?? '',
        'Library',
        'Application Support',
        'RWC',
        'plugins',
        'wechat',
      );

  /// The installed plugin, or null. It counts as installed when
  /// `manifest.json` parses, its `id` is `wechat`, and `helpers.keys` names
  /// an executable regular file inside the folder. A symlink anywhere on the
  /// way, an absolute path or one with `..` is refused, so the folder alone
  /// decides what runs.
  static Future<WechatPlugin?> detect({String? root}) async {
    final dir = root ?? defaultRoot();
    try {
      final manifestPath = p.join(dir, 'manifest.json');
      if (await FileSystemEntity.type(manifestPath, followLinks: false) !=
          FileSystemEntityType.file) {
        return null;
      }
      final doc = jsonDecode(await File(manifestPath).readAsString());
      if (doc is! Map || doc['id'] != 'wechat') return null;
      final helpers = doc['helpers'];
      final rel = helpers is Map ? helpers['keys'] : null;
      if (rel is! String || rel.isEmpty) return null;
      final helper = await _insideFolder(dir, rel);
      if (helper == null) return null;
      final version = doc['version'];
      return WechatPlugin(
        root: dir,
        keysHelper: helper,
        version: version is String ? version : '',
      );
    } catch (_) {
      // Unreadable or malformed: not installed.
      return null;
    }
  }

  /// The absolute path of [rel] under [dir] when it is an executable regular
  /// file reached without a symlink, or null.
  static Future<String?> _insideFolder(String dir, String rel) async {
    if (p.isAbsolute(rel) || rel.contains('\\')) return null;
    final parts = p.posix.split(rel);
    if (parts.any((s) => s == '..' || s == '.' || s.isEmpty)) return null;
    var path = dir;
    for (var i = 0; i < parts.length; i++) {
      path = p.join(path, parts[i]);
      final type = await FileSystemEntity.type(path, followLinks: false);
      final last = i == parts.length - 1;
      if (type !=
          (last ? FileSystemEntityType.file : FileSystemEntityType.directory)) {
        return null;
      }
    }
    final stat = await File(path).stat();
    if (stat.mode & 0x49 == 0) return null; // no x bit (0111)
    return path;
  }
}
