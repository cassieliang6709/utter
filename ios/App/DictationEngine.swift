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
        format: "%@ 就绪 %.0f ms", speech!.moduleName, Date().timeIntervalSince(start) * 1000))
    start = Date()
    polish = try CPUPolish()
    _ = try polish!.run("嗯，那个我们明天开会。")
    loadLog.append(
      String(
        format: "润色模型加载并预热 %.0f ms，内存 %.0f MB",
        Date().timeIntervalSince(start) * 1000, Memory.footprintMB()))
  }

  /// Starts recognising while the user speaks; nil until the models load.
  func startLive() -> LiveRecognition? {
    speech.map(LiveRecognition.init)
  }

  /// 16 kHz mono samples → recognised text → cleaned-up text. With a live
  /// recognition only its tail is left to wait for; the samples are the
  /// fallback when it fails or hears nothing.
  func run(samples: [Float], live: LiveRecognition? = nil) async throws -> Result {
    guard let speech, let polish else { throw UtterEngine.Failure.core("Models are not loaded") }
    var result = Result()
    let start = Date()
    if let live { result.recognisedText = (try? await live.finish()) ?? "" }
    if result.recognisedText.isEmpty {
      result.recognisedText = try await speech.transcribe(samples: samples)
    }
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

  /// The text of 16 kHz mono buffers as they arrive, until the stream ends.
  func recognise(_ buffers: AsyncStream<AVAudioPCMBuffer>) async throws -> String {
    let (module, collect) = makeModule()
    guard let format = await SpeechAnalyzer.bestAvailableAudioFormat(compatibleWith: [module])
    else { throw UtterEngine.Failure.core("No audio format for speech recognition") }
    let converter = BufferConverter(to: format)
    let inputs = buffers.compactMap { converter.convert($0).map { AnalyzerInput(buffer: $0) } }
    let analyzer = SpeechAnalyzer(modules: [module])
    async let text = collect()
    if let last = try await analyzer.analyzeSequence(inputs) {
      try await analyzer.finalizeAndFinish(through: last)
    } else {
      await analyzer.cancelAndFinishNow()
    }
    return try await text.trimmingCharacters(in: .whitespacesAndNewlines)
  }

  /// 16 kHz mono samples, through a temporary WAV file.
  func transcribe(samples: [Float]) async throws -> String {
    guard !samples.isEmpty else { return "" }
    let url = FileManager.default.temporaryDirectory.appendingPathComponent(
      "dictation-\(UUID().uuidString).wav")
    let format = AVAudioFormat(
      commonFormat: .pcmFormatFloat32, sampleRate: Recorder.sampleRate, channels: 1,
      interleaved: false)!
    let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(samples.count))!
    buffer.frameLength = AVAudioFrameCount(samples.count)
    samples.withUnsafeBufferPointer {
      guard let base = $0.baseAddress else { return }
      buffer.floatChannelData![0].update(from: base, count: samples.count)
    }
    do {
      let file = try AVAudioFile(forWriting: url, settings: format.settings)
      try file.write(from: buffer)
    }
    defer { try? FileManager.default.removeItem(at: url) }
    return try await transcribe(url)
  }
}

/// A recognition fed while the user speaks. append is safe from the audio
/// thread; finish ends the input and waits for the text.
final class LiveRecognition: @unchecked Sendable {
  private let input: AsyncStream<AVAudioPCMBuffer>.Continuation
  private let job: Task<String, Error>

  init(speech: AppleSpeech) {
    let (stream, input) = AsyncStream.makeStream(of: AVAudioPCMBuffer.self)
    self.input = input
    job = Task { try await speech.recognise(stream) }
  }

  func append(_ buffer: AVAudioPCMBuffer) { input.yield(buffer) }

  func finish() async throws -> String {
    input.finish()
    return try await job.value
  }

  func cancel() {
    input.finish()
    job.cancel()
  }
}

/// Converts buffers to one format, keeping the converter between calls (the
/// analyzer reads its input sequence in order, from one task).
private final class BufferConverter: @unchecked Sendable {
  private let format: AVAudioFormat
  private var converter: AVAudioConverter?

  init(to format: AVAudioFormat) { self.format = format }

  func convert(_ buffer: AVAudioPCMBuffer) -> AVAudioPCMBuffer? {
    if buffer.format == format { return buffer }
    if converter?.inputFormat != buffer.format {
      converter = AVAudioConverter(from: buffer.format, to: format)
    }
    guard let converter else { return nil }
    let ratio = format.sampleRate / buffer.format.sampleRate
    let capacity = AVAudioFrameCount(Double(buffer.frameLength) * ratio) + 16
    guard let out = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: capacity) else { return nil }
    var fed = false
    var error: NSError?
    converter.convert(to: out, error: &error) { _, status in
      if fed {
        status.pointee = .noDataNow
        return nil
      }
      fed = true
      status.pointee = .haveData
      return buffer
    }
    return error == nil ? out : nil
  }
}

/// The clean-up model with every layer on the CPU.
final class CPUPolish {
  private let handle: OpaquePointer
  private let lock = NSLock()

  /// Three threads by default: fastest on the iPhone SE 3 (two performance
  /// cores), measured against 2, 4 and 6 with -probe-threads.
  init(threads: Int32 = 3, speculative: Bool = true) throws {
    let models = Bundle.main.bundleURL.appendingPathComponent("Models")
    var err = [CChar](repeating: 0, count: 512)
    guard
      let h = withUnsafePointer(
        to: utter_polish_options(gpu: 0, cpu_threads: threads, speculative: speculative ? 1 : 0),
        {
          utter_polish_create_with(
            models.appendingPathComponent("qwen3-0.6b-polish-v8b-q8_0.gguf").path,
            models.appendingPathComponent("system_prompt.txt").path, nil, $0, &err, err.count)
        })
    else { throw UtterEngine.Failure.core("Clean-up: " + String(cString: err)) }
    handle = h
  }

  deinit { utter_polish_destroy(handle) }

  func run(_ text: String) throws -> (text: String, milliseconds: Double, draft: String) {
    let r = try runWithStats(text)
    return (r.text, r.stats.total_ms, "\(r.stats.draft_accepted)/\(r.stats.draft_proposed)")
  }

  func runWithStats(_ text: String) throws -> (text: String, stats: utter_polish_stats) {
    lock.lock()
    defer { lock.unlock() }
    var err = [CChar](repeating: 0, count: 512)
    var stats = utter_polish_stats()
    guard let out = utter_polish_run(handle, text, &stats, &err, err.count) else {
      throw UtterEngine.Failure.core("Clean-up: " + String(cString: err))
    }
    defer { utter_free(out) }
    return (String(cString: out), stats)
  }
}
