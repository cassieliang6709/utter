import AVFoundation

/// The microphone as 16 kHz mono float samples. The engine keeps running
/// between dictations while a keyboard session is open (that is what keeps
/// the app alive in the background); only buffers between begin() and end()
/// are kept.
final class Recorder {
  static let sampleRate = 16_000.0
  private let engine = AVAudioEngine()
  private let engineQueue = DispatchQueue(label: "dev.cassie.utter.recorder.engine", qos: .userInitiated)
  private let lock = NSLock()
  private var samples: [Float] = []
  private var capturing = false
  private var needsConverterReset = false
  /// Receives each 16 kHz buffer while capturing (called on the tap thread).
  private var onBuffer: ((AVAudioPCMBuffer) -> Void)?
  /// Built from the first buffer's format (the tap thread only).
  private var converter: AVAudioConverter?
  private var outFormat: AVAudioFormat?
  private var wantsRunning = false
  private var tapInstalled = false
  private var interruptionObserver: NSObjectProtocol?
  private var routeChangeObserver: NSObjectProtocol?
  private var runningFlag = false
  var isRunning: Bool {
    lock.lock()
    defer { lock.unlock() }
    return runningFlag && engine.isRunning
  }

  var hasPermission: Bool {
    AVAudioApplication.shared.recordPermission == .granted
  }

  deinit {
    removeSessionObservers()
  }

  func requestPermission() async -> Bool {
    if hasPermission { return true }
    return await AVAudioApplication.requestRecordPermission()
  }

  /// Starts the audio session and the engine synchronously on the engine queue.
  func startEngine() throws {
    try engineQueue.sync {
      try startEngineOnQueue()
    }
  }

  /// Starts the audio session and engine off the main thread so UI touch handling never stalls.
  func startEngineAsync() async throws {
    try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
      engineQueue.async {
        do {
          try self.startEngineOnQueue()
          cont.resume()
        } catch {
          cont.resume(throwing: error)
        }
      }
    }
  }

  private func startEngineOnQueue() throws {
    if isRunning { return }
    wantsRunning = true
    installSessionObservers()
    try configureAndStartEngine()
  }

  private func configureAndStartEngine() throws {
    let session = AVAudioSession.sharedInstance()
    // Omit .allowBluetoothHFP so AirPods stay in high-quality A2DP playback
    // while the iPhone's built-in microphone handles dictation.
    try session.setCategory(.playAndRecord, mode: .measurement, options: [.mixWithOthers, .defaultToSpeaker])
    try? session.setPreferredIOBufferDuration(0.02)
    try session.setActive(true)
    guard
      let format = AVAudioFormat(
        commonFormat: .pcmFormatFloat32, sampleRate: Self.sampleRate, channels: 1,
        interleaved: false)
    else { throw NSError(domain: "Recorder", code: 1) }
    outFormat = format
    if tapInstalled {
      engine.inputNode.removeTap(onBus: 0)
      tapInstalled = false
    }
    if engine.isRunning {
      engine.stop()
    }
    converter = nil
    // format: nil takes the bus's own format. Passing the inputNode's
    // outputFormat read here threw "Failed to create tap due to format
    // mismatch" on the iPhone SE 3 (48 kHz) and ended the app.
    engine.inputNode.installTap(onBus: 0, bufferSize: 1024, format: nil) { [weak self] buffer, _ in
      self?.append(buffer, outFormat: format)
    }
    tapInstalled = true
    engine.prepare()
    do {
      try engine.start()
      setRunning(true)
    } catch {
      engine.inputNode.removeTap(onBus: 0)
      tapInstalled = false
      setRunning(false)
      throw error
    }
  }

  func stopEngine() {
    engineQueue.sync {
      stopEngineOnQueue()
    }
  }

  func stopEngineAsync() {
    engineQueue.async {
      self.stopEngineOnQueue()
    }
  }

  private func stopEngineOnQueue() {
    wantsRunning = false
    removeSessionObservers()
    if tapInstalled {
      engine.inputNode.removeTap(onBus: 0)
      tapInstalled = false
    }
    if engine.isRunning || isRunning {
      engine.stop()
    }
    try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    setRunning(false)
  }

  private func setRunning(_ value: Bool) {
    lock.lock()
    runningFlag = value
    lock.unlock()
  }

  private func installSessionObservers() {
    guard interruptionObserver == nil else { return }
    let nc = NotificationCenter.default
    interruptionObserver = nc.addObserver(
      forName: AVAudioSession.interruptionNotification, object: nil, queue: nil
    ) { [weak self] note in
      self?.engineQueue.async { self?.handleInterruption(note) }
    }
    routeChangeObserver = nc.addObserver(
      forName: AVAudioSession.routeChangeNotification, object: nil, queue: nil
    ) { [weak self] _ in
      self?.engineQueue.async { self?.recoverIfNeeded() }
    }
  }

  private func removeSessionObservers() {
    let nc = NotificationCenter.default
    if let o = interruptionObserver {
      nc.removeObserver(o)
      interruptionObserver = nil
    }
    if let o = routeChangeObserver {
      nc.removeObserver(o)
      routeChangeObserver = nil
    }
  }

  private func handleInterruption(_ note: Notification) {
    guard
      let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
      let type = AVAudioSession.InterruptionType(rawValue: raw)
    else { return }
    switch type {
    case .began:
      setRunning(false)
    case .ended:
      recoverIfNeeded()
    @unknown default:
      break
    }
  }

  private func recoverIfNeeded() {
    guard wantsRunning, !engine.isRunning else { return }
    try? configureAndStartEngine()
  }

  /// Starts capturing; onBuffer also gets each 16 kHz buffer until end().
  func begin(onBuffer: ((AVAudioPCMBuffer) -> Void)? = nil) {
    lock.lock()
    samples.removeAll(keepingCapacity: true)
    self.onBuffer = onBuffer
    needsConverterReset = true
    capturing = true
    lock.unlock()
  }

  /// The samples since begin().
  func end() -> [Float] {
    lock.lock()
    defer { lock.unlock() }
    capturing = false
    onBuffer = nil
    let captured = samples
    samples = []
    return captured
  }

  private func append(_ buffer: AVAudioPCMBuffer, outFormat: AVAudioFormat) {
    lock.lock()
    let keep = capturing
    let shouldReset = needsConverterReset
    if shouldReset { needsConverterReset = false }
    lock.unlock()
    guard keep else { return }
    if converter?.inputFormat != buffer.format {
      converter = AVAudioConverter(from: buffer.format, to: outFormat)
    } else if shouldReset {
      converter?.reset()
    }
    guard let converter else { return }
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
    guard error == nil, out.frameLength > 0, let channel = out.floatChannelData?[0] else { return }
    let chunk = UnsafeBufferPointer(start: channel, count: Int(out.frameLength))
    var callback: ((AVAudioPCMBuffer) -> Void)?
    lock.lock()
    if capturing {
      samples.append(contentsOf: chunk)
      callback = onBuffer
    }
    lock.unlock()
    callback?(out)
  }
}
