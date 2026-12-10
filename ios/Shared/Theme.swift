import SwiftUI
import UIKit

/// The colours in ios/DESIGN.md, light and dark.
enum Theme {
  static let background = dynamic(light: 0xFAF8F5, dark: 0x151413)
  static let surface = dynamic(light: 0xFFFFFF, dark: 0x22201E)
  static let ink = dynamic(light: 0x181715, dark: 0xF3EFE9)
  static let secondaryInk = dynamic(light: 0x6B655D, dark: 0xA39C92)
  static let line = dynamic(light: 0xE6E0D6, dark: 0x38342F)
  static let accent = dynamic(light: 0xC84B31, dark: 0xE0664B)
  static let recording = dynamic(light: 0x9F2F1A, dark: 0xF07D62)

  private static func dynamic(light: UInt32, dark: UInt32) -> Color {
    Color(
      UIColor { traits in
        let rgb = traits.userInterfaceStyle == .dark ? dark : light
        return UIColor(
          red: CGFloat((rgb >> 16) & 0xFF) / 255, green: CGFloat((rgb >> 8) & 0xFF) / 255,
          blue: CGFloat(rgb & 0xFF) / 255, alpha: 1)
      })
  }
}
