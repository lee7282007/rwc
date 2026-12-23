import Flutter
import UIKit

/// What the home screen asks the app to do: the 开始录音 widget opens
/// renwocun://record, and the icon's long-press menu has the same item.
///
/// Both reach the scene. Flutter asks for them over a channel ("takePending"),
/// so one that arrives before Dart is listening — the widget tapped while the
/// app was not running — waits here until it does. Flutter replays the scene's
/// connection options to delegates registered after the scene connected, so a
/// cold start is not missed.
final class LaunchActions: NSObject, FlutterSceneLifeCycleDelegate {
  static let shared = LaunchActions()

  /// The long-press item, as declared in Info.plist (UIApplicationShortcutItems).
  static let recordShortcutType = "com.chengxu.renwocun.record"

  private var channel: FlutterMethodChannel?
  private var pending: String?

  func register(registrar: FlutterPluginRegistrar) {
    let channel = FlutterMethodChannel(
      name: "renwocun/launch_actions", binaryMessenger: registrar.messenger())
    channel.setMethodCallHandler { [weak self] call, result in
      guard call.method == "takePending" else {
        result(FlutterMethodNotImplemented)
        return
      }
      result(self?.pending)
      self?.pending = nil
    }
    self.channel = channel
    registrar.addSceneDelegate(self)
  }

  /// "record" for renwocun://record; nil for anything else.
  static func action(for url: URL) -> String? {
    url.scheme == "renwocun" && url.host == "record" ? "record" : nil
  }

  private func arrived(_ action: String) {
    pending = action
    channel?.invokeMethod("actionAvailable", arguments: nil)
  }

  // MARK: - FlutterSceneLifeCycleDelegate

  func scene(
    _ scene: UIScene, willConnectTo session: UISceneSession,
    options connectionOptions: UIScene.ConnectionOptions?
  ) -> Bool {
    var handled = false
    if connectionOptions?.shortcutItem?.type == Self.recordShortcutType {
      arrived("record")
      handled = true
    }
    for context in connectionOptions?.urlContexts ?? [] {
      if let action = Self.action(for: context.url) {
        arrived(action)
        handled = true
      }
    }
    return handled
  }

  func scene(_ scene: UIScene, openURLContexts URLContexts: Set<UIOpenURLContext>) -> Bool {
    var handled = false
    for context in URLContexts {
      if let action = Self.action(for: context.url) {
        arrived(action)
        handled = true
      }
    }
    return handled
  }

  func windowScene(
    _ windowScene: UIWindowScene, performActionFor shortcutItem: UIApplicationShortcutItem,
    completionHandler: @escaping (Bool) -> Void
  ) -> Bool {
    guard shortcutItem.type == Self.recordShortcutType else { return false }
    arrived("record")
    completionHandler(true)
    return true
  }
}
