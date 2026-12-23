import Cocoa
import FlutterMacOS

class MainFlutterWindow: NSWindow {
  override func awakeFromNib() {
    let flutterViewController = FlutterViewController()
    let windowFrame = self.frame

    // Closing hides the window rather than destroying it, so the Dock icon
    // can bring it back while the node keeps running underneath.
    self.isReleasedWhenClosed = false
    self.isOpaque = true
    self.backgroundColor = NSColor.windowBackgroundColor
    self.hasShadow = true
    self.titlebarAppearsTransparent = true
    self.titleVisibility = .hidden
    self.styleMask.insert(.fullSizeContentView)

    self.contentViewController = flutterViewController
    self.setFrame(windowFrame, display: true)

    RegisterGeneratedPlugins(registry: flutterViewController)

    super.awakeFromNib()
  }
}
