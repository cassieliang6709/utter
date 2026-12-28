import SwiftUI
import UIKit

/// Reliable press-and-hold touch surface backed by UIKit touchesBegan/Ended/Cancelled.
/// Unlike SwiftUI DragGesture(minimumDistance: 0), this fires on frame 0 without drag
/// disambiguation, survives SwiftUI state redraws and thumb drift, and always ends
/// cleanly when iOS cancels a touch.
struct HoldTouchOverlay: UIViewRepresentable {
  var isEnabled: Bool = true
  var accessibilityLabel: String
  var onDown: () -> Void
  var onUp: () -> Void

  func makeUIView(context: Context) -> HoldTouchUIView {
    let view = HoldTouchUIView()
    view.isEnabled = isEnabled
    view.accessibilityLabel = accessibilityLabel
    view.onDown = onDown
    view.onUp = onUp
    return view
  }

  func updateUIView(_ view: HoldTouchUIView, context: Context) {
    view.isEnabled = isEnabled
    view.accessibilityLabel = accessibilityLabel
    view.onDown = onDown
    view.onUp = onUp
  }
}

final class HoldTouchUIView: UIView {
  var isEnabled = true
  var onDown: () -> Void = {}
  var onUp: () -> Void = {}
  private var activeTouch: UITouch?

  override init(frame: CGRect) {
    super.init(frame: frame)
    backgroundColor = .clear
    isMultipleTouchEnabled = false
    isExclusiveTouch = true
    isAccessibilityElement = true
    accessibilityTraits = .button
  }

  required init?(coder: NSCoder) {
    fatalError("init(coder:) has not been implemented")
  }

  override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
    guard isEnabled, activeTouch == nil, let touch = touches.first else { return }
    activeTouch = touch
    onDown()
  }

  override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
    guard let active = activeTouch, touches.contains(active) else { return }
    activeTouch = nil
    onUp()
  }

  override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
    guard let active = activeTouch, touches.contains(active) else { return }
    activeTouch = nil
    onUp()
  }

  override func willMove(toWindow newWindow: UIWindow?) {
    super.willMove(toWindow: newWindow)
    if newWindow == nil, activeTouch != nil {
      activeTouch = nil
      onUp()
    }
  }
}
