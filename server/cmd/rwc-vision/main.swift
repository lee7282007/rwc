// rwc-vision reads images with macOS Vision and prints one JSON line per
// image: the text it recognizes (Simplified Chinese and English) and scene
// labels. The node runs it to make WeChat images searchable by their content.
// The faces subcommands (faces.swift) find the faces in photos and embed each
// one with the AuraFace-v1 model, for 人物识别.
//
// Usage: rwc-vision <image>...
//        rwc-vision geocode <lat,lon>...
//        rwc-vision faces [--model <AuraFace-v1.mlmodelc>] <image>...
//        rwc-vision faces-selftest [--model <AuraFace-v1.mlmodelc>]
//        rwc-vision faces-align [--model <AuraFace-v1.mlmodelc>] <image> <x1> <y1> ... <x5> <y5>
import Foundation
import Vision
import CoreLocation

struct Label: Encodable {
    let id: String
    let confidence: Float
}

struct Result: Encodable {
    let path: String
    let ok: Bool
    let error: String?
    let text: [String]
    let labels: [Label]
    let width: Int
    let height: Int
}

let minConfidence: Float = 0.3
let maxLabels = 10

func analyze(_ path: String) -> Result {
    let url = URL(fileURLWithPath: path)
    guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
          let image = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
        return Result(path: path, ok: false, error: "cannot read image", text: [], labels: [], width: 0, height: 0)
    }
    let ocr = VNRecognizeTextRequest()
    ocr.recognitionLevel = .accurate
    ocr.recognitionLanguages = ["zh-Hans", "en-US"]
    ocr.usesLanguageCorrection = true
    let classify = VNClassifyImageRequest()
    let handler = VNImageRequestHandler(cgImage: image, options: [:])
    do {
        try handler.perform([ocr, classify])
    } catch {
        return Result(path: path, ok: false, error: error.localizedDescription, text: [], labels: [], width: image.width, height: image.height)
    }
    let lines = (ocr.results ?? []).compactMap { $0.topCandidates(1).first?.string }
    let labels = (classify.results ?? [])
        .filter { $0.confidence >= minConfidence }
        .sorted { $0.confidence > $1.confidence }
        .prefix(maxLabels)
        .map { Label(id: $0.identifier, confidence: $0.confidence) }
    return Result(path: path, ok: true, error: nil, text: lines, labels: Array(labels), width: image.width, height: image.height)
}

// Usage (place names): rwc-vision geocode <lat,lon>...
// Prints one JSON line per position, in Chinese. Positions are looked up 0.5 s
// apart; once the geocoder refuses (throttled, or no network) or does not
// answer within geocodeTimeout, that position and the rest are reported as
// "throttled" without asking, so the caller can pause and retry.
struct PlaceResult: Encodable {
    let key: String
    let ok: Bool
    let error: String?
    var country = "", province = "", city = "", district = "", name = ""
    var poi: [String] = []
}

// geocodeTimeout is how long one position waits for the geocoder's answer.
let geocodeTimeout: TimeInterval = 20

func geocode(_ key: String) -> PlaceResult {
    let parts = key.split(separator: ",").compactMap { Double($0) }
    guard parts.count == 2 else { return PlaceResult(key: key, ok: false, error: "bad position") }
    var result = PlaceResult(key: key, ok: false, error: "no answer")
    let done = DispatchSemaphore(value: 0)
    let geocoder = CLGeocoder()
    geocoder.reverseGeocodeLocation(CLLocation(latitude: parts[0], longitude: parts[1]),
                                    preferredLocale: Locale(identifier: "zh_CN")) { marks, err in
        if let err = err as? CLError, err.code == .geocodeFoundNoResult {
            result = PlaceResult(key: key, ok: true, error: nil) // open sea, wilderness
        } else if let err = err as? CLError, err.code == .network {
            result = PlaceResult(key: key, ok: false, error: "throttled")
        } else if let err = err {
            result = PlaceResult(key: key, ok: false, error: err.localizedDescription)
        } else if let p = marks?.first {
            result = PlaceResult(key: key, ok: true, error: nil,
                                 country: p.country ?? "", province: p.administrativeArea ?? "",
                                 city: p.locality ?? "", district: p.subLocality ?? "",
                                 name: p.name ?? "", poi: p.areasOfInterest ?? [])
        }
        done.signal()
    }
    let deadline = Date().addingTimeInterval(geocodeTimeout)
    while done.wait(timeout: .now()) == .timedOut {
        if Date() >= deadline {
            // No answer: treat it as a refusal, so the caller pauses
            // without counting a failure.
            geocoder.cancelGeocode()
            return PlaceResult(key: key, ok: false, error: "throttled")
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    }
    return result
}

if CommandLine.arguments.dropFirst().first == "faces" {
    runFaces(Array(CommandLine.arguments.dropFirst(2)))
    exit(0)
}

if CommandLine.arguments.dropFirst().first == "faces-selftest" {
    runFaceSelfTest(Array(CommandLine.arguments.dropFirst(2)))
    exit(0)
}

if CommandLine.arguments.dropFirst().first == "faces-align" {
    runFaceAlign(Array(CommandLine.arguments.dropFirst(2)))
    exit(0)
}

if CommandLine.arguments.dropFirst().first == "geocode" {
    let out = JSONEncoder()
    var throttled = false
    for (i, key) in CommandLine.arguments.dropFirst(2).enumerated() {
        var r: PlaceResult
        if throttled {
            r = PlaceResult(key: key, ok: false, error: "throttled")
        } else {
            if i > 0 { Thread.sleep(forTimeInterval: 0.5) }
            r = geocode(key)
            throttled = r.error == "throttled"
        }
        FileHandle.standardOutput.write((try? out.encode(r)) ?? Data())
        FileHandle.standardOutput.write(Data("\n".utf8))
    }
    exit(0)
}

let encoder = JSONEncoder()
encoder.outputFormatting = [.withoutEscapingSlashes]
for path in CommandLine.arguments.dropFirst() {
    let data = autoreleasepool { (try? encoder.encode(analyze(path))) ?? Data("{\"path\":\"\",\"ok\":false}".utf8) }
    FileHandle.standardOutput.write(data)
    FileHandle.standardOutput.write(Data("\n".utf8))
}
