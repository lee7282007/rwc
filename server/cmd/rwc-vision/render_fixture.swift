// render_fixture.swift writes testdata/ocr_zh.png, an image with one line of
// Chinese text that the OCR test reads back.
//
// Usage: swift render_fixture.swift testdata/ocr_zh.png
import AppKit

let text = "合同编号 2026 报价单"
let size = NSSize(width: 900, height: 200)
let image = NSImage(size: size)
image.lockFocus()
NSColor.white.setFill()
NSRect(origin: .zero, size: size).fill()
let attrs: [NSAttributedString.Key: Any] = [.font: NSFont.systemFont(ofSize: 64), .foregroundColor: NSColor.black]
(text as NSString).draw(at: NSPoint(x: 40, y: 60), withAttributes: attrs)
image.unlockFocus()
let rep = NSBitmapImageRep(data: image.tiffRepresentation!)!
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
