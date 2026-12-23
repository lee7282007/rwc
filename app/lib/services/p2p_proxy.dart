import 'dart:async';
import 'dart:io';
import 'dart:typed_data';

/// 每帧上限,与 SCTP 消息安全大小对齐。
const int p2pMaxFrame = 16 * 1024;

/// 一条可双向传字节的通道抽象(生产实现 = RTCDataChannel)。
abstract class P2pStream {
  void Function(Uint8List data)? onData;
  void Function()? onDone;
  Future<void> send(Uint8List data);
  Future<void> close();
}

typedef P2pStreamFactory = Future<P2pStream> Function();

/// app 内环回代理:把 `127.0.0.1:<port>` 上的每个 TCP 连接桥接到一条
/// P2pStream。上传栈只要把服务器地址换成这个端口,其余零改动。
class LoopbackProxy {
  LoopbackProxy._(this._server, this._openStream);

  final ServerSocket _server;
  final P2pStreamFactory _openStream;

  int get port => _server.port;

  static Future<LoopbackProxy> start(P2pStreamFactory openStream) async {
    final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
    final proxy = LoopbackProxy._(server, openStream);
    server.listen(proxy._handleSocket, onError: (_) {});
    return proxy;
  }

  Future<void> _handleSocket(Socket socket) async {
    P2pStream stream;
    try {
      stream = await _openStream();
    } catch (_) {
      socket.destroy();
      return;
    }

    var socketOpen = true;
    // socket.add() 的错误不走 try/catch,而是异步冒到 done future;
    // 不吞掉就会变成未捕获异常刷进崩溃日志(见 P2P 掉线时的 reset 洪水)。
    unawaited(socket.done.catchError((_) {
      socketOpen = false;
      stream.close();
    }));
    stream.onData = (data) {
      if (!socketOpen) return;
      try {
        socket.add(data);
      } catch (_) {
        socketOpen = false;
        socket.destroy();
        stream.close();
      }
    };
    stream.onDone = () {
      socketOpen = false;
      socket.destroy();
    };

    // 串行化发送:socket 的 data 事件回调不是被 await 的,
    // 链式队列保证帧顺序,否则并发 send 会把字节流打乱。
    var sendQueue = Future<void>.value();
    socket.listen(
      (data) {
        sendQueue = sendQueue.then((_) async {
          for (var i = 0; i < data.length; i += p2pMaxFrame) {
            final end =
                (i + p2pMaxFrame < data.length) ? i + p2pMaxFrame : data.length;
            await stream.send(Uint8List.fromList(data.sublist(i, end)));
          }
        }).catchError((_) {
          socketOpen = false;
          socket.destroy();
          stream.close();
        });
      },
      onDone: () {
        socketOpen = false;
        sendQueue.whenComplete(stream.close);
      },
      onError: (_) {
        socketOpen = false;
        stream.close();
      },
    );
  }

  Future<void> stop() => _server.close();
}
