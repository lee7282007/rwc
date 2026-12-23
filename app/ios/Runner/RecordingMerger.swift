import AVFoundation
import Flutter

/// Joins a meeting's recording segments into one m4a.
///
/// The recorder closes a segment every few minutes so a crash can only cost
/// the one in progress. Joining copies the AAC packets as they are
/// (passthrough), so even a long meeting takes seconds; a segment that can't
/// be read — the last one after a crash, never finished — is skipped.
final class RecordingMerger: NSObject {
  static let shared = RecordingMerger()
  private var channel: FlutterMethodChannel?

  func register(binaryMessenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: "renwocun/recording_merge", binaryMessenger: binaryMessenger)
    self.channel = channel
    channel.setMethodCallHandler { [weak self] call, result in
      guard call.method == "merge" else {
        result(FlutterMethodNotImplemented)
        return
      }
      guard let args = call.arguments as? [String: Any],
            let segments = args["segments"] as? [String],
            let out = args["out"] as? String else {
        result(FlutterError(code: "invalid_args", message: "segments and out required", details: nil))
        return
      }
      self?.merge(segments: segments, out: out, result: result)
    }
  }

  private func merge(segments: [String], out: String, result: @escaping FlutterResult) {
    DispatchQueue.global(qos: .userInitiated).async {
      let composition = AVMutableComposition()
      guard let track = composition.addMutableTrack(
        withMediaType: .audio, preferredTrackID: kCMPersistentTrackID_Invalid) else {
        DispatchQueue.main.async { result(["ok": false, "error": "no track"]) }
        return
      }
      var cursor = CMTime.zero
      var used = 0
      for path in segments {
        let asset = AVURLAsset(url: URL(fileURLWithPath: path))
        guard let source = asset.tracks(withMediaType: .audio).first else { continue }
        let duration = asset.duration
        guard duration.isValid, duration.isNumeric, duration.seconds > 0 else { continue }
        do {
          try track.insertTimeRange(
            CMTimeRange(start: .zero, duration: duration), of: source, at: cursor)
          cursor = CMTimeAdd(cursor, duration)
          used += 1
        } catch {
          continue
        }
      }
      guard used > 0 else {
        DispatchQueue.main.async { result(["ok": false, "error": "no readable segments"]) }
        return
      }
      let durationMs = Int((cursor.seconds * 1000).rounded())
      let outURL = URL(fileURLWithPath: out)
      self.export(composition, to: outURL, presets: [AVAssetExportPresetPassthrough, AVAssetExportPresetAppleM4A]) { ok, error in
        DispatchQueue.main.async {
          result(["ok": ok, "durationMs": durationMs, "used": used, "error": error ?? ""])
        }
      }
    }
  }

  /// Tries each preset in turn: passthrough first, re-encoding only if the
  /// segments can't be copied as they are.
  private func export(_ asset: AVAsset, to url: URL, presets: [String], done: @escaping (Bool, String?) -> Void) {
    guard let preset = presets.first else {
      done(false, "export failed")
      return
    }
    try? FileManager.default.removeItem(at: url)
    guard let session = AVAssetExportSession(asset: asset, presetName: preset) else {
      export(asset, to: url, presets: Array(presets.dropFirst()), done: done)
      return
    }
    session.outputURL = url
    session.outputFileType = .m4a
    session.exportAsynchronously {
      if session.status == .completed {
        done(true, nil)
      } else {
        NSLog("RecordingMerger: \(preset) failed: \(session.error?.localizedDescription ?? "unknown")")
        self.export(asset, to: url, presets: Array(presets.dropFirst()), done: done)
      }
    }
  }
}
