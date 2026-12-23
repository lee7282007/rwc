import 'package:flutter/foundation.dart';

/// The storage node URL HomeScreen is using right now (LAN, P2P loopback or
/// relay); null until one is resolved.
class CurrentNode {
  static final ValueNotifier<String?> url = ValueNotifier<String?>(null);
}
