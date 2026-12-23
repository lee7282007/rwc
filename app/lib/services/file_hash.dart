import 'dart:io';
import 'dart:isolate';

import 'package:crypto/crypto.dart';

/// SHA256 of a file, computed on a separate isolate.
///
/// Every asset is hashed in full before it uploads. Done on the UI isolate,
/// as it used to be, a few-hundred-MB video meant seconds of dropped frames
/// on every file — the single biggest reason backup made the phone feel slow.
/// The hash itself is unchanged; only where it runs.
Future<String> sha256OfFile(String path) => Isolate.run(() => _hash(path));

Future<String> _hash(String path) async {
  final sink = _DigestSink();
  final input = sha256.startChunkedConversion(sink);
  await for (final chunk in File(path).openRead()) {
    input.add(chunk);
  }
  input.close();
  return sink.value.toString();
}

class _DigestSink implements Sink<Digest> {
  late Digest value;
  @override
  void add(Digest data) => value = data;
  @override
  void close() {}
}
