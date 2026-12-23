import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:rwc_app/screens/nodes_screen.dart';
import 'package:rwc_app/services/registry_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

class CapturingClient extends http.BaseClient {
  http.BaseRequest? request;
  String? body;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    this.request = request;
    if (request is http.Request) body = request.body;
    return http.StreamedResponse(
      Stream.value(utf8.encode('{}')),
      200,
      headers: {'content-type': 'application/json'},
    );
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  test('reportIP posts authenticated phone node IP to registry', () async {
    SharedPreferences.setMockInitialValues({
      'auth_access_token': 'access-token',
    });
    final client = CapturingClient();
    final service = RegistryService(
      baseUrl: 'http://registry.test',
      client: client,
    );

    await service.reportIP(
      nodeId: 'phone-node-id',
      nodeAddress: '192.168.1.9',
    );

    final request = client.request!;
    expect(request.method, 'POST');
    expect(request.url.path, '/api/report-ip');
    expect(request.headers['Authorization'], 'Bearer access-token');

    expect(jsonDecode(client.body!), {
      'node_id': 'phone-node-id',
      'node_address': '192.168.1.9',
    });
  });

  test('heartbeat posts authenticated node id to registry', () async {
    SharedPreferences.setMockInitialValues({
      'auth_access_token': 'access-token',
    });
    final client = CapturingClient();
    final service = RegistryService(
      baseUrl: 'http://registry.test',
      client: client,
    );

    await service.heartbeat('phone-node-id');

    final request = client.request!;
    expect(request.method, 'POST');
    expect(request.url.path, '/api/heartbeat');
    expect(request.headers['Authorization'], 'Bearer access-token');
    expect(jsonDecode(client.body!), {'node_id': 'phone-node-id'});
  });

  test('selectPairedServer prefers matching server node id over stale IP', () {
    final selected = RegistryService.selectPairedServer(
      [
        ServerNode(
          nodeId: 'server-node-id',
          nodeName: 'macOS',
          platform: 'darwin',
          nodeAddress: '192.168.1.10',
        ),
        ServerNode(
          nodeId: 'old-node',
          nodeName: 'old',
          platform: 'windows',
          nodeAddress: '192.168.1.7',
        ),
      ],
      pairedIP: '192.168.1.7',
      instanceId: 'server-node-id',
    );

    expect(selected?.nodeAddress, '192.168.1.10');
  });

  test('ServerNode parses service port and builds internal base URL', () {
    final node = ServerNode.fromJson({
      'node_id': 'server-node-id',
      'node_name': 'macOS',
      'platform': 'darwin',
      'node_address': '192.168.1.7',
      'service_port': 18081,
    });

    expect(node.servicePort, 18081);
    expect(node.baseUrl, 'http://192.168.1.7:18081');
  });

  test('nodesVisibleNodes keeps backup server and current phone only', () {
    final now = DateTime.now();
    final visible = nodesVisibleNodes(
      [
        RegistryNode(
          nodeId: 'server-1',
          nodeName: 'home-mac-mini.local',
          nodeType: 'server',
          platform: 'darwin',
          nodeAddress: '100.64.0.7',
          servicePort: 18081,
          backupEnabled: true,
          lastSeen: now,
        ),
        RegistryNode(
          nodeId: 'current-phone',
          nodeName: 'renwocun-ios',
          nodeType: 'phone',
          platform: 'ios',
          nodeAddress: '',
          lastSeen: now.subtract(const Duration(days: 2)),
        ),
        RegistryNode(
          nodeId: 'old-phone',
          nodeName: '任我存 iPhone',
          nodeType: 'phone',
          platform: 'ios',
          nodeAddress: '',
          lastSeen: now.subtract(const Duration(days: 2)),
        ),
      ],
      currentNodeId: 'current-phone',
    );

    expect(visible.map((node) => node.nodeId), [
      'current-phone',
      'server-1',
    ]);
  });

  test('nodesIsOnline treats current phone as online', () {
    final staleCurrent = RegistryNode(
      nodeId: 'current-phone',
      nodeName: 'renwocun-ios',
      nodeType: 'phone',
      platform: 'ios',
      nodeAddress: '',
      lastSeen: DateTime.now().subtract(const Duration(days: 2)),
    );
    final staleOther = RegistryNode(
      nodeId: 'old-phone',
      nodeName: '任我存 iPhone',
      nodeType: 'phone',
      platform: 'ios',
      nodeAddress: '',
      lastSeen: DateTime.now().subtract(const Duration(days: 2)),
    );

    expect(nodesIsOnline(staleCurrent, currentNodeId: 'current-phone'), isTrue);
    expect(nodesIsOnline(staleOther, currentNodeId: 'current-phone'), isFalse);
  });

  test('nodesCanBackupTo marks reachable desktop server nodes only', () {
    expect(
      nodesCanBackupTo(RegistryNode(
        nodeId: 'server-1',
        nodeName: 'mac',
        nodeType: 'server',
        platform: 'darwin',
        nodeAddress: '100.64.0.7',
        backupEnabled: true,
      )),
      isTrue,
    );
    expect(
      nodesCanBackupTo(RegistryNode(
        nodeId: 'server-off',
        nodeName: 'mac',
        nodeType: 'server',
        platform: 'darwin',
        nodeAddress: '100.64.0.7',
        backupEnabled: false,
      )),
      isFalse,
    );
    expect(
      nodesCanBackupTo(RegistryNode(
        nodeId: 'phone-1',
        nodeName: 'phone',
        nodeType: 'phone',
        platform: 'ios',
        nodeAddress: '100.64.0.8',
        backupEnabled: true,
      )),
      isFalse,
    );
  });
}
