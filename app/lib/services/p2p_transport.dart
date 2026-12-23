import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_webrtc/flutter_webrtc.dart';
import 'package:uuid/uuid.dart';

import 'app_logger.dart';
import 'auth_service.dart';
import 'connection_service.dart';
import 'p2p_proxy.dart';

/// 产品文案:传输方式标签(不出现网络术语)。
String transportLabel({required bool p2pActive}) => p2pActive ? '直连' : '中转';

/// RTCDataChannel 适配到环回代理的流抽象。
class _ChannelStream extends P2pStream {
  _ChannelStream(this._channel) {
    _channel.onMessage = (msg) {
      if (msg.isBinary) onData?.call(msg.binary);
    };
    _channel.onDataChannelState = (state) {
      if (state == RTCDataChannelState.RTCDataChannelClosed) {
        onDone?.call();
      }
    };
  }

  final RTCDataChannel _channel;

  /// libwebrtc 的通道缓冲上限约 16MB,塞爆会直接关通道 —— 大视频分块
  /// 连续写入必须做背压:累计写入一定量后查缓冲水位,高了就等排空。
  static const int _highWater = 512 * 1024;
  static const int _lowWater = 128 * 1024;
  int _sinceCheck = 0;

  @override
  Future<void> send(Uint8List data) async {
    // 通道原生层可能仍在打开(open 事件有丢失竞态,见 _openStream),
    // 早到的发送短暂重试。
    for (var attempt = 0;; attempt++) {
      try {
        await _channel.send(RTCDataChannelMessage.fromBinary(data));
        break;
      } catch (_) {
        if (attempt >= 20) rethrow;
        await Future.delayed(const Duration(milliseconds: 100));
      }
    }

    _sinceCheck += data.length;
    if (_sinceCheck < _highWater) return;
    _sinceCheck = 0;
    try {
      var buffered = await _channel.getBufferedAmount();
      var waited = 0;
      while (buffered > _lowWater && waited < 30000) {
        await Future.delayed(const Duration(milliseconds: 50));
        waited += 50;
        buffered = await _channel.getBufferedAmount();
      }
    } catch (_) {
      // 查询不可用时保守小憩,给 SCTP 排水时间。
      await Future.delayed(const Duration(milliseconds: 100));
    }
  }

  @override
  Future<void> close() => _channel.close();
}

/// 手机侧 P2P 直连:信令经 registry,ICE 打洞(STUN=自建 VPS),
/// 成功后本地起环回代理,上传栈把服务器地址换成 `http://127.0.0.1:<port>`。
class P2pTransport {
  P2pTransport._();
  static final P2pTransport instance = P2pTransport._();

  static const _appKey = 'change-me-app-key';

  RTCPeerConnection? _pc;
  LoopbackProxy? _proxy;
  int _channelSeq = 0;
  void Function()? onDied;

  bool get isActive => _proxy != null;

  Future<String?> tryConnect({
    required String nodeId,
    Duration timeout = const Duration(seconds: 25),
  }) async {
    if (isActive) return 'http://127.0.0.1:${_proxy!.port}';
    try {
      final url = await _connect(nodeId).timeout(timeout);
      if (url == null) await shutdown(notify: false);
      return url;
    } catch (e) {
      appLog('p2p', 'connect failed: $e');
      await shutdown(notify: false);
      return null;
    }
  }

  Future<String?> _connect(String nodeId) async {
    final registryUrl = await ConnectionService().getRegistryUrl();
    final token = await AuthService().getAccessToken();
    if (token == null || token.isEmpty) {
      appLog('p2p', 'skip: no access token');
      return null;
    }
    appLog('p2p', 'connecting node=$nodeId via $registryUrl');

    final stunHost = Uri.parse(registryUrl).host;
    final dio = Dio(BaseOptions(
      baseUrl: registryUrl,
      headers: {'X-App-Key': _appKey, 'Authorization': 'Bearer $token'},
      connectTimeout: const Duration(seconds: 5),
      receiveTimeout: const Duration(seconds: 30),
    ));

    final pc = await createPeerConnection({
      'iceServers': [
        {'urls': 'stun:$stunHost:3478'},
      ],
    });
    _pc = pc;

    // 预开一条通道,确保 SDP 带 SCTP;真正传输的通道按 TCP 连接动态开。
    await pc.createDataChannel('ctrl', RTCDataChannelInit());

    // 非 trickle:等候选收集完,整份 SDP 一次交换。
    final gathered = Completer<void>();
    pc.onIceGatheringState = (state) {
      if (state == RTCIceGatheringState.RTCIceGatheringStateComplete &&
          !gathered.isCompleted) {
        gathered.complete();
      }
    };

    final connected = Completer<void>();
    pc.onConnectionState = (state) {
      appLog('p2p', 'connection state=$state');
      if (state == RTCPeerConnectionState.RTCPeerConnectionStateConnected &&
          !connected.isCompleted) {
        connected.complete();
      }
      if (state == RTCPeerConnectionState.RTCPeerConnectionStateFailed ||
          state == RTCPeerConnectionState.RTCPeerConnectionStateClosed ||
          state == RTCPeerConnectionState.RTCPeerConnectionStateDisconnected) {
        _handleDeath();
      }
    };

    final offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    // 最多等 3 秒:STUN 不可达时 libwebrtc 迟迟不宣布收集完成,
    // 但 host 候选早已就位 —— 带着现有候选发 offer 即可。
    await gathered.future.timeout(const Duration(seconds: 3), onTimeout: () {});

    final local = await pc.getLocalDescription();
    final sessionId = const Uuid().v4();
    await dio.post('/api/p2p/offer', data: {
      'node_id': nodeId,
      'session_id': sessionId,
      'payload': jsonEncode({'type': local!.type, 'sdp': local.sdp}),
    });
    appLog('p2p', 'offer sent session=$sessionId');

    // 轮询 answer
    String? answerPayload;
    final deadline = DateTime.now().add(const Duration(seconds: 20));
    while (DateTime.now().isBefore(deadline)) {
      final resp = await dio.get(
        '/api/p2p/answer',
        queryParameters: {'session_id': sessionId, 'wait_ms': '3000'},
        options: Options(validateStatus: (s) => s == 200 || s == 204),
      );
      if (resp.statusCode == 200) {
        answerPayload = (resp.data as Map)['payload'] as String;
        break;
      }
    }
    if (answerPayload == null) {
      appLog('p2p', 'no answer from node');
      return null;
    }
    appLog('p2p', 'answer received');

    final ans = jsonDecode(answerPayload) as Map<String, dynamic>;
    await pc.setRemoteDescription(
      RTCSessionDescription(ans['sdp'] as String, ans['type'] as String),
    );

    // 等 DTLS 打通
    if (pc.connectionState ==
            RTCPeerConnectionState.RTCPeerConnectionStateConnected &&
        !connected.isCompleted) {
      connected.complete();
    }
    await connected.future;

    final proxy = await LoopbackProxy.start(_openStream);
    _proxy = proxy;
    appLog('p2p', '直连建立 port=${proxy.port}');
    return 'http://127.0.0.1:${proxy.port}';
  }

  Future<P2pStream> _openStream() async {
    final pc = _pc;
    if (pc == null) throw StateError('p2p not connected');
    final channel = await pc.createDataChannel(
      'tcp-${_channelSeq++}',
      RTCDataChannelInit(),
    );
    final opened = Completer<void>();
    channel.onDataChannelState = (state) {
      if (state == RTCDataChannelState.RTCDataChannelOpen &&
          !opened.isCompleted) {
        opened.complete();
      }
    };
    if (channel.state == RTCDataChannelState.RTCDataChannelOpen &&
        !opened.isCompleted) {
      opened.complete();
    }
    // flutter_webrtc 对本地新建通道可能丢失 open 事件(事件订阅与原生
    // 打开竞态,state 永远为 null)。等 1 秒,拿不到就乐观放行 ——
    // 原生层此时通常早已打开,真没打开时首发会短暂重试。
    await opened.future.timeout(const Duration(seconds: 1), onTimeout: () {});
    return _ChannelStream(channel);
  }

  void _handleDeath() {
    if (_proxy == null && _pc == null) return;
    final hadProxy = _proxy != null;
    unawaited(shutdown(notify: false));
    if (hadProxy) onDied?.call();
  }

  Future<void> shutdown({bool notify = true}) async {
    final proxy = _proxy;
    final pc = _pc;
    _proxy = null;
    _pc = null;
    await proxy?.stop();
    await pc?.close();
    if (notify && proxy != null) onDied?.call();
  }
}
