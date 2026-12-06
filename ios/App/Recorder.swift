import AVFoundation

/// The microphone as 16 kHz mono float samples. The engine keeps running
/// between dictations while a keyboard session is open (that is what keeps
/// the app alive in the background); only buffers between begin() and end()
/// are kept.
final class Recorder {
  static let sampleRate = 16_000.0
  private let engine = AVAudioEngine()
  private let lock = NSLock()
  private var samples: [Float] = []
  private var capturing = false
  private(set) var isRunning = false

  func requestPermission() async -> Bool {
    await AVAudioApplication.requestRecordPermission()
  }

  /// Starts the audio session and the engine; captures nothing yet.
  func startEngine() throws {
    guard !isRunning else { return }
    let session = AVAudioSession.sharedInstance()
    try session.setCategory(.playAndRecord, mode: .measurement, options: [.mixWithOthers, .defaultToSpeaker, .allowBluetoothHFP])
    try session.setActive(true)
    let input = engine.inputNode
    let inFormat = input.outputFormat(forBus: 0)
    guard
      let outFormat = AVAudioFormat(
        commonFormat: .pcmFormatFloat32, sampleRate: Self.sampleRate, channels: 1,
        interleaved: false),
      let converter = AVAudioConverter(from: inFormat, to: outFormat)
    else { throw NSError(domain: "Recorder", code: 1) }
    input.installTap(onBus: 0, bufferSize: 4096, format: inFormat) { [weak self] buffer, _ in
      self?.append(buffer, converter: converter, outFormat: outFormat)
    }
    engine.prepare()
    try engine.start()
    isRunning = true
  }

  func stopEngine() {
    guard isRunning else { return }
    engine.inputNode.removeTap(onBus: 0)
    engine.stop()
    try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    isRunning = false
  }

  func begin() {
    lock.lock()
    samples.removeAll(keepingCapacity: true)
    capturing = true
    lock.unlock()
  }

  /// The samples since begin().
  func end() -> [Float] {
    lock.lock()
    defer { lock.unlock() }
    capturing = false
    return samples
  }

  private func append(_ buffer: AVAudioPCMBuffer, converter: AVAudioConverter, outFormat: AVAudioFormat) {
    lock.lock()
    let keep = capturing
    lock.unlock()
    guard keep else { return }
    let ratio = outFormat.sampleRate / buffer.format.sampleRate
    let capacity = AVAudioFrameCount(Double(buffer.frameLength) * ratio) + 16
    guard let out = AVAudioPCMBuffer(pcmFormat: outFormat, frameCapacity: capacity) else { return }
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
    guard error == nil, let channel = out.floatChannelData?[0] else { return }
    let chunk = UnsafeBufferPointer(start: channel, count: Int(out.frameLength))
    lock.lock()
    if capturing { samples.append(contentsOf: chunk) }
    lock.unlock()
  }
}
