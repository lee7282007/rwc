import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/connection_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  test('saveSelectedServer stores server node id and internal service endpoint',
      () async {
    final conn = ConnectionService();

    await conn.saveSelectedServer(
      instanceId: 'server-node-id',
      serverIP: '192.168.1.7',
      servicePort: 18081,
    );

    expect(await conn.getInstanceId(), 'server-node-id');
    expect(await conn.getPairedServerIP(), '192.168.1.7');
    expect(await conn.getSavedServer(), 'http://192.168.1.7:18081');
  });

  test('buildServerUrl uses HTTPS for the public 443 endpoint', () {
    expect(
      ConnectionService.buildServerUrl('registry.example.com',
          servicePort: 443),
      'https://registry.example.com',
    );
    expect(
      ConnectionService.buildServerUrl('203.0.113.10:18080'),
      'http://203.0.113.10:18080',
    );
  });

  test('legacy public endpoint migrates to HTTPS domain', () async {
    SharedPreferences.setMockInitialValues({
      'paired_server_ip': '203.0.113.10',
      'paired_server_port': 18080,
      'server_url': 'http://203.0.113.10:18080',
    });

    final conn = ConnectionService();

    expect(await conn.getPairedServerIP(), 'registry.example.com');
    expect(await conn.getPairedServerPort(), 443);
    expect(await conn.getSavedServer(), 'https://registry.example.com');
  });
}
