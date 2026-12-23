import 'package:shared_preferences/shared_preferences.dart';

/// 「在时间线显示共享给我的照片」: whether photos in albums shared with this
/// account join its own on the timeline. On unless turned off; a node with
/// nothing shared, or one too old to know the option, lists the same either
/// way.
class SharedPhotosPref {
  static const key = 'timeline_include_shared';

  static Future<bool> load() async =>
      (await SharedPreferences.getInstance()).getBool(key) ?? true;

  static Future<void> save(bool on) async =>
      (await SharedPreferences.getInstance()).setBool(key, on);
}
