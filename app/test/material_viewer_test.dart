import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/widgets/material_viewer.dart';
import 'package:rwc_app/services/api_service.dart';

void main() {
  test('waiting for a playable version stops when nobody waits', () async {
    final api = _Converting();
    final seen = <int>[];
    await waitForMaterial(api, 1, seen.add,
        stopped: () => false, every: Duration.zero);
    expect(seen, [0, 50]);
    api.left = [10, 20, null];
    await waitForMaterial(api, 1, seen.add,
        stopped: () => seen.length > 2, every: Duration.zero);
    expect(seen, [0, 50, 10]);
  });
}

class _Converting extends ApiService {
  _Converting() : super('http://127.0.0.1:1');
  List<int?> left = [0, 50, null];

  @override
  Future<int?> materialPlayPercent(int id) async => left.removeAt(0);
}
