import Flutter
import UIKit
import UserNotifications

/// Apple push for 调度助手: what the assistant says while the app is closed.
///
/// Dart asks over "renwocun/push":
/// - "register": asks the owner once for permission, then registers with
///   APNs; the token comes back as "token" {token, env}.
/// - "takeOpened": whether the app was opened by tapping a notification
///   (a cold start taps before Dart listens), then forgets it.
/// - "setAssistantVisible": while the 助手 page is on screen its own news
///   shows there, not as a banner.
final class PushNotifications: NSObject {
  static let shared = PushNotifications()

  private var channel: FlutterMethodChannel?
  private var opened: String?
  private var assistantVisible = false

  /// Where the token is valid: a debug build talks to Apple's sandbox, a
  /// TestFlight or App Store build to production.
  static var environment: String {
    #if DEBUG
      return "sandbox"
    #else
      return "production"
    #endif
  }

  func register(binaryMessenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: "renwocun/push", binaryMessenger: binaryMessenger)
    channel.setMethodCallHandler { [weak self] call, result in
      guard let self else { return }
      switch call.method {
      case "register":
        self.requestAndRegister(result: result)
      case "takeOpened":
        result(self.opened)
        self.opened = nil
      case "setAssistantVisible":
        self.assistantVisible = (call.arguments as? Bool) ?? false
        result(nil)
      default:
        result(FlutterMethodNotImplemented)
      }
    }
    self.channel = channel
  }

  private func requestAndRegister(result: @escaping FlutterResult) {
    let center = UNUserNotificationCenter.current()
    center.requestAuthorization(options: [.alert, .sound, .badge]) { granted, _ in
      DispatchQueue.main.async {
        if granted {
          UIApplication.shared.registerForRemoteNotifications()
        }
        result(granted)
      }
    }
  }

  func gotToken(_ deviceToken: Data) {
    let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
    channel?.invokeMethod("token", arguments: ["token": hex, "env": Self.environment])
  }

  func failed(_ error: Error) {
    channel?.invokeMethod("failed", arguments: error.localizedDescription)
  }

  /// A notification was tapped.
  func tapped(_ userInfo: [AnyHashable: Any]) {
    guard let what = userInfo["open"] as? String else { return }
    opened = what
    channel?.invokeMethod("openedAvailable", arguments: nil)
  }

  /// How a notification shows while the app is in front.
  func presentation(for userInfo: [AnyHashable: Any]) -> UNNotificationPresentationOptions {
    if assistantVisible && (userInfo["open"] as? String) == "dispatch" {
      return []
    }
    return [.banner, .list, .sound]
  }
}
