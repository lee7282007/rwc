import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/p2p_proxy.dart';

/// 内存回环流:send 进来的字节原样回吐给 onData(echo)。
class _EchoStream extends P2pStream {
  bool closed = false;

  @override
  Future<void> send(Uint8List data) async {
    onData?.call(data);
  }

  @override
  Future<void> close() async {
    closed = true;
    onDone?.call();
  }
}

void main() {
  test('proxy pipes TCP bytes through the stream and back', () async {
    final streams = <_EchoStream>[];
    final proxy = await LoopbackProxy.start(() async {
      final s = _EchoStream();
      streams.add(s);
      return s;
    });
    addTearDown(proxy.stop);

    final socket = await Socket.connect('127.0.0.1', proxy.port);
    socket.add('ping-123'.codeUnits);
    await socket.flush();

    final received = await socket.first.timeout(const Duration(seconds: 2));
    expect(String.fromCharCodes(received), 'ping-123');
    expect(streams, hasLength(1));
    await socket.close();
  });

  test('closing the TCP side closes the stream', () async {
    late _EchoStream stream;
    final proxy = await LoopbackProxy.start(() async {
      stream = _EchoStream();
      return stream;
    });
    addTearDown(proxy.stop);

    final socket = await Socket.connect('127.0.0.1', proxy.port);
    socket.add([1]);
    await socket.flush();
    await socket.close();
    socket.destroy();

    await Future<void>.delayed(const Duration(milliseconds: 300));
    expect(stream.closed, isTrue);
  });
}
