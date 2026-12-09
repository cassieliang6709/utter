import Foundation
import SwiftUI

/// Hold-to-talk in the app, and the keyboard's session: while one is open the
/// recorder keeps running in the background and the keyboard's Start and Stop
/// notifications pick out the audio to transcribe.
@MainActor
final class DictationController: ObservableObject {
  @Published var status = "Loading models…"
  @Published var asrText = ""
  @Published var polishedText = ""
  @Published var metrics: [String] = []
  @Published var isRecording = false
  @Published var keyboardSessionOpen = false

  private let engine = DictationEngine.shared
  private let recorder = Recorder()
  private var observers: [DarwinObserver] = []
  private var heartbeat: Timer?
  private var sessionEnds = Date.distantPast
  private var sequence = DictationChannel.read()?.sequence ?? 0
  /// How long a keyboard session keeps the microphone after its last dictation.
  private let sessionLength: TimeInterval = 300
  /// The keyboard asked for a session before the models had loaded.
  private var keyboardSessionRequested = false

  func loadModels() async {
    let engine = self.engine
    do {
      try await Task.detached { try await engine.load() }.value
      metrics = engine.loadLog
      status = "Ready"
      if keyboardSessionRequested { openKeyboardSession() }
    } catch {
      status = "Load failed: \(error.localizedDescription)"
    }
  }

  // MARK: In-app hold to talk

  /// Set on the first touch, so the drag's repeated changes start one recording.
  private var pressing = false
  /// The finger lifted before the recorder had started.
  private var releasedEarly = false

  func pressBegan() {
    guard engine.isLoaded, !pressing, !isRecording else { return }
    pressing = true
    releasedEarly = false
    Task {
      defer {
        pressing = false
        if releasedEarly { pressEnded() }
      }
      guard await recorder.requestPermission() else {
        status = "Microphone permission denied"
        return
      }
      do {
        try recorder.startEngine()
        recorder.begin()
        isRecording = true
        status = "Listening…"
      } catch {
        status = "Recorder: \(error.localizedDescription)"
      }
    }
  }

  func pressEnded() {
    if pressing && !isRecording { releasedEarly = true }
    guard isRecording, !keyboardRecording else { return }
    isRecording = false
    let samples = recorder.end()
    if !keyboardSessionOpen { recorder.stopEngine() }
    Task { _ = await transcribe(samples, releasedAt: Date()) }
  }

  // MARK: Keyboard session

  func openKeyboardSession() {
    guard engine.isLoaded else {
      keyboardSessionRequested = true
      return
    }
    keyboardSessionRequested = false
    Task {
      guard await recorder.requestPermission() else { return }
      do { try recorder.startEngine() } catch {
        status = "Recorder: \(error.localizedDescription)"
        return
      }
      sessionEnds = Date().addingTimeInterval(sessionLength)
      guard !keyboardSessionOpen else { return }
      keyboardSessionOpen = true
      observers = [
        DictationChannel.observe(DictationChannel.start) { [weak self] in self?.keyboardStart() },
        DictationChannel.observe(DictationChannel.stop) { [weak self] in self?.keyboardStop() },
      ]
      publish(.idle)
      heartbeat = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
        Task { @MainActor in self?.beat() }
      }
    }
  }

  func closeKeyboardSession() {
    heartbeat?.invalidate()
    observers = []
    keyboardSessionOpen = false
    if !isRecording { recorder.stopEngine() }
    publish(.idle, heartbeat: .distantPast)
  }

  private func beat() {
    if Date() > sessionEnds && !isRecording {
      closeKeyboardSession()
      return
    }
    let phase = DictationChannel.read()?.phase ?? .idle
    publish(phase)
  }

  /// Whether the recording in progress is the keyboard's.
  private var keyboardRecording = false

  private func keyboardStart() {
    recorder.begin()
    isRecording = true
    keyboardRecording = true
    sessionEnds = Date().addingTimeInterval(sessionLength)
    publish(.recording)
  }

  private func keyboardStop() {
    guard isRecording else { return }
    let released = Date()
    isRecording = false
    keyboardRecording = false
    let samples = recorder.end()
    publish(.transcribing)
    Task {
      let text = await transcribe(samples, releasedAt: released)
      sequence += 1
      publish(text == nil ? .failed : .done, text: text ?? "")
    }
  }

  private func publish(_ phase: DictationChannel.Phase, text: String = "", heartbeat: Date = Date()) {
    let old = DictationChannel.read()
    DictationChannel.write(
      .init(
        phase: phase, heartbeat: heartbeat, sequence: sequence,
        text: phase == .done ? text : (old?.text ?? ""), error: nil))
  }

  // MARK: Recognition

  /// Runs ASR then clean-up; logs release-to-text latency and memory.
  func transcribe(_ samples: [Float], releasedAt: Date) async -> String? {
    status = "Transcribing…"
    let engine = self.engine
    do {
      let t = try await Task.detached { try await engine.run(samples: samples) }.value
      let total = Date().timeIntervalSince(releasedAt) * 1000
      asrText = t.recognisedText
      polishedText = t.polishedText
      metrics.append(
        String(
          format: "audio %.1fs · release→text %.0f ms (speech %.0f, clean-up %.0f) · %.0f MB",
          Double(samples.count) / Recorder.sampleRate, total, t.speechMilliseconds,
          t.polishMilliseconds, Memory.footprintMB()))
      status = "Ready"
      return t.polishedText
    } catch {
      status = "Failed: \(error.localizedDescription)"
      return nil
    }
  }
}
