import SwiftUI

@main
struct UtterApp: App {
  @StateObject private var dictation = DictationController()

  var body: some Scene {
    WindowGroup {
      if let state = KeyboardPreview.requestedState {
        KeyboardPreview(state: state)
      } else {
        ContentView()
          .environmentObject(dictation)
          .task {
            if BackendProbe.mode != nil {
              await Task.detached { await BackendProbe.run() }.value
            } else if SelfTest.requested {
              await Task.detached { await SelfTest.run() }.value
            } else {
              await dictation.loadModels()
            }
          }
          // The keyboard opens utter://dictate when no session is running.
          .onOpenURL { url in
            if url.host == "dictate" { dictation.openKeyboardSession(fromKeyboard: true) }
          }
      }
    }
  }
}

/// The keyboard's face at the bottom of an empty screen, for screenshots:
/// launched with -preview-keyboard and optionally -preview-keyboard-recording.
struct KeyboardPreview: View {
  var state: KeyboardView.TalkKeyState

  static var requestedState: KeyboardView.TalkKeyState? {
    let arguments = ProcessInfo.processInfo.arguments
    guard arguments.contains("-preview-keyboard") else { return nil }
    return arguments.contains("-preview-keyboard-recording") ? .recording : .ready
  }

  var body: some View {
    VStack(spacing: 0) {
      Spacer()
      KeyboardView(
        talkKeyState: state,
        globeKey: AnyView(
          Image(systemName: "globe")
            .foregroundStyle(Theme.ink)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Theme.surface, in: .rect(cornerRadius: 8))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line)))
      )
      .frame(height: 216)
    }
    .background(Color(.systemGray6))
  }
}
