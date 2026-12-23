import 'dart:convert';

import 'package:crypto/crypto.dart';

/// Canonical JSON: map keys sorted (String.compareTo), no whitespace, lists in
/// order, strings/ints/bools/null via jsonEncode. Doubles and non-String map
/// keys throw ArgumentError.
///
/// The node never recomputes it; it only has to be the same for the same
/// record on every run, whatever order the plugin filled the maps in.
String canonicalJson(Object? value) {
  final out = StringBuffer();
  _writeCanonical(out, value);
  return out.toString();
}

void _writeCanonical(StringBuffer out, Object? value) {
  if (value == null || value is String || value is bool || value is int) {
    out.write(jsonEncode(value));
  } else if (value is Map) {
    final keys = <String>[];
    for (final k in value.keys) {
      if (k is! String) {
        throw ArgumentError.value(k, 'key', 'map keys must be strings');
      }
      keys.add(k);
    }
    keys.sort();
    out.write('{');
    for (var i = 0; i < keys.length; i++) {
      if (i > 0) out.write(',');
      out.write(jsonEncode(keys[i]));
      out.write(':');
      _writeCanonical(out, value[keys[i]]);
    }
    out.write('}');
  } else if (value is List) {
    out.write('[');
    for (var i = 0; i < value.length; i++) {
      if (i > 0) out.write(',');
      _writeCanonical(out, value[i]);
    }
    out.write(']');
  } else {
    throw ArgumentError.value(
        value, 'value', 'not canonical JSON (${value.runtimeType})');
  }
}

/// sha256 (lowercase hex) of canonicalJson(fields without 'fp').
String fingerprintOf(Map<String, Object?> fields) => sha256
    .convert(utf8.encode(canonicalJson(Map.of(fields)..remove('fp'))))
    .toString();
