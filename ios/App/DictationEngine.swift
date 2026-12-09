import AVFoundation
import Foundation
import Speech

/// The engines dictation runs on: Apple's on-device recognition, then the
/// clean-up model on the CPU. Both work while the app is in the background,
/// where the keyboard needs them; iOS refuses GPU work there, which rules out
/// Qwen3-ASR on MLX and clean-up on Metal (UtterEngine, the self-test).
final class DictationEngine {
  struct Result {
    var recognisedText = ""
    var polishedText = ""
    var speechMilliseconds = 0.0
    var polishMilliseconds = 0.0
  }

  static let shared = DictationEngine()
  private var speech: AppleSpeech?
  private var polish: CPUPolish?
  private(set) var loadLog: [String] = []

  var isLoaded: Bool { speech != nil && polish != nil }

  func load() async throws {
    guard !isLoaded else { return }
    var start = Date()
    speech = try await AppleSpeech()
    loadLog.append(
      String(
        format: "%@ ready in %.0f ms", speech!.moduleName, Date().timeIntervalSince(start) * 1000))
    start = Date()
    polish = try CPUPolish()
    _ = try polish!.run("嗯，那个我们明天开会。")
    loadLog.append(
      String(
        format: "Clean-up loaded and warmed up in %.0f ms, footprint %.0f MB",
        Date().timeIntervalSince(start) * 1000, Memory.footprintMB()))
  }

  /// 16 kHz mono samples → recognised text → cleaned-up text.
  func run(samples: [Float]) async throws -> Result {
    guard let speech, let polish else { throw UtterEngine.Failure.core("Models are not loaded") }
    var result = Result()
    let start = Date()
    result.recognisedText = try await speech.transcribe(samples: samples)
    result.speechMilliseconds = Date().timeIntervalSince(start) * 1000
    guard !result.recognisedText.isEmpty else { return result }
    let polished = try polish.run(result.recognisedText)
    result.polishedText = polished.text
    result.polishMilliseconds = polished.milliseconds
    return result
  }
}

/// Apple's on-device recognition for Mandarin: SpeechTranscriber where the
/// hardware has it, DictationTranscriber otherwise.
final class AppleSpeech {
  private let locale: Locale
  private let useSpeechTranscriber: Bool
  var moduleName: String { useSpeechTranscriber ? "SpeechTranscriber" : "DictationTranscriber" }

  init() async throws {
    let mandarin = Locale(identifier: "zh-CN")
    if SpeechTranscriber.isAvailable,
      let supported = await SpeechTranscriber.supportedLocale(equivalentTo: mandarin)
    {
      locale = supported
      useSpeechTranscriber = true
    } else if let supported = await DictationTranscriber.supportedLocale(equivalentTo: mandarin) {
      locale = supported
      useSpeechTranscriber = false
    } else {
      throw UtterEngine.Failure.core("No on-device Mandarin recognition on this iPhone")
    }
    let modules: [any SpeechModule] = [makeModule().module]
    if let request = try await AssetInventory.assetInstallationRequest(supporting: modules) {
      try await request.downloadAndInstall()
    }
  }

  private func makeModule() -> (module: any SpeechModule, text: () async throws -> String) {
    if useSpeechTranscriber {
      let module = SpeechTranscriber(locale: locale, preset: .transcription)
      return (
        module,
        {
          try await module.results.reduce(into: "") { text, result in
            if result.isFinal { text += String(result.text.characters) }
          }
        }
      )
    }
    let module = DictationTranscriber(locale: locale, preset: .longDictation)
    return (
      module,
      {
        try await module.results.reduce(into: "") { text, result in
          if result.isFinal { text += String(result.text.characters) }
        }
      }
    )
  }

  /// The whole file's text.
  func transcribe(_ url: URL) async throws -> String {
    let file = try AVAudioFile(forReading: url)
    let (module, collect) = makeModule()
    let analyzer = SpeechAnalyzer(modules: [module])
    async let text = collect()
    if let last = try await analyzer.analyzeSequence(from: file) {
      try await analyzer.finalizeAndFinish(through: last)
    } else {
      await analyzer.cancelAndFinishNow()
    }
    return try await text.trimmingCharacters(in: .whitespacesAndNewlines)
  }

  /// 16 kHz mono samples, through a temporary WAV file.
  func transcribe(samples: [Float]) async throws -> String {
    let url = FileManager.default.temporaryDirectory.appendingPathComponent("dictation.wav")
    let format = AVAudioFormat(
      commonFormat: .pcmFormatFloat32, sampleRate: Recorder.sampleRate, channels: 1,
      interleaved: false)!
    let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(samples.count))!
    buffer.frameLength = AVAudioFrameCount(samples.count)
    samples.withUnsafeBufferPointer { buffer.floatChannelData![0].update(from: $0.baseAddress!, count: samples.count) }
    do {
      let file = try AVAudioFile(forWriting: url, settings: format.settings)
      try file.write(from: buffer)
    }
    defer { try? FileManager.default.removeItem(at: url) }
    return try await transcribe(url)
  }
}

/// The clean-up model with every layer on the CPU.
final class CPUPolish {
  private let handle: OpaquePointer

  init() throws {
    let models = Bundle.main.bundleURL.appendingPathComponent("Models")
    var err = [CChar](repeating: 0, count: 512)
    guard
      let h = utter_polish_create_on(
        models.appendingPathComponent("qwen3-0.6b-polish-v8b-q8_0.gguf").path,
        models.appendingPathComponent("system_prompt.txt").path, nil, 0, &err, err.count)
    else { throw UtterEngine.Failure.core("Clean-up: " + String(cString: err)) }
    handle = h
  }

  deinit { utter_polish_destroy(handle) }

  func run(_ text: String) throws -> (text: String, milliseconds: Double, draft: String) {
    var err = [CChar](repeating: 0, count: 512)
    var stats = utter_polish_stats()
    guard let out = utter_polish_run(handle, text, &stats, &err, err.count) else {
      throw UtterEngine.Failure.core("Clean-up: " + String(cString: err))
    }
    defer { utter_free(out) }
    return (
      String(cString: out), stats.total_ms, "\(stats.draft_accepted)/\(stats.draft_proposed)"
    )
  }
}
