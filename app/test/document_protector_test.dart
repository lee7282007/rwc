import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/document_protector.dart';

// The rule set that decides which photos are never freed from the phone.
// Recognised text comes in noisy — line breaks in odd places, spaces inside
// numbers — so the tests feed it the way Vision actually returns it.
void main() {
  test('an ID card is recognised by its printed title', () {
    expect(classifyDocumentText('中华人民共和国\n居民身份证\n签发机关 北京市公安局'),
        DocumentKind.idCard);
    expect(classifyDocumentText('姓名 张三\n性别 男\n公民身份号码\n11010519491231002X'),
        DocumentKind.idCard);
  });

  test('an ID number alone is enough when its check digit validates', () {
    // 11010519491231002X is the specimen number from the standard.
    expect(classifyDocumentText('1101051949 1231 002X'), DocumentKind.idCard);
    // Same digits with the check digit wrong: just a number.
    expect(classifyDocumentText('110105194912310021'), isNull);
  });

  test('passports and licences', () {
    expect(
        classifyDocumentText('中华人民共和国\n护照\nPASSPORT'), DocumentKind.passport);
    expect(classifyDocumentText('PASSPORT\nUnited States of America'),
        DocumentKind.passport);
    expect(
        classifyDocumentText('中华人民共和国机动车驾驶证\n证号'), DocumentKind.driverLicense);
    expect(classifyDocumentText('DRIVER LICENSE\nCALIFORNIA'),
        DocumentKind.driverLicense);
  });

  test('a bank card needs both a bank word and a card number that validates',
      () {
    // 4111 1111 1111 1111 is the classic Luhn-valid test number.
    expect(classifyDocumentText('中国工商银行\n4111 1111 1111 1111\n借记卡'),
        DocumentKind.bankCard);
    expect(classifyDocumentText('UnionPay\n6222 0212 3456 7890 123'), isNull,
        reason: 'that number does not pass Luhn');
    expect(classifyDocumentText('4111 1111 1111 1111'), isNull,
        reason: 'a bare number could be anything');
    expect(classifyDocumentText('银行卡'), isNull,
        reason: 'the word alone appears on posters and screenshots');
  });

  test('ordinary text is not a document', () {
    expect(classifyDocumentText(null), isNull);
    expect(classifyDocumentText(''), isNull);
    expect(classifyDocumentText('今天天气不错\n周末去爬山'), isNull);
    expect(classifyDocumentText('订单号 20240601123456789'), isNull);
  });

  test('an ID card wins over other words on the same photo', () {
    // A phone screenshot of a bank app showing the ID number field.
    expect(
        classifyDocumentText('中国银行\n身份证 11010519491231002X\n4111111111111111'),
        DocumentKind.idCard);
  });

  test('kinds round-trip through their stored name', () {
    for (final k in DocumentKind.values) {
      expect(DocumentKind.fromName(k.name), k);
    }
    expect(DocumentKind.fromName(''), isNull);
    expect(DocumentKind.fromName(null), isNull);
  });
}
