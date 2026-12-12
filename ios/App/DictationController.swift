import Foundation
import SwiftUI

/// Hold-to-talk in the app, and the keyboard's session: while one is open the
/// recorder keeps running in the background and the keyboard's Start and Stop
/// notifications pick out the audio to transcribe.
@MainActor
final class DictationController: ObservableObject {
  enum Phase { case loading, ready, recording, transcribing }

  @Published var phase = Phase.loading
  @Published var loadFailed = false
  @Published var errorMessage: String?
  /// The in-app notepad: dictations are appended, and the keyboard can be tried here.
  @Published var text = ""
  @Published var recognisedText = ""
  @Published var metrics: [String] = []
  @Published var keyboardSessionOpen = false
  @Published var sessionSecondsLeft = 0
  /// The keyboard opened the app; the user goes back with the status bar's back link.
  @Published var openedFromKeyboard = false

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
  /// Shorter recordings are taps, not speech.
  private let minimumSamples = Int(Recorder.sampleRate * 0.3)

  /// Recognition fed during the recording in progress.
  private var live: LiveRecognition?

  var isRecording: Bool { phase == .recording }

  /// Starts the recorder's capture with a live recognition attached.
  private func beginCapture() {
    live?.cancel()
    let live = engine.startLive()
    self.live = live
    recorder.begin(onBuffer: live.map { live in { live.append($0) } })
  }

  /// The samples and the live recognition of the capture that just ended.
  private func endCapture() -> (samples: [Float], live: LiveRecognition?) {
    defer { live = nil }
    return (recorder.end(), live)
  }

  func loadModels() async {
    loadFailed = false
    errorMessage = nil
    phase = .loading
    let engine = self.engine
    do {
      try await Task.detached { try await engine.load() }.value
      metrics = engine.loadLog
      phase = .ready
      if keyboardSessionRequested { openKeyboardSession() }
    } catch {
      loadFailed = true
      errorMessage = "模型加载失败：\(error.localizedDescription)"
    }
  }

  // MARK: In-app hold to talk

  /// Set on the first touch, so the drag's repeated changes start one recording.
  private var pressing = false
  /// The finger lifted before the recorder had started.
  private var releasedEarly = false

  func pressBegan() {
    guard phase == .ready, !pressing else { return }
    pressing = true
    releasedEarly = false
    Task {
      defer {
        pressing = false
        if releasedEarly { pressEnded() }
      }
      guard await recorder.requestPermission() else {
        errorMessage = "没有麦克风权限，请在设置里打开"
        return
      }
      do {
        try recorder.startEngine()
        beginCapture()
        errorMessage = nil
        phase = .recording
      } catch {
        errorMessage = "录音失败：\(error.localizedDescription)"
      }
    }
  }

  func pressEnded() {
    if pressing && phase != .recording { releasedEarly = true }
    guard phase == .recording, !keyboardRecording else { return }
    let capture = endCapture()
    if !keyboardSessionOpen { recorder.stopEngine() }
    Task {
      guard let result = await transcribe(capture, releasedAt: Date()) else { return }
      text += (text.isEmpty || text.hasSuffix("\n") ? "" : "\n") + result
    }
  }

  // MARK: Keyboard session

  func openKeyboardSession(fromKeyboard: Bool = false) {
    if fromKeyboard { openedFromKeyboard = true }
    guard engine.isLoaded else {
      keyboardSessionRequested = true
      return
    }
    keyboardSessionRequested = false
    Task {
      guard await recorder.requestPermission() else {
        errorMessage = "没有麦克风权限，请在设置里打开"
        return
      }
      do { try recorder.startEngine() } catch {
        errorMessage = "录音失败：\(error.localizedDescription)"
        return
      }
      extendSession()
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
    heartbeat = nil
    observers = []
    keyboardSessionOpen = false
    openedFromKeyboard = false
    sessionSecondsLeft = 0
    if keyboardRecording {
      keyboardRecording = false
      let capture = endCapture()
      capture.live?.cancel()
      phase = .ready
    }
    if phase == .ready { recorder.stopEngine() }
    publish(.idle, heartbeat: .distantPast)
  }

  private func extendSession() {
    sessionEnds = Date().addingTimeInterval(sessionLength)
    sessionSecondsLeft = Int(sessionLength)
  }

  private func beat() {
    sessionSecondsLeft = max(0, Int(sessionEnds.timeIntervalSinceNow))
    if sessionSecondsLeft == 0 && phase == .ready {
      closeKeyboardSession()
      return
    }
    let channelPhase: DictationChannel.Phase
    switch phase {
    case .recording: channelPhase = .recording
    case .transcribing: channelPhase = .transcribing
    default: channelPhase = lastPublishedPhase
    }
    publish(channelPhase)
  }

  /// Whether the recording in progress is the keyboard's.
  private var keyboardRecording = false
  private var lastPublishedPhase = DictationChannel.Phase.idle

  private func keyboardStart() {
    guard phase == .ready else { return }
    do {
      try recorder.startEngine()
    } catch {
      errorMessage = "录音失败：\(error.localizedDescription)"
      publish(.failed)
      return
    }
    beginCapture()
    phase = .recording
    keyboardRecording = true
    extendSession()
    publish(.recording)
  }

  private func keyboardStop() {
    guard phase == .recording, keyboardRecording else {
      if phase != .transcribing { publish(.failed) }
      return
    }
    let released = Date()
    keyboardRecording = false
    let capture = endCapture()
    publish(.transcribing)
    Task {
      let result = await transcribe(capture, releasedAt: released)
      sequence += 1
      publish(result == nil ? .failed : .done, text: result ?? "")
      if !keyboardSessionOpen {
        recorder.stopEngine()
      }
    }
  }

  private func publish(_ phase: DictationChannel.Phase, text: String = "", heartbeat: Date = Date()) {
    lastPublishedPhase = phase
    let old = DictationChannel.read()
    DictationChannel.write(
      .init(
        phase: phase, heartbeat: heartbeat, sequence: sequence,
        text: phase == .done ? text : (old?.text ?? ""), error: nil))
  }

  // MARK: Recognition

  /// Speech then clean-up; logs release-to-text latency and memory. Nil when
  /// nothing was heard or recognition failed.
  private func transcribe(
    _ capture: (samples: [Float], live: LiveRecognition?), releasedAt: Date
  ) async -> String? {
    let samples = capture.samples
    guard samples.count >= minimumSamples else {
      capture.live?.cancel()
      phase = .ready
      return nil
    }
    phase = .transcribing
    defer { phase = .ready }
    let engine = self.engine
    do {
      let live = capture.live
      let t = try await Task.detached { try await engine.run(samples: samples, live: live) }.value
      let total = Date().timeIntervalSince(releasedAt) * 1000
      recognisedText = t.recognisedText
      metrics.append(
        String(
          format: "%.1f 秒录音 · 松开到出字 %.0f ms（识别 %.0f，润色 %.0f）· %.0f MB",
          Double(samples.count) / Recorder.sampleRate, total, t.speechMilliseconds,
          t.polishMilliseconds, Memory.footprintMB()))
      return t.polishedText.isEmpty ? nil : t.polishedText
    } catch {
      errorMessage = "识别失败：\(error.localizedDescription)"
      return nil
    }
  }
}
