import 'package:flutter/material.dart';

import '../dispatch/dispatch_screen.dart';
import '../projects/phone_projects_screen.dart';

/// 工作 tab's top: 调度助手, then the 项目, as on the desktop. Conversations
/// are reached through their project; the AI tools on the computers and
/// their Claude accounts are under 我的.
class AgentThreadsSection extends StatelessWidget {
  const AgentThreadsSection({super.key, this.longPoll = true});

  /// Off in tests: fetch once instead of holding a request open.
  final bool longPoll;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // 调度助手: say it once, it goes to the right computer.
          DispatchEntry(longPoll: longPoll),
          PhoneProjectsSection(longPoll: longPoll),
        ],
      ),
    );
  }
}
