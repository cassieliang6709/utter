import Darwin
import Foundation

/// UtterCore's two engines, loaded once from the app bundle's Models folder.
/// Every call runs on one serial queue: neither engine is thread-safe.
final class UtterEngine {
  struct Timings {
    var asrMs = 0.0
    var polishMs = 0.0
    var asrText = ""
    var polishedText = ""
    var polishFellBack = false
    var draft = ""
  }

  enum Failure: Error, LocalizedError {
    case core(String)
    var errorDescription: String? {
      switch self {
      case .core(let message): return message
      }
    }
  }

  static let shared = UtterEngine()
  let queue = DispatchQueue(label: "dev.cassie.utter.engine", qos: .userInitiated)
  private var asr: OpaquePointer?
  private var polish: OpaquePointer?
  private(set) var loadLog: [String] = []

  var isLoaded: Bool { asr != nil }

  /// Loads Qwen3-ASR, then the clean-up model; logs memory after each.
  func load() throws {
    guard asr == nil else { return }
    let models = Bundle.main.bundleURL.appendingPathComponent("Models")
    loadLog.append(String(format: "start footprint %.1f MB", Memory.footprintMB()))
    var err = [CChar](repeating: 0, count: 512)
    var t = Date()
    asr = utter_asr_create(
      models.appendingPathComponent("qwen3-asr-0.6b-4bit").path, 256 << 20, &err, err.count)
    guard asr != nil else { throw Failure.core("ASR: " + String(cString: err)) }
    loadLog.append(
      String(
        format: "ASR loaded in %.0f ms, footprint %.1f MB, MLX active %.1f MB",
        Date().timeIntervalSince(t) * 1000, Memory.footprintMB(),
        Double(utter_mlx_active_bytes()) / 1_048_576))
    t = Date()
    polish = utter_polish_create(
      models.appendingPathComponent("qwen3-0.6b-polish-v8b-q8_0.gguf").path,
      models.appendingPathComponent("system_prompt.txt").path, nil, &err, err.count)
    guard polish != nil else { throw Failure.core("Polish: " + String(cString: err)) }
    loadLog.append(
      String(
        format: "Polish loaded in %.0f ms, footprint %.1f MB",
        Date().timeIntervalSince(t) * 1000, Memory.footprintMB()))
    t = Date()
    try warmUp()
    loadLog.append(
      String(format: "Warmed up in %.0f ms", Date().timeIntervalSince(t) * 1000))
  }

  /// Runs each engine once so the first dictation does not pay for building
  /// the GPU pipelines (3.1 s instead of 1.0 s of ASR on the iPhone SE 3).
  private func warmUp() throws {
    let silence = [Float](repeating: 0, count: Int(Recorder.sampleRate))
    _ = try run(samples: silence, polishText: false)
    var err = [CChar](repeating: 0, count: 512)
    var stats = utter_polish_stats()
    guard let out = utter_polish_run(polish, "嗯，那个我们明天开会。", &stats, &err, err.count) else {
      throw Failure.core("Polish warm-up: " + String(cString: err))
    }
    utter_free(out)
  }

  /// 16 kHz mono samples → recognised text → cleaned-up text.
  func run(samples: [Float], language: String? = "Chinese", polishText: Bool = true) throws
    -> Timings
  {
    var timings = Timings()
    var err = [CChar](repeating: 0, count: 512)
    var asrStats = utter_asr_stats()
    let raw = samples.withUnsafeBufferPointer { buf in
      utter_asr_transcribe(asr, buf.baseAddress, buf.count, language, &asrStats, &err, err.count)
    }
    guard let raw else { throw Failure.core("ASR: " + String(cString: err)) }
    timings.asrText = String(cString: raw)
    utter_free(raw)
    timings.asrMs = asrStats.total_ms
    guard polishText, polish != nil, !timings.asrText.isEmpty else {
      timings.polishedText = timings.asrText
      return timings
    }
    var polishStats = utter_polish_stats()
    guard let out = utter_polish_run(polish, timings.asrText, &polishStats, &err, err.count) else {
      throw Failure.core("Polish: " + String(cString: err))
    }
    timings.polishedText = String(cString: out)
    utter_free(out)
    timings.polishMs = polishStats.total_ms
    timings.polishFellBack = polishStats.fell_back != 0
    timings.draft = "\(polishStats.draft_accepted)/\(polishStats.draft_proposed)"
    return timings
  }
}

enum Memory {
  /// What iOS counts against the app's memory limit (Xcode's memory gauge).
  static func footprintMB() -> Double {
    var info = task_vm_info_data_t()
    var count = mach_msg_type_number_t(
      MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
    let kr = withUnsafeMutablePointer(to: &info) {
      $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
        task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), $0, &count)
      }
    }
    return kr == KERN_SUCCESS ? Double(info.phys_footprint) / 1_048_576 : -1
  }

  static func mlxPeakMB() -> Double { Double(utter_mlx_peak_bytes()) / 1_048_576 }
}
