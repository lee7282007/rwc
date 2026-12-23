import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/projects/project_models.dart';
import 'package:rwc_app/projects/projects_client.dart';
import 'package:rwc_app/screens/nodes_screen.dart';

class _Hosts implements ProjectsApi {
  @override
  Future<List<ProjectHost>> hosts() async => const [
        ProjectHost(
            nodeId: '',
            name: 'home-mac-mini.pb',
            role: 'primary',
            online: true,
            self: true),
        ProjectHost(nodeId: 'b', name: 'desktop-pc.pb', online: true),
        ProjectHost(nodeId: 'c', name: 'lee.pb', online: false),
        ProjectHost(nodeId: 'd', name: 'linux-desktop.pb', online: true),
      ];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  testWidgets('我的 › 节点 lists every host on 主机互联, then the backup targets',
      (tester) async {
    await tester.binding.setSurfaceSize(const Size(390, 844));
    var picked = 0;
    await tester.pumpWidget(MaterialApp(
      home: NodesListScreen(
        api: _Hosts(),
        backupTargets: (context, changed) => TextButton(
          key: const ValueKey('target'),
          onPressed: () {
            picked++;
            changed();
          },
          child: const Text('mac mini'),
        ),
      ),
    ));
    await tester.pumpAndSettle();

    expect(find.text('主机互联 · 4 台，3 台在线'), findsOneWidget);
    for (final n in [
      'home-mac-mini.pb',
      'desktop-pc.pb',
      'lee.pb',
      'linux-desktop.pb'
    ]) {
      expect(find.byKey(ValueKey('mesh-host-$n')), findsOneWidget);
    }
    expect(find.text('主节点 · 主要备份 · 手机连的就是它'), findsOneWidget);
    expect(find.text('离线'), findsOneWidget);
    // 主节点 first, the offline one last.
    final mac = tester.getTopLeft(find.text('home-mac-mini.pb')).dy;
    final lee = tester.getTopLeft(find.text('lee.pb')).dy;
    final linuxbox = tester.getTopLeft(find.text('linux-desktop.pb')).dy;
    expect(mac < linuxbox && linuxbox < lee, isTrue);

    expect(find.text('手机备份到'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('target')));
    await tester.pump();
    expect(picked, 1);
  });
}
