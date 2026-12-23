import 'package:flutter/material.dart';

import '../theme/pb_theme.dart';

/// The dot that pulses while a conversation runs, as in the Claude Code
/// desktop app. Still when animations are turned off.
class PulseDot extends StatefulWidget {
  const PulseDot({super.key});

  @override
  State<PulseDot> createState() => _PulseDotState();
}

class _PulseDotState extends State<PulseDot>
    with SingleTickerProviderStateMixin {
  late final AnimationController _c = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 900),
  );

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.maybeDisableAnimationsOf(context) ?? false) {
      _c.value = 1;
    } else if (!_c.isAnimating) {
      _c.repeat(reverse: true);
    }
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => FadeTransition(
        opacity: Tween<double>(begin: 0.25, end: 1).animate(_c),
        child: Container(
          width: 8,
          height: 8,
          decoration: const BoxDecoration(
            color: PbColors.amber,
            shape: BoxShape.circle,
          ),
        ),
      );
}
