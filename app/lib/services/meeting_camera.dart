import 'package:camera/camera.dart';
import 'package:flutter/widgets.dart';

/// The camera, reduced to what a meeting needs.
abstract class MeetingCamera {
  bool get isOpen;

  /// Opens the back camera; throws [CameraException] when access is denied.
  Future<void> open();

  /// The viewfinder; empty while closed.
  Widget preview();

  Future<void> startVideo();

  /// Ends the clip and returns its file.
  Future<String> stopVideo();

  /// Returns the photo's file.
  Future<String> takePhoto();

  Future<void> close();
}

/// [MeetingCamera] on the `camera` plugin.
///
/// 720p (ResolutionPreset.high) keeps a meeting's clips small; they are
/// there to show what was on the screen or the whiteboard, not to be
/// watched full size.
class PluginMeetingCamera implements MeetingCamera {
  CameraController? _controller;

  @override
  bool get isOpen => _controller?.value.isInitialized ?? false;

  @override
  Future<void> open() async {
    if (isOpen) return;
    final cameras = await availableCameras();
    if (cameras.isEmpty) {
      throw CameraException('NoCamera', '这台设备没有可用的相机');
    }
    final back = cameras.firstWhere(
        (c) => c.lensDirection == CameraLensDirection.back,
        orElse: () => cameras.first);
    // With audio enabled the plugin takes the microphone when a video starts
    // recording; the meeting has handed it over by then.
    final controller =
        CameraController(back, ResolutionPreset.high, enableAudio: true);
    try {
      await controller.initialize();
    } catch (_) {
      await controller.dispose();
      rethrow;
    }
    _controller = controller;
  }

  @override
  Widget preview() {
    final c = _controller;
    if (c == null || !c.value.isInitialized) return const SizedBox.shrink();
    return CameraPreview(c);
  }

  @override
  Future<void> startVideo() => _require().startVideoRecording();

  @override
  Future<String> stopVideo() async =>
      (await _require().stopVideoRecording()).path;

  @override
  Future<String> takePhoto() async => (await _require().takePicture()).path;

  @override
  Future<void> close() async {
    final c = _controller;
    _controller = null;
    await c?.dispose();
  }

  CameraController _require() {
    final c = _controller;
    if (c == null) throw StateError('camera is not open');
    return c;
  }
}
