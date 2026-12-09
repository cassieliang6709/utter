import SwiftUI

@main
struct UtterApp: App {
  @StateObject private var dictation = DictationController()

  var body: some Scene {
    WindowGroup {
      ContentView()
        .environmentObject(dictation)
        .task {
          if BackendProbe.mode != nil {
            dictation.status = "Probe running…"
            await Task.detached { await BackendProbe.run() }.value
            dictation.status = "Probe done"
          } else if SelfTest.requested {
            dictation.status = "Self-test running…"
            await Task.detached { await SelfTest.run() }.value
            dictation.status = "Self-test done"
            dictation.metrics = UtterEngine.shared.loadLog
          } else {
            await dictation.loadModels()
          }
        }
        // The keyboard opens utter://dictate when no session is running.
        .onOpenURL { url in
          if url.host == "dictate" { dictation.openKeyboardSession() }
        }
    }
  }
}
