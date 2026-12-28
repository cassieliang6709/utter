import SwiftUI

final class KeyboardViewModel: ObservableObject {
  @Published var talkKeyState: KeyboardView.TalkKeyState

  init(talkKeyState: KeyboardView.TalkKeyState = .ready) {
    self.talkKeyState = talkKeyState
  }
}

/// The keyboard's face: one big talk key and a row of space, delete and
/// return. The keyboard extension hosts it; the app shows it with
/// -preview-keyboard for design checks.
struct KeyboardView: View {
  enum TalkKeyState: Equatable {
    case openApp, needsFullAccess, ready, recording, transcribing, failed

    var title: String {
      switch self {
      case .openApp: return "打开 Utter"
      case .needsFullAccess: return "开启完全访问"
      case .ready: return "按住说话"
      case .recording: return "松开结束"
      case .transcribing: return "识别中…"
      case .failed: return "没听清，再按一次"
      }
    }
  }

  @ObservedObject var model: KeyboardViewModel
  /// iOS asks for a globe key on devices without a system one; nil hides it.
  var globeKey: AnyView?
  var onTalkDown: () -> Void = {}
  var onTalkUp: () -> Void = {}
  var onSpace: () -> Void = {}
  var onDelete: () -> Void = {}
  var onReturn: () -> Void = {}

  init(
    model: KeyboardViewModel,
    globeKey: AnyView? = nil,
    onTalkDown: @escaping () -> Void = {},
    onTalkUp: @escaping () -> Void = {},
    onSpace: @escaping () -> Void = {},
    onDelete: @escaping () -> Void = {},
    onReturn: @escaping () -> Void = {}
  ) {
    self.model = model
    self.globeKey = globeKey
    self.onTalkDown = onTalkDown
    self.onTalkUp = onTalkUp
    self.onSpace = onSpace
    self.onDelete = onDelete
    self.onReturn = onReturn
  }

  init(
    talkKeyState: TalkKeyState,
    globeKey: AnyView? = nil,
    onTalkDown: @escaping () -> Void = {},
    onTalkUp: @escaping () -> Void = {},
    onSpace: @escaping () -> Void = {},
    onDelete: @escaping () -> Void = {},
    onReturn: @escaping () -> Void = {}
  ) {
    self.model = KeyboardViewModel(talkKeyState: talkKeyState)
    self.globeKey = globeKey
    self.onTalkDown = onTalkDown
    self.onTalkUp = onTalkUp
    self.onSpace = onSpace
    self.onDelete = onDelete
    self.onReturn = onReturn
  }

  var body: some View {
    VStack(spacing: 8) {
      TalkKey(state: model.talkKeyState, onDown: onTalkDown, onUp: onTalkUp)
      HStack(spacing: 6) {
        if let globeKey { globeKey.frame(maxWidth: 52) }
        KeyButton(title: "空格", action: onSpace).frame(maxWidth: .infinity)
        RepeatingKey(systemImage: "delete.left", accessibilityLabel: "删除", action: onDelete)
          .frame(maxWidth: 64)
        KeyButton(title: "换行", action: onReturn).frame(maxWidth: 72)
      }
      .frame(height: 44)
    }
    .padding(.horizontal, 6)
    .padding(.vertical, 8)
    .background(Theme.background)
  }
}

private struct TalkKey: View {
  var state: KeyboardView.TalkKeyState
  var onDown: () -> Void
  var onUp: () -> Void

  var body: some View {
    let isRecording = state == .recording
    HStack(spacing: 10) {
      if state == .transcribing {
        ProgressView().tint(.white)
      } else if state == .ready || isRecording {
        Image(systemName: "mic.fill")
      }
      Text(state.title)
    }
    .font(.system(size: 20, weight: .semibold))
    .foregroundStyle(.white)
    .frame(maxWidth: .infinity, maxHeight: .infinity)
    .background(isRecording ? Theme.recording : Theme.accent, in: .rect(cornerRadius: 12))
    .opacity(state == .transcribing ? 0.85 : 1)
    .contentShape(.rect)
    .accessibilityHidden(true)
    .overlay(
      HoldTouchOverlay(
        isEnabled: state != .transcribing,
        accessibilityLabel: state.title,
        onDown: onDown,
        onUp: onUp
      )
    )
  }
}

private struct KeyButton: View {
  var title: String
  var action: () -> Void

  var body: some View {
    Button(action: action) {
      Text(title)
        .font(.system(size: 16))
        .foregroundStyle(Theme.ink)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.surface, in: .rect(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
    }
    .buttonStyle(.plain)
  }
}

/// Acts once on touch down, then repeats while held, like the system delete key.
private struct RepeatingKey: View {
  var systemImage: String
  var accessibilityLabel: String
  var action: () -> Void
  @State private var timer: Timer?

  var body: some View {
    Image(systemName: systemImage)
      .font(.system(size: 18))
      .foregroundStyle(Theme.ink)
      .frame(maxWidth: .infinity, maxHeight: .infinity)
      .background(Theme.surface, in: .rect(cornerRadius: 8))
      .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
      .contentShape(.rect)
      .accessibilityHidden(true)
      .overlay(
        HoldTouchOverlay(
          accessibilityLabel: accessibilityLabel,
          onDown: {
            guard timer == nil else { return }
            action()
            timer = Timer.scheduledTimer(withTimeInterval: 0.4, repeats: false) { _ in
              timer = Timer.scheduledTimer(withTimeInterval: 0.08, repeats: true) { _ in action() }
            }
          },
          onUp: {
            stopRepeating()
          }
        )
      )
      .onDisappear {
        stopRepeating()
      }
  }

  private func stopRepeating() {
    timer?.invalidate()
    timer = nil
  }
}
