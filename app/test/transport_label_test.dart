import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/p2p_transport.dart';

void main() {
  test('transport label is product copy only', () {
    expect(transportLabel(p2pActive: true), '直连');
    expect(transportLabel(p2pActive: false), '中转');
  });
}
