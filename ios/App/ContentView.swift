import SwiftUI

struct ContentView: View {
  @EnvironmentObject private var dictation: DictationController

  var body: some View {
    NavigationStack {
      List {
        Section {
          Text(dictation.status).foregroundStyle(.secondary)
          if !dictation.polishedText.isEmpty {
            Text(dictation.polishedText).textSelection(.enabled)
            Button("Copy") { UIPasteboard.general.string = dictation.polishedText }
          }
          if !dictation.asrText.isEmpty && dictation.asrText != dictation.polishedText {
            Text(dictation.asrText).font(.footnote).foregroundStyle(.secondary)
          }
        }
        Section("Keyboard") {
          Toggle(
            "Listen for the keyboard",
            isOn: Binding(
              get: { dictation.keyboardSessionOpen },
              set: { $0 ? dictation.openKeyboardSession() : dictation.closeKeyboardSession() }))
        }
        Section("Measurements") {
          ForEach(Array(dictation.metrics.enumerated()), id: \.offset) { _, line in
            Text(line).font(.caption.monospaced())
          }
        }
      }
      .navigationTitle("Utter")
      .safeAreaInset(edge: .bottom) { TalkButton() }
    }
  }
}

/// Hold to record, release to transcribe.
struct TalkButton: View {
  @EnvironmentObject private var dictation: DictationController

  var body: some View {
    Label(dictation.isRecording ? "Release to finish" : "Hold to talk", systemImage: "mic.fill")
      .font(.headline)
      .frame(maxWidth: .infinity, minHeight: 64)
      .background(dictation.isRecording ? Color.red : Color.accentColor, in: .capsule)
      .foregroundStyle(.white)
      .padding()
      .gesture(
        DragGesture(minimumDistance: 0)
          .onChanged { _ in dictation.pressBegan() }
          .onEnded { _ in dictation.pressEnded() })
  }
}
