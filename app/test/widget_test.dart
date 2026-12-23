import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/main.dart';

void main() {
  testWidgets('App starts', (tester) async {
    await tester.pumpWidget(const RWCApp());
  });
}
