import AVFoundation
import Speech
import UIKit

/// Measurements for the keyboard's design, launched by devicectl like the
/// self-test (`… dev.cassie.utter.ios -- -probe-background`). iOS refuses GPU
/// work from an app in the background, so the keyboard needs engines that run
/// there: Apple's on-device speech recognition and clean-up on the CPU.
///
/// - `-probe-foreground`: each bundled WAV through Apple speech, then CPU
///   clean-up, in the foreground.
/// - `-probe-background`: keeps the app alive with silent audio, waits until
///   it is in the background, runs the same, then tries GPU clean-up last
///   (iOS is expected to refuse it, which may end the process).
///
/// Prints `UTTER_PROBE {json}` lines.
enum BackendProbe {
  static var mode: String? {
    ProcessInfo.processInfo.arguments.first {
      $0 == "-probe-foreground" || $0 == "-probe-background" || $0 == "-probe-threads"
    }
  }

  static func run() async {
    log(["stage": "start", "mode": mode ?? ""])
    do {
      let speech = try await AppleSpeech()
      log(["stage": "speech_ready", "module": speech.moduleName])
      if mode == "-probe-threads" {
        let texts = try await SelfTest.bundledWAVs().asyncMap { try await speech.transcribe($0) }
        for (threads, speculative): (Int32, Bool) in [(2, true), (3, true), (2, false), (3, false), (4, false)] {
          let polish = try CPUPolish(threads: threads, speculative: speculative)
          for (i, text) in texts.enumerated() {
            for run in 0..<3 {
              let r = try polish.runWithStats(text)
              log([
                "stage": "threads_run", "threads": threads, "speculative": speculative,
                "text": i, "run": run,
                "total_ms": Int(r.stats.total_ms), "prefill_ms": Int(r.stats.prefill_ms),
                "decode_ms": Int(r.stats.decode_ms), "prompt_tokens": r.stats.prompt_tokens,
                "generated_tokens": r.stats.generated_tokens,
              ])
            }
          }
        }
        log(["stage": "done"])
        return
      }
      let cpuPolish = try CPUPolish()
      log(["stage": "cpu_polish_loaded"])
      let wavs = SelfTest.bundledWAVs()
      var keepAlive: SilentAudio?
      if mode == "-probe-background" {
        keepAlive = try SilentAudio()
        log(["stage": "waiting_for_background"])
        var waitedSeconds = 0.0
        while await MainActor.run(body: { UIApplication.shared.applicationState }) != .background,
          waitedSeconds < 60
        {
          try await Task.sleep(nanoseconds: 500_000_000)
          waitedSeconds += 0.5
        }
        try await Task.sleep(nanoseconds: 1_000_000_000)
        let state = await MainActor.run { UIApplication.shared.applicationState.rawValue }
        log(["stage": "background", "application_state": state])
      }
      for wav in wavs {
        for run in 0..<2 {
          let start = Date()
          let recognised = try await speech.transcribe(wav)
          let speechMilliseconds = Date().timeIntervalSince(start) * 1000
          let polished = try cpuPolish.run(recognised)
          log([
            "stage": "run", "file": wav.lastPathComponent, "run": run,
            "release_to_text_ms": Int(Date().timeIntervalSince(start) * 1000),
            "speech_ms": Int(speechMilliseconds), "cpu_polish_ms": Int(polished.milliseconds),
            "draft": polished.draft, "asr": recognised, "polished": polished.text,
          ])
        }
      }
      for wav in wavs {
        let samples = try SelfTest.readSamples(wav)
        let live = LiveRecognition(speech: speech)
        let format = AVAudioFormat(
          commonFormat: .pcmFormatFloat32, sampleRate: Recorder.sampleRate, channels: 1,
          interleaved: false)!
        let chunkSamples = Int(Recorder.sampleRate / 10)
        for offset in stride(from: 0, to: samples.count, by: chunkSamples) {
          let count = min(chunkSamples, samples.count - offset)
          let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(count))!
          buffer.frameLength = AVAudioFrameCount(count)
          samples.withUnsafeBufferPointer {
            buffer.floatChannelData![0].update(from: $0.baseAddress! + offset, count: count)
          }
          live.append(buffer)
          try await Task.sleep(nanoseconds: 100_000_000)
        }
        let released = Date()
        let recognised = try await live.finish()
        let speechMilliseconds = Date().timeIntervalSince(released) * 1000
        let polished = try cpuPolish.run(recognised)
        log([
          "stage": "live_run", "file": wav.lastPathComponent,
          "release_to_text_ms": Int(Date().timeIntervalSince(released) * 1000),
          "speech_tail_ms": Int(speechMilliseconds), "cpu_polish_ms": Int(polished.milliseconds),
          "asr": recognised, "polished": polished.text,
        ])
      }
      if keepAlive != nil, let wav = wavs.last {
        let engine = UtterEngine.shared
        try engine.queue.sync { try engine.load() }
        log(["stage": "gpu_begin"])
        let r = try engine.queue.sync { try engine.run(samples: try SelfTest.readSamples(wav)) }
        log(["stage": "gpu_done", "asr_ms": Int(r.asrMs), "polish_ms": Int(r.polishMs)])
      }
      withExtendedLifetime(keepAlive) {}
    } catch {
      log(["stage": "error", "error": "\(error)"])
    }
    log(["stage": "done"])
  }

  private static func log(_ fields: [String: Any]) {
    var f = fields
    f["footprint_mb"] = Int(Memory.footprintMB())
    let data = try! JSONSerialization.data(withJSONObject: f, options: [.sortedKeys])
    print("UTTER_PROBE " + String(decoding: data, as: UTF8.self))
  }
}

/// Loops silence so the audio background mode keeps the app running without
/// asking for the microphone.
private final class SilentAudio {
  private let engine = AVAudioEngine()
  private let player = AVAudioPlayerNode()

  init() throws {
    try AVAudioSession.sharedInstance().setCategory(.playback, options: .mixWithOthers)
    try AVAudioSession.sharedInstance().setActive(true)
    let format = AVAudioFormat(standardFormatWithSampleRate: 44_100, channels: 1)!
    let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 44_100)!
    buffer.frameLength = 44_100
    engine.attach(player)
    engine.connect(player, to: engine.mainMixerNode, format: format)
    try engine.start()
    player.scheduleBuffer(buffer, at: nil, options: .loops)
    player.play()
  }
}

extension Array {
  fileprivate func asyncMap<T>(_ transform: (Element) async throws -> T) async rethrows -> [T] {
    var results: [T] = []
    for element in self { results.append(try await transform(element)) }
    return results
  }
}
