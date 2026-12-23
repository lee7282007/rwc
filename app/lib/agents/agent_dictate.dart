import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:path_provider/path_provider.dart';
import 'package:record/record.dart';

import '../services/connection_service.dart';
import '../services/node_credentials.dart';
import '../theme/pb_theme.dart';
import 'agent_client.dart';

/// Voice input in an AI conversation: the phone records what is said, the
/// paired node's whisper (the 录音转写 plugin's) turns it into text, and the
/// text goes into the box to be read over and sent. The same on iOS and
/// Android, and the voice stays on the owner's own devices: no Apple or
/// Google speech service, which many Android phones sold in China lack.

/// Turns the recording at a path into text; '' when nothing was said.
typedef AgentTranscriber = Future<String> Function(String path);

/// The microphone, reduced to what voice input needs.
abstract class DictationMic {
  Future<bool> hasPermission();
  Future<void> start(String path);
  Future<void> stop();
  Future<void> dispose();
}

/// Records with the `record` plugin: mono AAC at 16 kHz, what whisper hears
/// anyway, about 4 KB a second.
class RecordMic implements DictationMic {
  final _rec = AudioRecorder();

  @override
  Future<bool> hasPermission() => _rec.hasPermission();

  @override
  Future<void> start(String path) => _rec.start(
        const RecordConfig(
          encoder: AudioEncoder.aacLc,
          bitRate: 32000,
          sampleRate: 16000,
          numChannels: 1,
        ),
        path: path,
      );

  @override
  Future<void> stop() async {
    await _rec.stop();
  }

  @override
  Future<void> dispose() => _rec.dispose();
}

/// Where voice input comes from. On a phone the paired node transcribes; on
/// a computer the box has no microphone button.
class AgentDictation {
  static AgentTranscriber? transcriber =
      Platform.isIOS || Platform.isAndroid ? pairedTranscribe : null;
  static DictationMic Function() mic = RecordMic.new;

  /// Where a clip is recorded before it is sent.
  static Future<String> Function() tempDir =
      () async => (await getTemporaryDirectory()).path;

  /// A clip stops by itself after this long.
  static Duration maxLength = const Duration(minutes: 2);
}

/// Sends a recording to the paired node's POST /api/agents/dictate.
Future<String> pairedTranscribe(String path) async {
  final conn = ConnectionService();
  final url = await conn.getSavedServer();
  if (url == null || url.isEmpty) {
    throw const AgentsException('offline', '还没连上自己的电脑');
  }
  final token = await NodeCredentials.token();
  final deviceId = await conn.getDeviceId();
  final dio = Dio(BaseOptions(
    baseUrl: url,
    connectTimeout: const Duration(seconds: 10),
    // whisper takes a second or two on the Mac; slower computers more.
    receiveTimeout: const Duration(minutes: 2),
    headers: {
      if (token.isNotEmpty) 'Authorization': 'Bearer $token',
      if (deviceId != null && deviceId.isNotEmpty) 'X-Device-ID': deviceId,
    },
  ));
  try {
    final resp = await dio.post(
      '/api/agents/dictate',
      data: FormData.fromMap(
          {'audio': await MultipartFile.fromFile(path, filename: 'voice.m4a')}),
    );
    return ((resp.data as Map)['text'] as String? ?? '').trim();
  } on DioException catch (e) {
    if (e.response?.statusCode == 404) {
      throw const AgentsException('unsupported', '电脑上的 rwc 还不支持语音输入，请先更新');
    }
    throw agentsError(e);
  }
}

enum _Stage { idle, recording, transcribing }

/// The microphone button in the conversation box: tap to talk, tap again
/// to stop; the text then goes in where the cursor is.
class AgentDictateButton extends StatefulWidget {
  const AgentDictateButton({
    super.key,
    required this.controller,
    required this.transcribe,
  });

  final TextEditingController controller;
  final AgentTranscriber transcribe;

  @override
  State<AgentDictateButton> createState() => _AgentDictateButtonState();
}

class _AgentDictateButtonState extends State<AgentDictateButton> {
  _Stage _stage = _Stage.idle;
  DictationMic? _mic;
  String? _path;
  Timer? _tick;

  /// How long this clip has been recorded, counted by the timer.
  Duration _elapsed = Duration.zero;
  static const _step = Duration(milliseconds: 250);

  @override
  void dispose() {
    _tick?.cancel();
    final mic = _mic;
    final path = _path;
    if (mic != null) {
      // Leaving the conversation mid-sentence drops what was said.
      mic.stop().whenComplete(mic.dispose).whenComplete(() => _delete(path));
    }
    super.dispose();
  }

  void _say(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  static void _delete(String? path) {
    if (path == null) return;
    try {
      File(path).deleteSync();
    } catch (_) {}
  }

  Future<void> _tap() async {
    switch (_stage) {
      case _Stage.idle:
        await _start();
      case _Stage.recording:
        await _finish();
      case _Stage.transcribing:
        break;
    }
  }

  Future<void> _start() async {
    final mic = AgentDictation.mic();
    try {
      if (!await mic.hasPermission()) {
        await mic.dispose();
        _say('rwc 没有麦克风权限。到手机的 设置 里给 rwc 打开麦克风');
        return;
      }
      final dir = await AgentDictation.tempDir();
      final path = '$dir/dictate-${DateTime.now().millisecondsSinceEpoch}.m4a';
      await mic.start(path);
      if (!mounted) {
        await mic.stop();
        await mic.dispose();
        _delete(path);
        return;
      }
      _mic = mic;
      _path = path;
      _elapsed = Duration.zero;
      _tick = Timer.periodic(_step, (_) {
        _elapsed += _step;
        if (_elapsed >= AgentDictation.maxLength) {
          _finish();
        } else if (mounted) {
          setState(() {});
        }
      });
      setState(() => _stage = _Stage.recording);
    } catch (e) {
      await mic.dispose();
      _say('开不了麦克风：$e');
    }
  }

  Future<void> _finish() async {
    final mic = _mic;
    final path = _path;
    if (_stage != _Stage.recording || mic == null || path == null) return;
    _tick?.cancel();
    _mic = null;
    _path = null;
    setState(() => _stage = _Stage.transcribing);
    try {
      await mic.stop();
      await mic.dispose();
      final text = await widget.transcribe(path);
      if (!mounted) return;
      if (text.isEmpty) {
        _say('没听清，再说一遍');
      } else {
        _insert(text);
      }
    } catch (e) {
      _say(agentsErrorText(e));
    } finally {
      _delete(path);
      if (mounted) setState(() => _stage = _Stage.idle);
    }
  }

  /// Puts [text] where the cursor is, or after what is there.
  void _insert(String text) {
    final c = widget.controller;
    final old = c.text;
    final sel = c.selection;
    final start = sel.isValid ? sel.start : old.length;
    final end = sel.isValid ? sel.end : old.length;
    c.value = TextEditingValue(
      text: old.replaceRange(start, end, text),
      selection: TextSelection.collapsed(offset: start + text.length),
    );
  }

  @override
  Widget build(BuildContext context) {
    final recording = _stage == _Stage.recording;
    final secs = _elapsed.inSeconds;
    return Tooltip(
      message: switch (_stage) {
        _Stage.idle => '语音输入',
        _Stage.recording => '说完了，转成文字',
        _Stage.transcribing => '正在转成文字…',
      },
      child: Material(
        color: recording ? PbColors.coral : PbColors.surface2,
        shape: const StadiumBorder(),
        child: InkWell(
          key: const ValueKey('agent-dictate'),
          customBorder: const StadiumBorder(),
          onTap: _stage == _Stage.transcribing ? null : _tap,
          child: SizedBox(
            height: 32,
            child: Padding(
              padding: EdgeInsets.symmetric(horizontal: recording ? 10 : 7),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  if (_stage == _Stage.transcribing)
                    const SizedBox(
                      width: 18,
                      height: 18,
                      child: Padding(
                        padding: EdgeInsets.all(2),
                        child: CircularProgressIndicator(
                            strokeWidth: 2, color: PbColors.text),
                      ),
                    )
                  else
                    Icon(
                      recording ? Icons.stop_rounded : Icons.mic_none_rounded,
                      size: 18,
                      color: recording ? Colors.white : PbColors.text,
                    ),
                  if (recording) ...[
                    const SizedBox(width: 4),
                    Text(
                      '${secs ~/ 60}:${(secs % 60).toString().padLeft(2, '0')}',
                      key: const ValueKey('agent-dictate-clock'),
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 13,
                        fontFeatures: [FontFeature.tabularFigures()],
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
