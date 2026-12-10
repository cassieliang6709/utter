import AVFoundation
import Foundation

/// Launched with -selftest (xcrun devicectl device process launch … -selftest),
/// the app loads the models, transcribes every WAV in Models/selftest three
/// times, prints one JSON line per step and writes them to
/// Documents/selftest.jsonl for devicectl to copy back.
enum SelfTest {
  static var requested: Bool { ProcessInfo.processInfo.arguments.contains("-selftest") }

  static func run() async {
    var lines: [String] = []
    func log(_ fields: [String: Any]) {
      var f = fields
      f["footprint_mb"] = (Memory.footprintMB() * 10).rounded() / 10
      let data = try! JSONSerialization.data(withJSONObject: f, options: [.sortedKeys])
      let line = String(decoding: data, as: UTF8.self)
      print("UTTER_SELFTEST " + line)
      lines.append(line)
    }
    let engine = UtterEngine.shared
    log(["stage": "start", "device": deviceModel()])
    do {
      let t = Date()
      try engine.queue.sync { try engine.load() }
      log(["stage": "loaded", "load_ms": Int(Date().timeIntervalSince(t) * 1000), "log": engine.loadLog])
      for wav in bundledWAVs() {
        let samples = try readSamples(wav)
        for run in 0..<3 {
          let start = Date()
          let r = try engine.queue.sync { try engine.run(samples: samples) }
          log([
            "stage": "run", "file": wav.lastPathComponent, "run": run,
            "audio_s": Double(samples.count) / Recorder.sampleRate,
            "release_to_text_ms": Int(Date().timeIntervalSince(start) * 1000),
            "asr_ms": Int(r.asrMs), "polish_ms": Int(r.polishMs), "draft": r.draft,
            "fell_back": r.polishFellBack, "asr": r.asrText, "polished": r.polishedText,
            "mlx_peak_mb": Int(Memory.mlxPeakMB()),
          ])
        }
      }
    } catch {
      log(["stage": "error", "error": error.localizedDescription])
    }
    log(["stage": "done"])
    let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
    try? (lines.joined(separator: "\n") + "\n").write(
      to: docs.appendingPathComponent("selftest.jsonl"), atomically: true, encoding: .utf8)
  }

  /// The WAVs in Models/selftest, by name.
  static func bundledWAVs() -> [URL] {
    let dir = Bundle.main.bundleURL.appendingPathComponent("Models/selftest")
    return (try? FileManager.default.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil))?
      .filter { $0.pathExtension == "wav" }.sorted { $0.path < $1.path } ?? []
  }

  /// A WAV file as 16 kHz mono float samples.
  static func readSamples(_ url: URL) throws -> [Float] {
    let file = try AVAudioFile(forReading: url)
    let out = AVAudioFormat(
      commonFormat: .pcmFormatFloat32, sampleRate: Recorder.sampleRate, channels: 1,
      interleaved: false)!
    let inBuf = AVAudioPCMBuffer(
      pcmFormat: file.processingFormat, frameCapacity: AVAudioFrameCount(file.length))!
    try file.read(into: inBuf)
    let converter = AVAudioConverter(from: file.processingFormat, to: out)!
    let capacity = AVAudioFrameCount(Double(inBuf.frameLength) * out.sampleRate / file.processingFormat.sampleRate) + 32
    let outBuf = AVAudioPCMBuffer(pcmFormat: out, frameCapacity: capacity)!
    var fed = false
    var error: NSError?
    converter.convert(to: outBuf, error: &error) { _, status in
      if fed { status.pointee = .endOfStream; return nil }
      fed = true
      status.pointee = .haveData
      return inBuf
    }
    if let error { throw error }
    return Array(UnsafeBufferPointer(start: outBuf.floatChannelData![0], count: Int(outBuf.frameLength)))
  }

  static func deviceModel() -> String {
    var info = utsname()
    uname(&info)
    return withUnsafeBytes(of: &info.machine) { String(decoding: $0.prefix { $0 != 0 }, as: UTF8.self) }
  }
}
