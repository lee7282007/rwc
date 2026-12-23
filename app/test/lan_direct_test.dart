import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_service.dart';

void main() {
  group('isLanHttpUrl', () {
    test('matches private LAN http addresses', () {
      expect(isLanHttpUrl('http://192.168.1.12:18081'), isTrue);
      expect(isLanHttpUrl('http://10.0.0.5:18081'), isTrue);
      expect(isLanHttpUrl('http://172.16.4.9:18081'), isTrue);
      expect(isLanHttpUrl('http://172.31.255.1:18081'), isTrue);
    });

    test('rejects relay, loopback, public and https', () {
      expect(isLanHttpUrl('https://registry.example.com'), isFalse);
      expect(isLanHttpUrl('http://127.0.0.1:57288'), isFalse);
      expect(isLanHttpUrl('http://8.8.8.8:18081'), isFalse);
      expect(isLanHttpUrl('http://172.32.0.1:18081'), isFalse); // outside 16-31
      expect(isLanHttpUrl('https://192.168.1.12:18081'), isFalse); // https
    });
  });
}
