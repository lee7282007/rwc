import Cocoa
import FlutterMacOS

@main
class AppDelegate: FlutterAppDelegate {
  // This app hosts the storage node. Closing its window used to quit the whole
  // app and take the node down with it, so phones stopped backing up without
  // anyone meaning to stop them. Closing now only hides the window; ⌘Q is the
  // deliberate way to stop, and the Dock icon brings the window back.
  override func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
    return false
  }

  override func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
    if !flag {
      mainFlutterWindow?.makeKeyAndOrderFront(nil)
    }
    return true
  }

  override func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool {
    return true
  }
}
