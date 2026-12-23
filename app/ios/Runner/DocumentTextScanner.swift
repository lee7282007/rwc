import Flutter
import Photos
import UIKit
import Vision

/// Reads the text in a photo so the Dart side can tell whether it is an ID
/// card, passport, driving licence or bank card — photos the user wants kept
/// on the phone even after they are backed up.
///
/// Uses Vision, the same recogniser Photos itself uses for Live Text; Chinese
/// is recognised on iOS 16 and later. The image comes straight from the photo
/// library at a modest size — no copy of the original is made.
final class DocumentTextScanner: NSObject {
  static let shared = DocumentTextScanner()
  private var channel: FlutterMethodChannel?

  func register(binaryMessenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: "renwocun/document_scan", binaryMessenger: binaryMessenger)
    self.channel = channel
    channel.setMethodCallHandler { [weak self] call, result in
      switch call.method {
      case "capabilities":
        result(["chinese": Self.supportsChinese()])
      case "recognizeText":
        guard let args = call.arguments as? [String: Any],
              let assetId = args["assetId"] as? String else {
          result(FlutterError(code: "invalid_args", message: "assetId required", details: nil))
          return
        }
        self?.recognize(assetId: assetId, result: result)
      default:
        result(FlutterMethodNotImplemented)
      }
    }
  }

  static func supportsChinese() -> Bool {
    guard #available(iOS 16.0, *) else { return false }
    let request = VNRecognizeTextRequest()
    let languages = (try? request.supportedRecognitionLanguages()) ?? []
    return languages.contains { $0.hasPrefix("zh") }
  }

  /// Returns the recognised text, or nil when the photo can't be read right
  /// now (not on the device — an iCloud-only original — or unreadable). The
  /// Dart side leaves those unscanned and tries again another time.
  private func recognize(assetId: String, result: @escaping FlutterResult) {
    let fetched = PHAsset.fetchAssets(withLocalIdentifiers: [assetId], options: nil)
    guard let asset = fetched.firstObject else {
      result(nil)
      return
    }
    let options = PHImageRequestOptions()
    options.deliveryMode = .highQualityFormat
    options.resizeMode = .fast
    options.isSynchronous = false
    // Never pull originals down from iCloud for this; a first pass over a big
    // library would otherwise become a multi-gigabyte download.
    options.isNetworkAccessAllowed = false

    PHImageManager.default().requestImage(
      for: asset,
      targetSize: CGSize(width: 1600, height: 1600),
      contentMode: .aspectFit,
      options: options
    ) { image, _ in
      guard let image, let cgImage = image.cgImage else {
        DispatchQueue.main.async { result(nil) }
        return
      }
      DispatchQueue.global(qos: .utility).async {
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.usesLanguageCorrection = false
        if #available(iOS 16.0, *) {
          request.recognitionLanguages = ["zh-Hans", "en-US"]
        }
        let handler = VNImageRequestHandler(
          cgImage: cgImage,
          orientation: Self.cgOrientation(image.imageOrientation),
          options: [:]
        )
        do {
          try handler.perform([request])
        } catch {
          DispatchQueue.main.async { result(nil) }
          return
        }
        let text = (request.results ?? [])
          .compactMap { $0.topCandidates(1).first?.string }
          .joined(separator: "\n")
        DispatchQueue.main.async { result(text) }
      }
    }
  }

  private static func cgOrientation(_ o: UIImage.Orientation) -> CGImagePropertyOrientation {
    switch o {
    case .up: return .up
    case .down: return .down
    case .left: return .left
    case .right: return .right
    case .upMirrored: return .upMirrored
    case .downMirrored: return .downMirrored
    case .leftMirrored: return .leftMirrored
    case .rightMirrored: return .rightMirrored
    @unknown default: return .up
    }
  }
}
