import Flutter
import UIKit
import UserNotifications

@main
@objc class AppDelegate: FlutterAppDelegate, FlutterImplicitEngineDelegate {
  override func application(
    _ application: UIApplication,
    didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?
  ) -> Bool {
    // 调度助手's notifications: shown in front too, and a tap opens 助手.
    UNUserNotificationCenter.current().delegate = self
    let launched = super.application(application, didFinishLaunchingWithOptions: launchOptions)
    if let controller = window?.rootViewController as? FlutterViewController {
      BackgroundUploadManager.shared.register(binaryMessenger: controller.binaryMessenger)
      DocumentTextScanner.shared.register(binaryMessenger: controller.binaryMessenger)
      RecordingMerger.shared.register(binaryMessenger: controller.binaryMessenger)
      PushNotifications.shared.register(binaryMessenger: controller.binaryMessenger)
    }
    return launched
  }

  override func application(
    _ application: UIApplication,
    didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data
  ) {
    super.application(application, didRegisterForRemoteNotificationsWithDeviceToken: deviceToken)
    PushNotifications.shared.gotToken(deviceToken)
  }

  override func application(
    _ application: UIApplication,
    didFailToRegisterForRemoteNotificationsWithError error: Error
  ) {
    PushNotifications.shared.failed(error)
  }

  override func userNotificationCenter(
    _ center: UNUserNotificationCenter,
    willPresent notification: UNNotification,
    withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
  ) {
    completionHandler(
      PushNotifications.shared.presentation(for: notification.request.content.userInfo))
  }

  override func userNotificationCenter(
    _ center: UNUserNotificationCenter,
    didReceive response: UNNotificationResponse,
    withCompletionHandler completionHandler: @escaping () -> Void
  ) {
    PushNotifications.shared.tapped(response.notification.request.content.userInfo)
    completionHandler()
  }

  override func application(
    _ application: UIApplication,
    handleEventsForBackgroundURLSession identifier: String,
    completionHandler: @escaping () -> Void
  ) {
    BackgroundUploadManager.shared.handleEventsForBackgroundSession(
      completionHandler: completionHandler
    )
  }

  func didInitializeImplicitFlutterEngine(_ engineBridge: FlutterImplicitEngineBridge) {
    GeneratedPluginRegistrant.register(with: engineBridge.pluginRegistry)
    registerBackgroundUploadManager(pluginRegistry: engineBridge.pluginRegistry)
  }

  private func registerBackgroundUploadManager(pluginRegistry: FlutterPluginRegistry) {
    if let registrar = pluginRegistry.registrar(forPlugin: "BackgroundUploadManager") {
      BackgroundUploadManager.shared.register(binaryMessenger: registrar.messenger())
    }
    if let registrar = pluginRegistry.registrar(forPlugin: "DocumentTextScanner") {
      DocumentTextScanner.shared.register(binaryMessenger: registrar.messenger())
    }
    if let registrar = pluginRegistry.registrar(forPlugin: "RecordingMerger") {
      RecordingMerger.shared.register(binaryMessenger: registrar.messenger())
    }
    if let registrar = pluginRegistry.registrar(forPlugin: "PushNotifications") {
      PushNotifications.shared.register(binaryMessenger: registrar.messenger())
    }
    // The 开始录音 widget and long-press item; needs the scene, so only here.
    if let registrar = pluginRegistry.registrar(forPlugin: "LaunchActions") {
      LaunchActions.shared.register(registrar: registrar)
    }
  }
}
