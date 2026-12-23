import Flutter
import Foundation
import Photos
import UIKit

final class BackgroundUploadManager: NSObject, URLSessionDelegate, URLSessionTaskDelegate, URLSessionDataDelegate {
  static let shared = BackgroundUploadManager()

  private let channelName = "renwocun/background_upload"
  private let sessionIdentifier = "com.chengxu.renwocun.background-upload"
  private let taskMapKey = "renwocun.backgroundUpload.tasks"
  private let completedKey = "renwocun.backgroundUpload.completedAssetIds"
  private let failedKey = "renwocun.backgroundUpload.failedAssetIds"
  private let failureDetailsKey = "renwocun.backgroundUpload.failureDetails"
  // Chunked (resumable) uploads driven natively so they survive lock screen,
  // suspension and app termination.
  private let chunkedDescriptorsKey = "renwocun.backgroundUpload.chunkedDescriptors"
  private let chunkedChunkBytes: Int64 = 32 * 1024 * 1024
  private let chunkedMaxRetries = 60
  private let descriptorLock = NSLock()
  // Response bodies keyed by taskIdentifier; only touched on the session's
  // serial delegate queue.
  private var responseBodies: [Int: Data] = [:]
  private var backgroundCompletionHandler: (() -> Void)?
  private var channel: FlutterMethodChannel?
  private var extendedTask: UIBackgroundTaskIdentifier = .invalid

  private lazy var session: URLSession = {
    let config = URLSessionConfiguration.background(withIdentifier: sessionIdentifier)
    config.sessionSendsLaunchEvents = true
    config.waitsForConnectivity = true
    config.isDiscretionary = false
    config.timeoutIntervalForRequest = 120
    config.timeoutIntervalForResource = 60 * 60
    return URLSession(configuration: config, delegate: self, delegateQueue: nil)
  }()

  func register(binaryMessenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: channelName, binaryMessenger: binaryMessenger)
    channel.setMethodCallHandler { [weak self] call, result in
      guard let self else { return }
      switch call.method {
      case "enqueuePhotoUpload":
        self.enqueue(call: call, result: result)
      case "enqueueChunkedUpload":
        self.enqueueChunked(call: call, result: result)
      case "drainCompletedAssetIds":
        result(self.drainCompletedAssetIds())
      case "drainFailedAssetIds":
        result(self.drainFailedAssetIds())
      case "drainFailureDetails":
        result(self.drainFailureDetails())
      case "originResourceInfo":
        // Pre-flight for exporting an original: its resource sizes and the
        // free space the copy must fit in. Off the platform thread — the
        // PhotoKit fetch can take a moment on a large library.
        let assetId = (call.arguments as? [String: Any])?["assetId"] as? String ?? ""
        DispatchQueue.global(qos: .userInitiated).async {
          let info = OriginResourceProbe.info(assetId: assetId)
          DispatchQueue.main.async { result(info) }
        }
      case "appVersion":
        // Read straight from the installed bundle rather than a Dart constant,
        // so what the screen shows is always the build actually running — a
        // hardcoded string can drift from the binary that got shipped.
        let info = Bundle.main.infoDictionary
        result([
          "version": info?["CFBundleShortVersionString"] as? String ?? "",
          "build": info?["CFBundleVersion"] as? String ?? "",
        ])
      case "setIdleTimerDisabled":
        // Keep the screen awake during an active backup run: the Dart upload
        // loop (large videos) only runs in the foreground, and auto-lock
        // suspends the app mid-transfer.
        let disabled = (call.arguments as? [String: Any])?["disabled"] as? Bool ?? false
        DispatchQueue.main.async {
          UIApplication.shared.isIdleTimerDisabled = disabled
        }
        result(nil)
      default:
        result(FlutterMethodNotImplemented)
      }
    }
    self.channel = channel
    resumeChunkedUploads()
    observeLifecycleForExtendedExecution()
    DispatchQueue.global(qos: .utility).async { [weak self] in
      self?.cleanupStaleStaging()
    }
  }

  /// Delete staging files (multipart bodies, chunk slices) older than 48h —
  /// leftovers from crashed or killed runs that no live task references.
  private func cleanupStaleStaging() {
    guard let dir = try? uploadDirectory() else { return }
    let cutoff = Date().addingTimeInterval(-48 * 3600)
    let fm = FileManager.default
    guard let files = try? fm.contentsOfDirectory(
      at: dir, includingPropertiesForKeys: [.contentModificationDateKey]
    ) else { return }
    for url in files {
      let mtime = (try? url.resourceValues(forKeys: [.contentModificationDateKey]))?
        .contentModificationDate
      if let mtime, mtime < cutoff {
        try? fm.removeItem(at: url)
      }
    }
  }

  /// Buy the Dart feeding loop extra execution time after lock/switch-away:
  /// iOS grants ~30s+ of background runtime on request, during which more
  /// photos get enqueued into the system upload queue.
  private func observeLifecycleForExtendedExecution() {
    NotificationCenter.default.addObserver(
      forName: UIApplication.didEnterBackgroundNotification,
      object: nil, queue: .main
    ) { [weak self] _ in self?.beginExtendedExecution() }
    NotificationCenter.default.addObserver(
      forName: UIApplication.willEnterForegroundNotification,
      object: nil, queue: .main
    ) { [weak self] _ in self?.endExtendedExecution() }
  }

  private func beginExtendedExecution() {
    guard extendedTask == .invalid else { return }
    extendedTask = UIApplication.shared.beginBackgroundTask(withName: "renwocun-backup-feed") {
      [weak self] in self?.endExtendedExecution()
    }
  }

  private func endExtendedExecution() {
    if extendedTask != .invalid {
      UIApplication.shared.endBackgroundTask(extendedTask)
      extendedTask = .invalid
    }
  }

  func handleEventsForBackgroundSession(completionHandler: @escaping () -> Void) {
    backgroundCompletionHandler = completionHandler
    _ = session
    resumeChunkedUploads()
  }

  private func enqueue(call: FlutterMethodCall, result: @escaping FlutterResult) {
    guard let args = call.arguments as? [String: Any],
          let serverUrl = args["serverUrl"] as? String,
          let assetId = args["assetId"] as? String,
          let filePath = args["filePath"] as? String,
          let filename = args["filename"] as? String,
          let takenAt = args["takenAt"] as? String,
          let checksum = args["checksum"] as? String else {
      result(FlutterError(code: "invalid_args", message: "Missing upload arguments", details: nil))
      return
    }

    let localAlbums = args["localAlbums"] as? String ?? "[]"
    let deviceId = args["deviceId"] as? String
    let sourceURL = URL(fileURLWithPath: filePath)

    // Building the multipart body copies the entire source file (videos can be
    // multiple GB), so it must stay off the platform thread.
    DispatchQueue.global(qos: .utility).async { [weak self] in
      guard let self else { return }
      do {
        let bodyURL = try self.makeMultipartBody(
          sourceURL: sourceURL,
          assetId: assetId,
          filename: filename,
          takenAt: takenAt,
          checksum: checksum,
          localAlbums: localAlbums
        )

        guard let uploadURL = URL(string: serverUrl)?.appendingPathComponent("api/photos/upload") else {
          throw NSError(domain: "BackgroundUpload", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid server URL"])
        }

        let boundary = bodyURL.deletingPathExtension().lastPathComponent
        var request = URLRequest(url: uploadURL)
        request.httpMethod = "POST"
        request.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        if let deviceId, !deviceId.isEmpty {
          request.setValue(deviceId, forHTTPHeaderField: "X-Device-ID")
        }
        // Long-lived device credential rather than the account token: this
        // session uploads while the app is suspended, where nothing can refresh
        // an expiring credential.
        if let deviceToken = args["deviceToken"] as? String, !deviceToken.isEmpty {
          request.setValue(deviceToken, forHTTPHeaderField: "X-Device-Token")
        }
        // Mark relay uploads so the node rate-limits them (LAN/P2P are not).
        if serverUrl.hasPrefix("https://") {
          request.setValue("1", forHTTPHeaderField: "X-Relay")
        }

        guard FileManager.default.fileExists(atPath: bodyURL.path) else {
          throw NSError(domain: "BackgroundUpload", code: 2,
                        userInfo: [NSLocalizedDescriptionKey: "body file missing"])
        }
        var task: URLSessionUploadTask?
        // CFNetwork can @throw here (bad/missing file) and crash the app; catch it.
        if let ex = RWCCatchNSException({
          task = self.session.uploadTask(with: request, fromFile: bodyURL)
        }) { throw ex }
        guard let task = task else {
          throw NSError(domain: "BackgroundUpload", code: 3,
                        userInfo: [NSLocalizedDescriptionKey: "uploadTask nil"])
        }
        task.taskDescription = assetId
        self.saveTask(taskId: task.taskIdentifier, assetId: assetId, bodyPath: bodyURL.path)
        task.resume()
        DispatchQueue.main.async { result(nil) }
      } catch {
        DispatchQueue.main.async {
          result(FlutterError(code: "enqueue_failed", message: error.localizedDescription, details: nil))
        }
      }
    }
  }

  private func makeMultipartBody(
    sourceURL: URL,
    assetId: String,
    filename: String,
    takenAt: String,
    checksum: String,
    localAlbums: String
  ) throws -> URL {
    try ensureDiskSpace(for: sourceURL)

    let boundary = "renwocun-\(UUID().uuidString)"
    let dir = try uploadDirectory()
    let bodyURL = dir.appendingPathComponent("\(boundary).upload")
    FileManager.default.createFile(atPath: bodyURL.path, contents: nil)
    let handle = try FileHandle(forWritingTo: bodyURL)
    defer { try? handle.close() }

    func write(_ string: String) throws {
      if let data = string.data(using: .utf8) {
        try writeData(handle, data)
      }
    }

    let fields = [
      ("filename", filename),
      ("asset_id", assetId),
      ("taken_at", takenAt),
      ("checksum", checksum),
      ("local_albums", localAlbums),
    ]
    for (name, value) in fields {
      try write("--\(boundary)\r\n")
      try write("Content-Disposition: form-data; name=\"\(name)\"\r\n\r\n")
      try write("\(value)\r\n")
    }

    try write("--\(boundary)\r\n")
    try write("Content-Disposition: form-data; name=\"file\"; filename=\"\(filename)\"\r\n")
    try write("Content-Type: \(contentType(for: filename))\r\n\r\n")

    let read = try FileHandle(forReadingFrom: sourceURL)
    defer { try? read.close() }
    while true {
      let data = try readChunk(read, length: 1024 * 1024)
      if data.isEmpty { break }
      try writeData(handle, data)
    }
    try write("\r\n--\(boundary)--\r\n")
    return bodyURL
  }

  // FileHandle's legacy write/readData raise unrecoverable ObjC exceptions on
  // I/O failure (e.g. disk full while copying a multi-GB video); the throwing
  // variants surface a catchable error so enqueue fails cleanly instead of
  // crashing the app.
  private func writeData(_ handle: FileHandle, _ data: Data) throws {
    if #available(iOS 13.4, *) {
      try handle.write(contentsOf: data)
    } else {
      handle.write(data)
    }
  }

  private func readChunk(_ handle: FileHandle, length: Int) throws -> Data {
    if #available(iOS 13.4, *) {
      return try handle.read(upToCount: length) ?? Data()
    }
    return handle.readData(ofLength: length)
  }

  private func ensureDiskSpace(for sourceURL: URL) throws {
    let fm = FileManager.default
    guard let sourceSize = (try? fm.attributesOfItem(atPath: sourceURL.path)[.size]) as? Int64,
          let free = (try? fm.attributesOfFileSystem(forPath: NSHomeDirectory())[.systemFreeSize]) as? Int64 else {
      return
    }
    // Keep a 256 MB margin so building the body copy never exhausts the disk.
    if free < sourceSize + 256 * 1024 * 1024 {
      throw NSError(
        domain: "BackgroundUpload",
        code: 2,
        userInfo: [NSLocalizedDescriptionKey: "Insufficient disk space to stage upload (need \(sourceSize) bytes)"]
      )
    }
  }

  private func contentType(for filename: String) -> String {
    let ext = URL(fileURLWithPath: filename).pathExtension.lowercased()
    switch ext {
    case "mov":
      return "video/quicktime"
    case "mp4", "m4v":
      return "video/mp4"
    case "heic":
      return "image/heic"
    case "heif":
      return "image/heif"
    case "jpg", "jpeg":
      return "image/jpeg"
    case "png":
      return "image/png"
    default:
      return "application/octet-stream"
    }
  }

  private func uploadDirectory() throws -> URL {
    let base = try FileManager.default.url(
      for: .applicationSupportDirectory,
      in: .userDomainMask,
      appropriateFor: nil,
      create: true
    )
    let dir = base.appendingPathComponent("BackgroundUploads", isDirectory: true)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
  }

  func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
    responseBodies[dataTask.taskIdentifier, default: Data()].append(data)
  }

  func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
    let body = responseBodies.removeValue(forKey: task.taskIdentifier)

    if let desc = task.taskDescription, desc.contains("|") {
      handleChunkedCompletion(desc: desc, task: task, body: body, error: error)
      return
    }

    let status = (task.response as? HTTPURLResponse)?.statusCode ?? 0
    let record = taskRecord(taskId: task.taskIdentifier)
    let assetId = task.taskDescription ?? record?["assetId"]
    if let bodyPath = record?["bodyPath"] {
      try? FileManager.default.removeItem(atPath: bodyPath)
    }
    removeTask(taskId: task.taskIdentifier)

    guard let assetId else { return }
    if error == nil && isSuccessfulUploadStatus(status) {
      appendUnique(assetId, key: completedKey)
      clearFailureDetail(assetId: assetId)
      notifyDart("uploadCompleted", assetId: assetId)
    } else {
      appendUnique(assetId, key: failedKey)
      saveFailureDetail(assetId: assetId, status: status, error: error)
      notifyDart("uploadFailed", assetId: assetId)
    }
  }

  /// Tell the Dart side right away, so the grid flips to a checkmark when the
  /// upload finishes rather than up to a poll interval later. Best effort: with
  /// the app suspended there is nobody listening, and the poll on the next
  /// foreground picks the result up from UserDefaults as before.
  private func notifyDart(_ event: String, assetId: String) {
    DispatchQueue.main.async { [weak self] in
      self?.channel?.invokeMethod(event, arguments: assetId)
    }
  }

  // MARK: - Chunked resumable uploads

  private func enqueueChunked(call: FlutterMethodCall, result: @escaping FlutterResult) {
    guard let args = call.arguments as? [String: Any],
          let serverUrl = args["serverUrl"] as? String,
          let assetId = args["assetId"] as? String,
          let filePath = args["filePath"] as? String,
          let uploadId = args["uploadId"] as? String,
          let size = args["size"] as? NSNumber,
          let offset = args["offset"] as? NSNumber else {
      result(FlutterError(code: "invalid_args", message: "Missing chunked upload arguments", details: nil))
      return
    }
    var descriptor: [String: Any] = [
      "serverUrl": serverUrl,
      "assetId": assetId,
      "sourcePath": filePath,
      "size": size,
      "offset": offset,
      "retries": 0,
    ]
    if let deviceToken = args["deviceToken"] as? String {
      descriptor["deviceToken"] = deviceToken
    }
    if let deviceId = args["deviceId"] as? String {
      descriptor["deviceId"] = deviceId
    }
    setChunkedDescriptor(uploadId, descriptor)
    advanceChunkedUpload(uploadId: uploadId)
    result(nil)
  }

  /// Slice and enqueue the next chunk (or the completion request) for the
  /// given upload. Runs off the calling thread; safe to invoke repeatedly —
  /// stale calls for finished uploads are no-ops.
  private func advanceChunkedUpload(uploadId: String) {
    DispatchQueue.global(qos: .utility).async { [weak self] in
      self?.performAdvance(uploadId: uploadId)
    }
  }

  private func performAdvance(uploadId: String) {
    guard let d = chunkedDescriptor(uploadId),
          let serverUrl = d["serverUrl"] as? String,
          let sourcePath = d["sourcePath"] as? String else { return }
    let size = (d["size"] as? NSNumber)?.int64Value ?? 0
    let offset = (d["offset"] as? NSNumber)?.int64Value ?? 0
    let retries = (d["retries"] as? NSNumber)?.intValue ?? 0
    if retries > 0 {
      // Back off a little so a flaky link doesn't produce a hot retry loop.
      Thread.sleep(forTimeInterval: min(30, Double(retries) * 2))
    }

    if offset >= size {
      enqueueChunkedFinish(uploadId: uploadId, serverUrl: serverUrl, descriptor: d)
      return
    }

    do {
      let read = try FileHandle(forReadingFrom: URL(fileURLWithPath: sourcePath))
      defer { try? read.close() }
      if #available(iOS 13.4, *) {
        try read.seek(toOffset: UInt64(offset))
      } else {
        read.seek(toFileOffset: UInt64(offset))
      }
      let length = Int(min(chunkedChunkBytes, size - offset))
      let data = try readChunk(read, length: length)
      if data.isEmpty {
        throw NSError(domain: "BackgroundUpload", code: 3, userInfo: [NSLocalizedDescriptionKey: "source file truncated"])
      }
      let chunkURL = try uploadDirectory().appendingPathComponent("chunk-\(uploadId).bin")
      try data.write(to: chunkURL, options: .atomic)

      guard let url = URL(string: serverUrl)?
        .appendingPathComponent("api/photos/resumable/\(uploadId)"),
        var comps = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
        throw NSError(domain: "BackgroundUpload", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid server URL"])
      }
      comps.queryItems = [URLQueryItem(name: "offset", value: String(offset))]
      var request = URLRequest(url: comps.url!)
      request.httpMethod = "PUT"
      request.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
      if let deviceToken = d["deviceToken"] as? String, !deviceToken.isEmpty {
        request.setValue(deviceToken, forHTTPHeaderField: "X-Device-Token")
      }
      if let deviceId = d["deviceId"] as? String, !deviceId.isEmpty {
        request.setValue(deviceId, forHTTPHeaderField: "X-Device-ID")
      }
      // Mark relay uploads so the node rate-limits them (LAN/P2P are not marked).
      if serverUrl.hasPrefix("https://") {
        request.setValue("1", forHTTPHeaderField: "X-Relay")
      }
      var task: URLSessionUploadTask?
      if let ex = RWCCatchNSException({
        task = session.uploadTask(with: request, fromFile: chunkURL)
      }) { throw ex }
      guard let task = task else {
        throw NSError(domain: "BackgroundUpload", code: 3,
                      userInfo: [NSLocalizedDescriptionKey: "chunk uploadTask nil"])
      }
      task.taskDescription = "chunk|\(uploadId)"
      task.resume()
    } catch {
      failChunkedUpload(uploadId: uploadId, reason: error.localizedDescription)
    }
  }

  private func enqueueChunkedFinish(uploadId: String, serverUrl: String, descriptor d: [String: Any]) {
    do {
      guard let url = URL(string: serverUrl)?
        .appendingPathComponent("api/photos/resumable/\(uploadId)/complete") else {
        throw NSError(domain: "BackgroundUpload", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid server URL"])
      }
      // Background sessions only upload from files; use an empty body file.
      let emptyURL = try uploadDirectory().appendingPathComponent("finish-\(uploadId).bin")
      try Data().write(to: emptyURL, options: .atomic)
      var request = URLRequest(url: url)
      request.httpMethod = "POST"
      if let deviceToken = d["deviceToken"] as? String, !deviceToken.isEmpty {
        request.setValue(deviceToken, forHTTPHeaderField: "X-Device-Token")
      }
      if let deviceId = d["deviceId"] as? String, !deviceId.isEmpty {
        request.setValue(deviceId, forHTTPHeaderField: "X-Device-ID")
      }
      // Mark relay uploads so the node rate-limits them (LAN/P2P are not marked).
      if serverUrl.hasPrefix("https://") {
        request.setValue("1", forHTTPHeaderField: "X-Relay")
      }
      var task: URLSessionUploadTask?
      if let ex = RWCCatchNSException({
        task = session.uploadTask(with: request, fromFile: emptyURL)
      }) { throw ex }
      guard let task = task else {
        throw NSError(domain: "BackgroundUpload", code: 3,
                      userInfo: [NSLocalizedDescriptionKey: "finish uploadTask nil"])
      }
      task.taskDescription = "finish|\(uploadId)"
      task.resume()
    } catch {
      failChunkedUpload(uploadId: uploadId, reason: error.localizedDescription)
    }
  }

  private func handleChunkedCompletion(desc: String, task: URLSessionTask, body: Data?, error: Error?) {
    let parts = desc.split(separator: "|", maxSplits: 1)
    guard parts.count == 2 else { return }
    let kind = String(parts[0])
    let uploadId = String(parts[1])
    let status = (task.response as? HTTPURLResponse)?.statusCode ?? 0

    if kind == "chunk" {
      if let dir = try? uploadDirectory() {
        try? FileManager.default.removeItem(at: dir.appendingPathComponent("chunk-\(uploadId).bin"))
      }
      // 409 also carries the server's authoritative offset — resync from it.
      if error == nil, status == 200 || status == 409, let offset = parseOffset(body) {
        updateChunkedDescriptor(uploadId) {
          $0["offset"] = NSNumber(value: offset)
          $0["retries"] = 0
        }
        advanceChunkedUpload(uploadId: uploadId)
        return
      }
      if error == nil, status >= 400 {
        // The server actively rejected the chunk (lost session, over-size…):
        // give up and let the Dart side restart the file on its next run.
        failChunkedUpload(uploadId: uploadId, reason: "HTTP \(status)")
        return
      }
      retryChunkedUpload(uploadId: uploadId, reason: error?.localizedDescription ?? "HTTP \(status)")
      return
    }

    // finish
    if let dir = try? uploadDirectory() {
      try? FileManager.default.removeItem(at: dir.appendingPathComponent("finish-\(uploadId).bin"))
    }
    if error == nil, (200...299).contains(status) || status == 409 {
      completeChunkedUpload(uploadId: uploadId)
    } else if error == nil, status >= 400 {
      failChunkedUpload(uploadId: uploadId, reason: "HTTP \(status)")
    } else {
      retryChunkedUpload(uploadId: uploadId, reason: error?.localizedDescription ?? "HTTP \(status)")
    }
  }

  private func retryChunkedUpload(uploadId: String, reason: String) {
    var giveUp = false
    updateChunkedDescriptor(uploadId) {
      let retries = (($0["retries"] as? NSNumber)?.intValue ?? 0) + 1
      $0["retries"] = NSNumber(value: retries)
      if retries > chunkedMaxRetries { giveUp = true }
    }
    if giveUp {
      failChunkedUpload(uploadId: uploadId, reason: reason)
    } else {
      advanceChunkedUpload(uploadId: uploadId)
    }
  }

  private func completeChunkedUpload(uploadId: String) {
    guard let d = chunkedDescriptor(uploadId) else { return }
    if let assetId = d["assetId"] as? String {
      appendUnique(assetId, key: completedKey)
      clearFailureDetail(assetId: assetId)
      notifyDart("uploadCompleted", assetId: assetId)
    }
    cleanupChunkedSource(d)
    removeChunkedDescriptor(uploadId)
  }

  private func failChunkedUpload(uploadId: String, reason: String) {
    guard let d = chunkedDescriptor(uploadId) else { return }
    if let assetId = d["assetId"] as? String {
      appendUnique(assetId, key: failedKey)
      // The node's acknowledged offset and the file size ride along, so the
      // app can say how far the upload got ("已传 96 MB / 2.0 GB").
      let sent = (d["offset"] as? NSNumber)?.int64Value ?? 0
      let size = (d["size"] as? NSNumber)?.int64Value ?? 0
      saveFailureDetail(assetId: assetId, status: 0, error: NSError(
        domain: "BackgroundUpload",
        code: 4,
        userInfo: [NSLocalizedDescriptionKey: "\(reason) sent=\(sent) size=\(size)"]
      ))
    }
    cleanupChunkedSource(d)
    removeChunkedDescriptor(uploadId)
  }

  private func cleanupChunkedSource(_ d: [String: Any]) {
    // Only ever delete photo_manager's export-cache copies in our own tmp.
    if let path = d["sourcePath"] as? String, path.contains("/tmp/.") {
      try? FileManager.default.removeItem(atPath: path)
    }
  }

  /// Re-arm uploads that have a descriptor but no in-flight task (e.g. the
  /// app was killed between two chunks).
  private func resumeChunkedUploads() {
    session.getAllTasks { [weak self] tasks in
      guard let self else { return }
      let active = Set(tasks.compactMap { $0.taskDescription })
      for uploadId in self.loadChunkedDescriptors().keys {
        if !active.contains("chunk|\(uploadId)") && !active.contains("finish|\(uploadId)") {
          self.advanceChunkedUpload(uploadId: uploadId)
        }
      }
    }
  }

  private func parseOffset(_ body: Data?) -> Int64? {
    guard let body,
          let obj = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
          let offset = obj["offset"] as? NSNumber else { return nil }
    return offset.int64Value
  }

  private func loadChunkedDescriptors() -> [String: [String: Any]] {
    descriptorLock.lock()
    defer { descriptorLock.unlock() }
    return UserDefaults.standard.dictionary(forKey: chunkedDescriptorsKey) as? [String: [String: Any]] ?? [:]
  }

  private func chunkedDescriptor(_ uploadId: String) -> [String: Any]? {
    loadChunkedDescriptors()[uploadId]
  }

  private func setChunkedDescriptor(_ uploadId: String, _ descriptor: [String: Any]) {
    descriptorLock.lock()
    defer { descriptorLock.unlock() }
    var map = UserDefaults.standard.dictionary(forKey: chunkedDescriptorsKey) as? [String: [String: Any]] ?? [:]
    map[uploadId] = descriptor
    UserDefaults.standard.set(map, forKey: chunkedDescriptorsKey)
  }

  private func updateChunkedDescriptor(_ uploadId: String, _ mutate: (inout [String: Any]) -> Void) {
    descriptorLock.lock()
    defer { descriptorLock.unlock() }
    var map = UserDefaults.standard.dictionary(forKey: chunkedDescriptorsKey) as? [String: [String: Any]] ?? [:]
    guard var descriptor = map[uploadId] else { return }
    mutate(&descriptor)
    map[uploadId] = descriptor
    UserDefaults.standard.set(map, forKey: chunkedDescriptorsKey)
  }

  private func removeChunkedDescriptor(_ uploadId: String) {
    descriptorLock.lock()
    defer { descriptorLock.unlock() }
    var map = UserDefaults.standard.dictionary(forKey: chunkedDescriptorsKey) as? [String: [String: Any]] ?? [:]
    map.removeValue(forKey: uploadId)
    UserDefaults.standard.set(map, forKey: chunkedDescriptorsKey)
  }

  private func isSuccessfulUploadStatus(_ status: Int) -> Bool {
    if (200...299).contains(status) {
      return true
    }
    // The server returns 409 when the exact file checksum is already backed up.
    // For backup state this is a completed asset, not a failed upload.
    return status == 409
  }

  func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
    DispatchQueue.main.async {
      self.backgroundCompletionHandler?()
      self.backgroundCompletionHandler = nil
    }
  }

  private func drainCompletedAssetIds() -> [String] {
    let defaults = UserDefaults.standard
    let ids = defaults.stringArray(forKey: completedKey) ?? []
    defaults.set([], forKey: completedKey)
    return ids
  }

  private func drainFailedAssetIds() -> [String] {
    let defaults = UserDefaults.standard
    let ids = defaults.stringArray(forKey: failedKey) ?? []
    defaults.set([], forKey: failedKey)
    return ids
  }

  private func drainFailureDetails() -> [String: String] {
    let defaults = UserDefaults.standard
    let details = defaults.dictionary(forKey: failureDetailsKey) as? [String: String] ?? [:]
    defaults.set([String: String](), forKey: failureDetailsKey)
    return details
  }

  private func saveTask(taskId: Int, assetId: String, bodyPath: String) {
    var map = UserDefaults.standard.dictionary(forKey: taskMapKey) as? [String: [String: String]] ?? [:]
    map[String(taskId)] = ["assetId": assetId, "bodyPath": bodyPath]
    UserDefaults.standard.set(map, forKey: taskMapKey)
  }

  private func taskRecord(taskId: Int) -> [String: String]? {
    let map = UserDefaults.standard.dictionary(forKey: taskMapKey) as? [String: [String: String]] ?? [:]
    return map[String(taskId)]
  }

  private func removeTask(taskId: Int) {
    var map = UserDefaults.standard.dictionary(forKey: taskMapKey) as? [String: [String: String]] ?? [:]
    map.removeValue(forKey: String(taskId))
    UserDefaults.standard.set(map, forKey: taskMapKey)
  }

  private func appendUnique(_ assetId: String, key: String) {
    let defaults = UserDefaults.standard
    var ids = defaults.stringArray(forKey: key) ?? []
    if !ids.contains(assetId) {
      ids.append(assetId)
      defaults.set(ids, forKey: key)
    }
  }

  private func saveFailureDetail(assetId: String, status: Int, error: Error?) {
    let defaults = UserDefaults.standard
    var details = defaults.dictionary(forKey: failureDetailsKey) as? [String: String] ?? [:]
    let errorMessage = error?.localizedDescription ?? "HTTP \(status)"
    details[assetId] = "status=\(status) error=\(errorMessage)"
    defaults.set(details, forKey: failureDetailsKey)
  }

  private func clearFailureDetail(assetId: String) {
    let defaults = UserDefaults.standard
    var details = defaults.dictionary(forKey: failureDetailsKey) as? [String: String] ?? [:]
    details.removeValue(forKey: assetId)
    defaults.set(details, forKey: failureDetailsKey)
  }
}

/// Facts the app needs before exporting an asset's original: the sizes of the
/// resources photo_manager may copy, the free space the copy has to fit in,
/// and (videos) the copies of it the app already holds. The app refuses at
/// once when it cannot fit (instead of a 20-minute export that fails), and
/// checks the exported file is as long as the original before uploading it.
enum OriginResourceProbe {
  static func info(assetId: String) -> [String: Any] {
    var out: [String: Any] = [:]
    if let free = freeBytes() {
      out["freeBytes"] = NSNumber(value: free)
    }
    guard !assetId.isEmpty,
          let asset = PHAsset.fetchAssets(withLocalIdentifiers: [assetId], options: nil).firstObject
    else {
      out["found"] = false
      return out
    }
    out["found"] = true
    let resources = PHAssetResource.assetResources(for: asset)
    // Same order as photo_manager's origin candidates: an edited asset's
    // rendered full-size resource first, then the original, then the base.
    let order: [PHAssetResourceType]
    switch asset.mediaType {
    case .video:
      order = [.fullSizeVideo, .video, .adjustmentBaseVideo]
    case .image:
      order = [.fullSizePhoto, .photo, .adjustmentBasePhoto, .alternatePhoto]
    default:
      order = []
    }
    var sizes: [NSNumber] = []
    for type in order {
      guard let resource = resources.first(where: { $0.type == type }),
            let size = fileSize(of: resource) else { continue }
      sizes.append(NSNumber(value: size))
    }
    out["candidateSizes"] = sizes
    if asset.mediaType == .video {
      out["leftovers"] = leftoverCopies(assetId: assetId)
    }
    return out
  }

  /// photo_manager's copies of this asset already in tmp/.video. PhotoKit
  /// cannot cancel an origin-video copy, so one the app gave up on can finish
  /// (or stop half way) after the run moved on. That space is the app's own:
  /// the app reuses a complete copy and deletes the rest before it refuses
  /// an export for lack of space. Read-only here.
  private static func leftoverCopies(assetId: String) -> [[String: Any]] {
    let dir = URL(fileURLWithPath: NSTemporaryDirectory())
      .appendingPathComponent(".video", isDirectory: true)
    // photo_manager names a copy "<localIdentifier, / as _>_<modified>_o_…".
    let prefix = assetId.replacingOccurrences(of: "/", with: "_") + "_"
    let fm = FileManager.default
    guard let names = try? fm.contentsOfDirectory(atPath: dir.path) else { return [] }
    var copies: [[String: Any]] = []
    for name in names where name.hasPrefix(prefix) {
      let path = dir.appendingPathComponent(name).path
      guard let attrs = try? fm.attributesOfItem(atPath: path),
            attrs[.type] as? FileAttributeType == .typeRegular,
            let size = attrs[.size] as? NSNumber else { continue }
      copies.append(["path": path, "size": size])
    }
    return copies
  }

  /// PHAssetResource has no public size property; "fileSize" is the
  /// long-standing KVC key. Guarded, so an SDK without it reads as unknown
  /// (the app then skips the space and length checks) instead of crashing.
  private static func fileSize(of resource: PHAssetResource) -> Int64? {
    var value: Any?
    if RWCCatchNSException({ value = resource.value(forKey: "fileSize") }) != nil {
      return nil
    }
    guard let number = value as? NSNumber, number.int64Value > 0 else { return nil }
    return number.int64Value
  }

  /// Space the system will make available for an export the user asked for
  /// (counts purgeable space, as Settings › iPhone Storage does).
  private static func freeBytes() -> Int64? {
    let url = URL(fileURLWithPath: NSTemporaryDirectory())
    guard let values = try? url.resourceValues(forKeys: [.volumeAvailableCapacityForImportantUsageKey]),
          let capacity = values.volumeAvailableCapacityForImportantUsage else { return nil }
    return capacity
  }
}
