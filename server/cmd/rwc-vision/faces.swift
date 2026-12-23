// The faces subcommands of rwc-vision (usage in main.swift).
//
// faces: Apple Vision finds each face (rectangles, then landmarks and capture
// quality on those rectangles, all revision 3). Five landmarks align the face
// to the 112x112 ArcFace template, and the AuraFace-v1 Core ML model (fp16,
// compute units .all, loaded once per process) embeds it. The embedding is
// printed L2-normalised as base64 of 512 little-endian IEEE half floats, with
// its norm before normalising.
//
// faces-selftest: checks the alignment maths and embeds a fixed pattern whose
// ONNX Runtime embedding is server/faces/auraface_pattern_ref.json.
//
// faces-align: embeds one image at five given points (template order, top-left
// pixel coordinates) with the same decode, warp and model as faces. A test hook:
// the real-helper test compares testdata/align_fixture.jpg with the reference
// that model/align_fixture.py computes the insightface way.
//
// When the model does not load, both print "rwc-vision: cannot load face
// model: <reason>" on stderr and nothing on stdout, and exit with status 3.
import CoreGraphics
import CoreML
import Foundation
import ImageIO
import Vision

/// The compiled model's directory name.
let faceModelName = "AuraFace-v1.mlmodelc"

/// The engine id on every faces line: rectangles, landmarks and capture quality, all revision 3.
let faceEngineID = "apple-vision-r3"

/// The length of an AuraFace-v1 embedding.
let faceDims = 512

/// ArcFace 112x112 template (insightface face_align.arcface_dst), an upright face: image-left eye,
/// image-right eye, nose tip, image-left mouth corner, image-right mouth corner. orderFive keeps this
/// order for a face at any roll: the first eye and corner are the image-left ones once it is upright.
let arcface: [(Double, Double)] = [(38.2946, 51.6963), (73.5318, 51.5014), (56.0252, 71.7366),
                                   (41.5493, 92.3655), (70.7299, 92.2041)]

/// One face on a faces line.
struct FaceOut: Encodable {
    let x: Double
    let y: Double
    let w: Double
    let h: Double
    let confidence: Double
    let quality: Double
    let roll: Double
    let yaw: Double
    let pitch: Double
    let landmarks: [[Double]]
    let norm: Double
    let embedding: String
}

/// One faces line: what was read from one image.
struct FacesResult: Encodable {
    let path: String
    let ok: Bool
    let error: String?
    let width: Int
    let height: Int
    let engine: String
    let model: String
    let faces: [FaceOut]

    private enum CodingKeys: String, CodingKey {
        case path, ok, error, width, height, engine, model, faces
    }

    // Written out so that a nil error is "error":null; the synthesized encoder would leave it out.
    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(path, forKey: .path)
        try c.encode(ok, forKey: .ok)
        try c.encode(error, forKey: .error)
        try c.encode(width, forKey: .width)
        try c.encode(height, forKey: .height)
        try c.encode(engine, forKey: .engine)
        try c.encode(model, forKey: .model)
        try c.encode(faces, forKey: .faces)
    }
}

/// The faces-selftest line.
struct SelfTestResult: Encodable {
    let ok: Bool
    let error: String?
    let model: String
    let alignOK: Bool
    let norm: Double
    let embedding: String

    private enum CodingKeys: String, CodingKey {
        case ok, error, model, alignOK = "align_ok", norm, embedding
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(ok, forKey: .ok)
        try c.encode(error, forKey: .error)
        try c.encode(model, forKey: .model)
        try c.encode(alignOK, forKey: .alignOK)
        try c.encode(norm, forKey: .norm)
        try c.encode(embedding, forKey: .embedding)
    }
}

/// A failure inside one image's pipeline; its message becomes that image's error.
private struct FaceFailure: LocalizedError {
    let message: String
    var errorDescription: String? { message }
}

/// rwc-vision faces [--model <dir>] <image>...: one JSON line per image, in argument order.
func runFaces(_ args: [String]) {
    let (modelPath, paths) = splitModelOption(args)
    let model = loadFaceModel(modelPath)
    let modelID = faceModelID(model)
    let enc = JSONEncoder()
    enc.outputFormatting = [.withoutEscapingSlashes]
    for path in paths {
        let line = autoreleasepool { () -> Data in
            let r = facesIn(path, model, modelID)
            if let data = try? enc.encode(r) { return data }
            let failed = FacesResult(path: path, ok: false, error: "cannot encode the result", width: r.width,
                                     height: r.height, engine: faceEngineID, model: modelID, faces: [])
            return (try? enc.encode(failed)) ?? Data()
        }
        FileHandle.standardOutput.write(line)
        FileHandle.standardOutput.write(Data("\n".utf8))
    }
}

/// rwc-vision faces-selftest [--model <dir>]: one JSON line.
func runFaceSelfTest(_ args: [String]) {
    let (modelPath, _) = splitModelOption(args)
    let model = loadFaceModel(modelPath)
    let modelID = faceModelID(model)
    let alignOK = alignmentHolds()
    let result: SelfTestResult
    do {
        let (text, norm) = try embedFace(model, try patternTensor())
        result = SelfTestResult(ok: alignOK, error: alignOK ? nil : "alignment self-test failed", model: modelID,
                                alignOK: alignOK, norm: norm, embedding: text)
    } catch {
        result = SelfTestResult(ok: false, error: error.localizedDescription, model: modelID, alignOK: alignOK,
                                norm: 0, embedding: "")
    }
    let enc = JSONEncoder()
    enc.outputFormatting = [.withoutEscapingSlashes]
    FileHandle.standardOutput.write((try? enc.encode(result)) ?? Data())
    FileHandle.standardOutput.write(Data("\n".utf8))
}

/// The faces-align line.
struct AlignResult: Encodable {
    let ok: Bool
    let error: String?
    let model: String
    let width: Int
    let height: Int
    let norm: Double
    let embedding: String

    private enum CodingKeys: String, CodingKey {
        case ok, error, model, width, height, norm, embedding
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(ok, forKey: .ok)
        try c.encode(error, forKey: .error)
        try c.encode(model, forKey: .model)
        try c.encode(width, forKey: .width)
        try c.encode(height, forKey: .height)
        try c.encode(norm, forKey: .norm)
        try c.encode(embedding, forKey: .embedding)
    }
}

/// rwc-vision faces-align [--model <dir>] <image> <x1> <y1> ... <x5> <y5>: one JSON line. Anything but
/// an image and ten numbers exits with status 2.
func runFaceAlign(_ args: [String]) {
    let (modelPath, rest) = splitModelOption(args)
    let coords = rest.dropFirst().compactMap { Double($0) }
    guard rest.count == 11, coords.count == 10 else {
        FileHandle.standardError.write(Data("rwc-vision: faces-align needs an image and ten numbers\n".utf8))
        exit(2)
    }
    let five = stride(from: 0, to: 10, by: 2).map { (coords[$0], coords[$0 + 1]) }
    let model = loadFaceModel(modelPath)
    let modelID = faceModelID(model)
    var result = AlignResult(ok: false, error: "cannot read image", model: modelID, width: 0, height: 0, norm: 0,
                             embedding: "")
    if let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: rest[0]) as CFURL, nil),
       let image = CGImageSourceCreateImageAtIndex(source, 0, nil) {
        let (pixels, w, h) = rgba(image)
        defer { pixels.deallocate() }
        do {
            let (text, norm) = try embedFace(model, try alignedTensor(pixels, w, h, five))
            result = AlignResult(ok: true, error: nil, model: modelID, width: w, height: h, norm: norm, embedding: text)
        } catch {
            result = AlignResult(ok: false, error: error.localizedDescription, model: modelID, width: w, height: h,
                                 norm: 0, embedding: "")
        }
    }
    let enc = JSONEncoder()
    enc.outputFormatting = [.withoutEscapingSlashes]
    FileHandle.standardOutput.write((try? enc.encode(result)) ?? Data())
    FileHandle.standardOutput.write(Data("\n".utf8))
}

/// Loads the face model with compute units .all: path when given, else AuraFace-v1.mlmodelc beside
/// the executable, else in ../Resources. When it cannot, it says why on stderr and exits with status 3.
func loadFaceModel(_ path: String?) -> MLModel {
    guard let path = path ?? defaultFaceModelPath() else {
        faceModelFailed("no \(faceModelName) beside rwc-vision or in ../Resources")
    }
    let config = MLModelConfiguration()
    config.computeUnits = .all
    do {
        return try MLModel(contentsOf: URL(fileURLWithPath: path), configuration: config)
    } catch {
        faceModelFailed(error.localizedDescription)
    }
}

private func faceModelFailed(_ reason: String) -> Never {
    FileHandle.standardError.write(Data("rwc-vision: cannot load face model: \(reason)\n".utf8))
    exit(3)
}

private func defaultFaceModelPath() -> String? {
    guard let exe = Bundle.main.executableURL?.resolvingSymlinksInPath() else { return nil }
    let dir = exe.deletingLastPathComponent()
    let resources = dir.deletingLastPathComponent().appendingPathComponent("Resources")
    for url in [dir.appendingPathComponent(faceModelName), resources.appendingPathComponent(faceModelName)] {
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir), isDir.boolValue {
            return url.path
        }
    }
    return nil
}

/// Splits a leading "--model <dir>" off the arguments; "--model" with no path exits with status 2.
private func splitModelOption(_ args: [String]) -> (String?, [String]) {
    guard args.first == "--model" else { return (nil, args) }
    guard args.count >= 2 else {
        FileHandle.standardError.write(Data("rwc-vision: --model needs a path\n".utf8))
        exit(2)
    }
    return (args[1], Array(args.dropFirst(2)))
}

/// The model id the converter wrote into the model's metadata ("auraface-v1"); "unknown" when absent.
private func faceModelID(_ model: MLModel) -> String {
    let meta = model.modelDescription.metadata[MLModelMetadataKey.creatorDefinedKey] as? [String: String]
    return meta?["model_id"] ?? "unknown"
}

/// Finds the faces in one image and embeds every face that has landmarks.
private func facesIn(_ path: String, _ model: MLModel, _ modelID: String) -> FacesResult {
    func failed(_ error: String, _ w: Int, _ h: Int) -> FacesResult {
        FacesResult(path: path, ok: false, error: error, width: w, height: h, engine: faceEngineID, model: modelID,
                    faces: [])
    }
    guard let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: path) as CFURL, nil),
          let image = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
        return failed("cannot read image", 0, 0)
    }
    let w = image.width, h = image.height
    let handler = VNImageRequestHandler(cgImage: image, orientation: .up, options: [:])
    let rects = VNDetectFaceRectanglesRequest()
    rects.revision = VNDetectFaceRectanglesRequestRevision3
    do {
        try handler.perform([rects])
    } catch {
        return failed(error.localizedDescription, w, h)
    }
    let found = rects.results ?? []
    if found.isEmpty {
        return FacesResult(path: path, ok: true, error: nil, width: w, height: h, engine: faceEngineID,
                           model: modelID, faces: [])
    }
    let marks = VNDetectFaceLandmarksRequest()
    marks.revision = VNDetectFaceLandmarksRequestRevision3
    marks.inputFaceObservations = found
    let quality = VNDetectFaceCaptureQualityRequest()
    quality.revision = VNDetectFaceCaptureQualityRequestRevision3
    quality.inputFaceObservations = found
    do {
        try handler.perform([marks, quality])
    } catch {
        return failed(error.localizedDescription, w, h)
    }
    let withMarks = marks.results ?? []
    let withQuality = quality.results ?? []
    let (pixels, pw, ph) = rgba(image)
    defer { pixels.deallocate() }
    var faces: [FaceOut] = []
    for face in found {
        guard let box = unitBox(face.boundingBox) else { continue }
        // Landmarks and the embedding come from the observation as Vision gave it, not the cut box.
        var points: [[Double]] = []
        var norm = 0.0
        var text = ""
        if let m = matching(face, withMarks), let five = fivePoints(m, w, h) {
            do {
                (text, norm) = try embedFace(model, try alignedTensor(pixels, pw, ph, five))
            } catch {
                return failed(error.localizedDescription, w, h)
            }
            points = five.map { [$0.0 / Double(w), $0.1 / Double(h)] }
        }
        let q = matching(face, withQuality)?.faceCaptureQuality.map { Double($0) } ?? -1
        faces.append(FaceOut(x: box.0, y: box.1, w: box.2, h: box.3, confidence: Double(face.confidence),
                             quality: q, roll: degrees(face.roll), yaw: degrees(face.yaw),
                             pitch: degrees(face.pitch), landmarks: points, norm: norm, embedding: text))
    }
    return FacesResult(path: path, ok: true, error: nil, width: w, height: h, engine: faceEngineID, model: modelID,
                       faces: faces)
}

/// Vision's box (normalised, bottom-left origin, sometimes reaching past the frame) as (x, y, w, h) with a
/// top-left origin, cut to the unit square; nil when nothing of it lies inside.
private func unitBox(_ bb: CGRect) -> (Double, Double, Double, Double)? {
    let x = Double(bb.origin.x), y = 1 - Double(bb.origin.y + bb.height)
    let x0 = max(x, 0), y0 = max(y, 0)
    let x1 = min(x + Double(bb.width), 1), y1 = min(y + Double(bb.height), 1)
    guard x1 > x0, y1 > y0 else { return nil }
    return (x0, y0, x1 - x0, y1 - y0)
}

/// The result for the same face: the same uuid, else the best bounding-box IoU of at least 0.9.
private func matching(_ face: VNFaceObservation, _ results: [VNFaceObservation]) -> VNFaceObservation? {
    if let same = results.first(where: { $0.uuid == face.uuid }) { return same }
    var best: VNFaceObservation?
    var bestIoU = 0.9
    for r in results {
        let v = iou(r.boundingBox, face.boundingBox)
        if v >= bestIoU {
            best = r
            bestIoU = v
        }
    }
    return best
}

private func iou(_ a: CGRect, _ b: CGRect) -> Double {
    let i = a.intersection(b)
    if i.isNull || i.isEmpty { return 0 }
    let inter = Double(i.width * i.height)
    let union = Double(a.width * a.height + b.width * b.height) - inter
    return union > 0 ? inter / union : 0
}

/// Vision's angle in radians as degrees; 0 when Vision gave none.
private func degrees(_ radians: NSNumber?) -> Double {
    guard let r = radians else { return 0 }
    return r.doubleValue * 180 / Double.pi
}

/// Runs the model on one input tensor: the embedding as embedHalfBase64 text, and its norm.
private func embedFace(_ model: MLModel, _ tensor: MLMultiArray) throws -> (String, Double) {
    let input = try MLDictionaryFeatureProvider(dictionary: ["data": MLFeatureValue(multiArray: tensor)])
    let output = try model.prediction(from: input)
    guard let e = output.featureValue(for: "embedding")?.multiArrayValue, e.count == faceDims else {
        throw FaceFailure(message: "face model gave no embedding")
    }
    var v = [Float](repeating: 0, count: faceDims)
    for i in 0..<faceDims {
        v[i] = e[i].floatValue
    }
    let (text, norm) = embedHalfBase64(v)
    if text.isEmpty {
        throw FaceFailure(message: "face model gave an embedding of length zero")
    }
    return (text, norm)
}

/// L2-normalises e and encodes it as base64 (standard alphabet, padded) of little-endian IEEE half
/// floats. Returns the text and the norm before normalising; ("", 0) when the norm is zero or not finite.
func embedHalfBase64(_ e: [Float]) -> (String, Double) {
    let norm = e.reduce(0.0) { $0 + Double($1) * Double($1) }.squareRoot()
    guard norm > 0, norm.isFinite else { return ("", 0) }
    var bytes = [UInt8]()
    bytes.reserveCapacity(2 * e.count)
    for v in e {
        let b = halfBits(Float(Double(v) / norm))
        bytes.append(UInt8(b & 0xff))
        bytes.append(UInt8(b >> 8))
    }
    return (Data(bytes).base64EncodedString(), norm)
}

/// f as IEEE-754 binary16 bits, rounded to nearest even (the same conversion as halfBits in
/// server/vision/half.go): too large becomes infinity, too small becomes zero, a NaN stays a NaN.
func halfBits(_ f: Float) -> UInt16 {
    let x = f.bitPattern
    let sign = UInt16(truncatingIfNeeded: x >> 16) & 0x8000
    let exp = Int((x >> 23) & 0xff) // biased by 127
    let mant = x & 0x7fffff
    func roundEven(_ kept: UInt32, _ rest: UInt32, _ n: UInt32) -> UInt32 {
        let half = UInt32(1) << (n - 1)
        return rest > half || (rest == half && kept & 1 == 1) ? kept + 1 : kept
    }
    if exp == 0xff && mant != 0 { return sign | 0x7e00 } // NaN
    if exp >= 127 + 16 { return sign | 0x7c00 } // |f| >= 2^16, or infinity
    if exp >= 127 - 14 { // a normal half; rounding up may carry into the exponent, up to infinity
        let h = UInt32(exp - 127 + 15) << 10 | mant >> 13
        return sign | UInt16(roundEven(h, mant & 0x1fff, 13))
    }
    if exp >= 127 - 25 { // a half subnormal (units of 2^-24); rounding up may reach the smallest normal
        let full = mant | 0x800000
        let shift = UInt32(126 - exp)
        return sign | UInt16(roundEven(full >> shift, full & ((1 << shift) - 1), shift))
    }
    return sign // below half of 2^-24, or a float subnormal
}

/// The fixed self-test input, shared with check_auraface.py: at index c*112*112 + y*112 + x the value is
/// (u - 127.5) / 127.5 with u = (x*37 + y*101 + c*59 + ((x ^ y) & 31) * 13) % 256.
private func patternTensor() throws -> MLMultiArray {
    let arr = try MLMultiArray(shape: [1, 3, 112, 112], dataType: .float32)
    let out = arr.dataPointer.bindMemory(to: Float.self, capacity: 3 * 112 * 112)
    for c in 0..<3 {
        for y in 0..<112 {
            for x in 0..<112 {
                let u = (x * 37 + y * 101 + c * 59 + ((x ^ y) & 31) * 13) % 256
                out[c * 112 * 112 + y * 112 + x] = (Float(u) - 127.5) / 127.5
            }
        }
    }
    return arr
}

/// The alignment maths: the template maps onto itself as (1, 0, 0, 0), and a copy of it rotated by 30°,
/// scaled by 2 and moved by (10, -5) maps back onto it with a residual under 1e-6. And the point order:
/// for a face turned by 0°, 95°, 180° or 265° (a copy of the template turned so, scaled by 2 and moved by
/// (10, -5), with outer-lip points around its mouth), orderFive gives a set that maps back onto the
/// template with a residual under 1e-6 whichever eye it is given first. A mirrored set cannot: the
/// similarity has no reflection.
private func alignmentHolds() -> Bool {
    let same = similarity(arcface, arcface)
    guard abs(same.0 - 1) < 1e-9, abs(same.1) < 1e-9, abs(same.2) < 1e-9, abs(same.3) < 1e-9 else {
        return false
    }
    func moved(_ pts: [(Double, Double)], _ degrees: Double) -> [(Double, Double)] {
        let t = degrees * Double.pi / 180
        return pts.map { (2 * (cos(t) * $0.0 - sin(t) * $0.1) + 10, 2 * (sin(t) * $0.0 + cos(t) * $0.1) - 5) }
    }
    func residual(_ src: [(Double, Double)]) -> Double {
        let (a, b, tx, ty) = similarity(src, arcface)
        var worst = 0.0
        for (p, q) in zip(src, arcface) {
            worst = max(worst, abs(a * p.0 - b * p.1 + tx - q.0), abs(b * p.0 + a * p.1 + ty - q.1))
        }
        return worst
    }
    guard residual(moved(arcface, 30)) < 1e-6 else { return false }
    // Outer lips: both corners, then points along the upper and the lower lip.
    let (m1, m2) = (arcface[3], arcface[4])
    let mid = ((m1.0 + m2.0) / 2, (m1.1 + m2.1) / 2)
    let lips = [m1, (mid.0 - 7, mid.1 - 3), (mid.0, mid.1 - 4), (mid.0 + 7, mid.1 - 3), m2,
                (mid.0 + 6, mid.1 + 4), (mid.0, mid.1 + 6), (mid.0 - 6, mid.1 + 4)]
    for degrees in [0.0, 95, 180, 265] {
        let face = moved(arcface, degrees), mouth = moved(lips, degrees)
        for (eyeA, eyeB) in [(face[0], face[1]), (face[1], face[0])] {
            let five = orderFive(eyeA: eyeA, eyeB: eyeB, nose: face[2], lips: mouth)
            guard residual(five) < 1e-6 else { return false }
        }
    }
    return true
}

/// Least-squares similarity transform src -> dst: returns (a, b, tx, ty) with
/// x' = a*x - b*y + tx, y' = b*x + a*y + ty (same as skimage SimilarityTransform / Umeyama, no reflection).
func similarity(_ src: [(Double, Double)], _ dst: [(Double, Double)]) -> (Double, Double, Double, Double) {
    let n = Double(src.count)
    let msx = src.map { $0.0 }.reduce(0, +) / n, msy = src.map { $0.1 }.reduce(0, +) / n
    let mdx = dst.map { $0.0 }.reduce(0, +) / n, mdy = dst.map { $0.1 }.reduce(0, +) / n
    var num1 = 0.0, num2 = 0.0, den = 0.0
    for i in 0..<src.count {
        let px = src[i].0 - msx, py = src[i].1 - msy
        let qx = dst[i].0 - mdx, qy = dst[i].1 - mdy
        num1 += px * qx + py * qy
        num2 += px * qy - py * qx
        den += px * px + py * py
    }
    let a = num1 / den, b = num2 / den
    return (a, b, mdx - (a * msx - b * msy), mdy - (b * msx + a * msy))
}

/// RGBA8 pixels of the image, drawn in its own RGB colour space (no colour matching) when possible.
func rgba(_ img: CGImage) -> (UnsafeMutablePointer<UInt8>, Int, Int) {
    let w = img.width, h = img.height
    let buf = UnsafeMutablePointer<UInt8>.allocate(capacity: w * h * 4)
    let cs = (img.colorSpace?.model == .rgb ? img.colorSpace : nil) ?? CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(data: buf, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: cs,
                        bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
    ctx.draw(img, in: CGRect(x: 0, y: 0, width: w, height: h))
    return (buf, w, h)
}

/// Warps the face into a [1,3,112,112] float32 tensor, RGB planar, (v-127.5)/127.5, bilinear, border 0.
func alignedTensor(_ px: UnsafeMutablePointer<UInt8>, _ w: Int, _ h: Int, _ pts: [(Double, Double)]) throws -> MLMultiArray {
    let (a, b, tx, ty) = similarity(pts, arcface)
    // inverse of [a -b; b a] is [a b; -b a] / (a^2+b^2)
    let d = a * a + b * b
    let arr = try MLMultiArray(shape: [1, 3, 112, 112], dataType: .float32)
    let out = arr.dataPointer.bindMemory(to: Float.self, capacity: 3 * 112 * 112)
    let plane = 112 * 112
    for y in 0..<112 {
        for x in 0..<112 {
            let u = Double(x) - tx, v = Double(y) - ty
            let sx = (a * u + b * v) / d, sy = (-b * u + a * v) / d
            let x0 = Int(floor(sx)), y0 = Int(floor(sy))
            let fx = sx - Double(x0), fy = sy - Double(y0)
            for c in 0..<3 {
                func p(_ xx: Int, _ yy: Int) -> Double {
                    if xx < 0 || yy < 0 || xx >= w || yy >= h { return 0 }
                    return Double(px[(yy * w + xx) * 4 + c])
                }
                let val = (p(x0, y0) * (1 - fx) + p(x0 + 1, y0) * fx) * (1 - fy)
                        + (p(x0, y0 + 1) * (1 - fx) + p(x0 + 1, y0 + 1) * fx) * fy
                out[c * plane + y * 112 + x] = Float((val - 127.5) / 127.5)
            }
        }
    }
    return arr
}

/// Five ArcFace points (top-left pixel coords, in orderFive's order) from Vision 76-point landmarks;
/// nil if missing. The nose is the mean of the nose region's points.
func fivePoints(_ f: VNFaceObservation, _ w: Int, _ h: Int) -> [(Double, Double)]? {
    guard let lm = f.landmarks else { return nil }
    let size = CGSize(width: w, height: h)
    func pts(_ r: VNFaceLandmarkRegion2D?) -> [(Double, Double)]? {
        guard let r = r, r.pointCount > 0 else { return nil }
        return r.pointsInImage(imageSize: size).map { (Double($0.x), Double(h) - Double($0.y)) }
    }
    guard let le = pts(lm.leftPupil) ?? pts(lm.leftEye), let re = pts(lm.rightPupil) ?? pts(lm.rightEye),
          let lips = pts(lm.outerLips), let n = pts(lm.nose) else { return nil }
    return orderFive(eyeA: meanPoint(le), eyeB: meanPoint(re), nose: meanPoint(n), lips: lips)
}

/// The five points in template order from two eye centres (in either order), the nose and the outer-lip
/// points (top-left pixel coordinates; lips not empty). The eyes are ordered so that the mouth lies
/// clockwise of the eye axis e1 → e2, as on the template: cross(e2 − e1, mean(lips) − eye midpoint) ≥ 0.
/// e1 is then the eye on the image left once the face is turned upright, whatever the face's roll. The
/// mouth corners are the lip points with the least and the greatest projection on e2 − e1. (Ordering the
/// eyes by image x instead mirrors a face rolled past about 90°, and a mirrored set has no similarity onto
/// the template.)
func orderFive(eyeA: (Double, Double), eyeB: (Double, Double), nose: (Double, Double),
               lips: [(Double, Double)]) -> [(Double, Double)] {
    var e1 = eyeA, e2 = eyeB
    let mouth = meanPoint(lips), eyes = ((e1.0 + e2.0) / 2, (e1.1 + e2.1) / 2)
    if (e2.0 - e1.0) * (mouth.1 - eyes.1) - (e2.1 - e1.1) * (mouth.0 - eyes.0) < 0 { swap(&e1, &e2) }
    let ux = e2.0 - e1.0, uy = e2.1 - e1.1
    let proj = lips.map { ($0, $0.0 * ux + $0.1 * uy) }
    let m1 = proj.min { $0.1 < $1.1 }!.0, m2 = proj.max { $0.1 < $1.1 }!.0
    return [e1, e2, nose, m1, m2]
}

/// The mean of p (not empty).
private func meanPoint(_ p: [(Double, Double)]) -> (Double, Double) {
    (p.map { $0.0 }.reduce(0, +) / Double(p.count), p.map { $0.1 }.reduce(0, +) / Double(p.count))
}
