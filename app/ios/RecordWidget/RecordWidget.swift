import SwiftUI
import WidgetKit

/// 开始录音 on the home screen (and the lock screen): one tap opens 任我存 on
/// the 音频 page and starts recording a meeting. The app handles the link in
/// LaunchActions.swift.
private let recordURL = URL(string: "renwocun://record")!

// The app's own colours (lib/theme/pb_theme.dart).
private let amber = Color(red: 0xFF / 255, green: 0xB4 / 255, blue: 0x54 / 255)
private let onAmber = Color(red: 0x20 / 255, green: 0x15 / 255, blue: 0x03 / 255)
private let cardColor = Color(red: 0x12 / 255, green: 0x1A / 255, blue: 0x2B / 255)
private let textColor = Color(red: 0xEE / 255, green: 0xF2 / 255, blue: 0xF8 / 255)

struct RecordEntry: TimelineEntry {
  let date: Date
}

/// Nothing changes over time: one entry, never refreshed.
struct RecordProvider: TimelineProvider {
  func placeholder(in context: Context) -> RecordEntry { RecordEntry(date: Date()) }

  func getSnapshot(in context: Context, completion: @escaping (RecordEntry) -> Void) {
    completion(RecordEntry(date: Date()))
  }

  func getTimeline(in context: Context, completion: @escaping (Timeline<RecordEntry>) -> Void) {
    completion(Timeline(entries: [RecordEntry(date: Date())], policy: .never))
  }
}

struct RecordWidgetView: View {
  @Environment(\.widgetFamily) private var family

  var body: some View {
    content
      .widgetURL(recordURL)
      .widgetBackgroundCompat(family == .systemSmall ? cardColor : .clear)
  }

  @ViewBuilder private var content: some View {
    if family == .systemSmall {
      VStack(spacing: 10) {
        ZStack {
          Circle().fill(amber).frame(width: 64, height: 64)
          Image(systemName: "mic.fill")
            .font(.system(size: 28, weight: .semibold))
            .foregroundColor(onAmber)
        }
        Text("开始录音")
          .font(.system(size: 15, weight: .semibold))
          .foregroundColor(textColor)
      }
    } else {
      // Lock screen: a round mic button.
      ZStack {
        Circle().fill(Color.white.opacity(0.18))
        Image(systemName: "mic.fill").font(.system(size: 22, weight: .semibold))
      }
    }
  }
}

extension View {
  /// containerBackground on iOS 17 and later, a plain background before.
  @ViewBuilder func widgetBackgroundCompat(_ color: Color) -> some View {
    if #available(iOSApplicationExtension 17.0, *) {
      containerBackground(color, for: .widget)
    } else {
      background(color)
    }
  }
}

@main
struct RecordWidget: Widget {
  private var families: [WidgetFamily] {
    if #available(iOSApplicationExtension 16.0, *) {
      return [.systemSmall, .accessoryCircular]
    }
    return [.systemSmall]
  }

  var body: some WidgetConfiguration {
    StaticConfiguration(kind: "RecordWidget", provider: RecordProvider()) { _ in
      RecordWidgetView()
    }
    .configurationDisplayName("开始录音")
    .description("点一下打开任我存并开始录音。")
    .supportedFamilies(families)
  }
}
