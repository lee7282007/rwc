/// Decides whether a photo's text marks it as a personal document worth
/// keeping on the phone.
///
/// The text comes from the platform's recogniser (Vision on iOS). Keywords do
/// most of the work; numbers are only trusted when they validate — the
/// check digit for an ID number, Luhn for a card — so a random string of
/// digits in a screenshot doesn't lock a photo to the phone for ever.
enum DocumentKind {
  idCard('身份证'),
  passport('护照'),
  driverLicense('驾驶证'),
  bankCard('银行卡');

  const DocumentKind(this.label);
  final String label;

  static DocumentKind? fromName(String? name) {
    for (final k in values) {
      if (k.name == name) return k;
    }
    return null;
  }
}

DocumentKind? classifyDocumentText(String? text) {
  if (text == null || text.trim().isEmpty) return null;
  final t = text;
  final compact = t.replaceAll(RegExp(r'[\s\-]'), '');
  final lower = t.toLowerCase();

  if (_hasAny(t, const ['居民身份证', '公民身份号码', '身份证']) ||
      _hasValidIdNumber(compact)) {
    return DocumentKind.idCard;
  }
  if (_hasAny(t, const ['护照']) || lower.contains('passport')) {
    return DocumentKind.passport;
  }
  if (_hasAny(t, const ['驾驶证', '机动车驾驶']) ||
      lower.contains('driving licen') ||
      lower.contains("driver's licen") ||
      lower.contains('driver licen')) {
    return DocumentKind.driverLicense;
  }
  final bankWords = _hasAny(t, const ['银联', '借记卡', '信用卡', '储蓄卡', '银行卡']) ||
      lower.contains('unionpay') ||
      RegExp(r'银行').hasMatch(t);
  if (bankWords && _hasLuhnCardNumber(compact)) {
    return DocumentKind.bankCard;
  }
  return null;
}

bool _hasAny(String text, List<String> words) =>
    words.any((w) => text.contains(w));

/// A PRC ID number: 17 digits plus a mod-11 check digit (GB 11643).
bool _hasValidIdNumber(String compact) {
  const weights = [7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2];
  const checks = ['1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'];
  for (final m in RegExp(r'\d{17}[\dXx]').allMatches(compact)) {
    final s = m.group(0)!;
    var sum = 0;
    for (var i = 0; i < 17; i++) {
      sum += (s.codeUnitAt(i) - 48) * weights[i];
    }
    if (checks[sum % 11] == s[17].toUpperCase()) return true;
  }
  return false;
}

/// A 16–19 digit run that passes Luhn, as every payment card number does.
bool _hasLuhnCardNumber(String compact) {
  for (final m in RegExp(r'\d{16,19}').allMatches(compact)) {
    final s = m.group(0)!;
    var sum = 0;
    var double = false;
    for (var i = s.length - 1; i >= 0; i--) {
      var d = s.codeUnitAt(i) - 48;
      if (double) {
        d *= 2;
        if (d > 9) d -= 9;
      }
      sum += d;
      double = !double;
    }
    if (sum % 10 == 0) return true;
  }
  return false;
}
