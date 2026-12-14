import VoxtNewHelperKit
@preconcurrency import AVFoundation
import CoreAudio
import Foundation

// Microphone capture for a session: AVAudioEngine's input, downmixed to
// mono, resampled (AVAudioConverter, one per engine so the resampler's
// state carries over) to the asked rate and cut into capture.pcm frames
// (PCM16 LE) with capture.level about 20 times a second (PCMFramer).
//
// capture.start is a job: capture.started at the first audio, then the
// frames, and its answer when it ends; capture.stop flushes the queued
// audio and the partial last frame before the job answers.
//
// - Devices are tried in the user's order (Core Audio UIDs), then the
//   default input (fellBack).
// - Engines that deliver no audio are limited (Voxt's lesson: Bluetooth
//   and some USB inputs start without a single callback; a chosen input
//   can also keep reconfiguring itself before any buffer arrives): the
//   watchdog rebuilds an engine silent for 1.2 s, and a rebuilt engine
//   that was silent counts the same (NoAudioEscalation). The second
//   silent engine starts on the default input, a third ends the job (an
//   error when no audio came at all); an engine with audio resets it.
// - A configuration change rebuilds a stopped engine or follows a new
//   default input. An input going away moves the recording to the
//   next of devices still connected, else the default input (deviceLost;
//   the default input follows the new default); none left ends it.
// - Tests only: VOXTNEW_HELPER_CAPTURE_FILE names an audio file that
//   stands in for the microphone (CaptureFileConfig): the same conversion,
//   framing, notifications and endings, at a microphone's pace, without
//   asking for the microphone. capture.system: SystemCapture.swift.

// MARK: Capture

/// Runs one capture.start and one capture.system at a time.
final class CaptureManager: @unchecked Sendable {
    let out: Writer
    /// The test-only file inputs (VOXTNEW_HELPER_CAPTURE_FILE,
    /// VOXTNEW_HELPER_SYSTEM_FILE), else nil.
    let file: CaptureFileConfig?
    let systemFile: CaptureFileConfig?
    private let lock = NSLock()
    private var runs = CaptureSlots<CaptureRun>()
    private let warmPool = WarmCapturePool()
    private var pendingStarts = Set<String>()
    private var pendingCancels: [String: Double] = [:]
    private static let pendingCancelTTLMs = 30_000.0
    private static let maxPendingCancels = 256

    init(out: Writer, environment env: [String: String] = ProcessInfo.processInfo.environment) {
        self.out = out
        file = CaptureFileConfig.from(environment: env)
        systemFile = CaptureFileConfig.system(from: env)
        if let file { log("capture reads \(file.path) at \(file.speed)× instead of the microphone (\(CaptureFileConfig.fileVariable): tests only)") }
        if let systemFile { log("capture.system reads \(systemFile.path) instead of the system's sound (\(CaptureFileConfig.systemFileVariable): tests only)") }
    }

    /// Records a capture.start / capture.system request synchronously on the
    /// stdin thread before its async Task starts.
    func registerStart(job: String) {
        lock.withLock {
            _ = pendingStarts.insert(job)
        }
    }

    private func prunePendingCancelsLocked(now: Double) {
        pendingCancels = pendingCancels.filter { now - $0.value <= Self.pendingCancelTTLMs }
        if pendingCancels.count > Self.maxPendingCancels {
            let keep = pendingCancels.sorted { $0.value > $1.value }.prefix(Self.maxPendingCancels)
            pendingCancels = Dictionary(uniqueKeysWithValues: keep.map { ($0.key, $0.value) })
        }
    }

    private func consumePendingCancelLocked(job: String) -> Bool {
        prunePendingCancelsLocked(now: monotonicMs())
        return pendingCancels.removeValue(forKey: job) != nil
    }

    /// Starts the capture.start job, or capture.system's (system): the run
    /// answers it when it ends.
    func start(job: String, _ p: CaptureParams, system: Bool = false, clock: RequestClock) async throws {
        defer {
            lock.withLock { _ = pendingStarts.remove(job) }
        }
        if lock.withLock({ consumePendingCancelLocked(job: job) }) {
            throw RPCError(Code.cancelled, "The recording was cancelled")
        }
        if file == nil && !system {
            switch AVCaptureDevice.authorizationStatus(for: .audio) {
            case .authorized: break
            case .notDetermined:
                if !(await AVCaptureDevice.requestAccess(for: .audio)) {
                    throw RPCError.denied(PermissionName.microphone, "VoxtNew may not use the microphone")
                }
            default:
                throw RPCError.denied(PermissionName.microphone, "VoxtNew may not use the microphone")
            }
        }
        let r: CaptureRun = try lock.withLock {
            if consumePendingCancelLocked(job: job) {
                throw RPCError(Code.cancelled, "The recording was cancelled")
            }
            let r = CaptureRun(out: out, job: job, params: p, system: system, file: system ? systemFile : file,
                               warmPool: system ? nil : warmPool, t0: clock.received) { [weak self] ended in
                self?.lock.withLock { self?.runs.release(ended) }
            }
            try runs.claim(system ? Method.captureSystem : Method.captureStart, job: job, r)
            pendingStarts.remove(job)
            return r
        }
        do {
            try r.begin()
        } catch {
            if r.wasEnded {
                return
            }
            lock.withLock { runs.release(r) }
            throw error
        }
    }

    /// Ends the job's recording (it answers first); false when not running.
    func stop(job: String) -> Bool {
        guard let r = lock.withLock({ runs.run(job: job) }) else { return false }
        return r.finish(reason: CaptureReason.stopped)
    }

    /// Discards the job's recording (it answers cancelled first). If a
    /// capture.start was registered but has not claimed its slot yet, records
    /// the cancellation so start aborts without touching AVAudioEngine.
    func cancel(job: String) -> Bool {
        let (existing, pending): (CaptureRun?, Bool) = lock.withLock {
            let now = monotonicMs()
            prunePendingCancelsLocked(now: now)
            if let r = runs.run(job: job) {
                return (r, false)
            }
            pendingCancels[job] = now
            return (nil, pendingStarts.contains(job))
        }
        if let existing {
            return existing.cancel()
        }
        return pending
    }

    func releaseWarm(reason: String = "capture.release") {
        warmPool.release(reason: reason)
    }

    func cancelAll() {
        warmPool.release(reason: "helper exit")
        for r in lock.withLock({ runs.all }) { _ = r.cancel() }
    }
}

/// An input to try: a chosen device, or the default input (id nil).
private struct Candidate {
    var uid: String?
}

/// One recording, possibly over several engines (restarts).
final class CaptureRun: @unchecked Sendable {
    let out: Writer
    let job: String
    let params: CaptureParams
    /// capture.system: the default output's tap (SystemTap) instead of an engine.
    let system: Bool
    let file: CaptureFileConfig?
    let warmPool: WarmCapturePool?
    let onEnd: (CaptureRun) -> Void
    private let rate: Int
    private let maxSamples: Int?
    private let queue = DispatchQueue(label: "voxtnew.capture", qos: .userInteractive)
    // Lock order is strictly queue -> engineLock -> lock (engineLock is never held across queue.sync).
    private let engineLock = NSLock()
    private let lock = NSLock()

    private var engineHandle: WarmEngineHandle?
    private var tap: SystemTap?
    private var deviceID: AudioObjectID = 0
    private var deviceUID = ""
    private var usingDefault = true
    private var fellBack = false
    private var fallbackReason: String?
    private var resampler: MonoResampler?
    private var inputFormat: AVAudioFormat?
    private var framer: PCMFramer
    // The native system tap may produce no callbacks while the output is idle.
    // Both are owned by the capture queue.
    private var systemClock: SystemCaptureClock?
    private var systemSilenceTimer: DispatchSourceTimer?
    private static let silence = [Float](repeating: 0, count: 1024)
    /// The file input's name and its pacing timer (tests only).
    private var sourceName: String?
    private var fileTimer: DispatchSourceTimer?
    private var generation = 0
    private var callbacksThisEngine = 0
    private var restarts = 0
    private var escalation = NoAudioEscalation()
    private var ended = false
    private var startedSent = false
    private var frames = 0
    private var peak: Double = -120
    private let t0: Double
    private var firstFrameMs: Double?
    private let cpu0 = cpuSeconds()
    private var configObserver: NSObjectProtocol?
    private var watcher: DispatchSourceTimer?

    init(out: Writer, job: String, params: CaptureParams, system: Bool, file: CaptureFileConfig?,
         warmPool: WarmCapturePool? = nil, t0: Double, onEnd: @escaping (CaptureRun) -> Void) {
        self.out = out
        self.job = job
        self.params = params
        self.system = system
        self.file = file
        self.warmPool = warmPool
        self.t0 = t0
        self.onEnd = onEnd
        rate = max(8000, params.sampleRate ?? 16000)
        framer = PCMFramer(sampleRate: rate, frameMs: params.frameMs ?? 100, levelHz: params.levelHz ?? 20)
        if let m = params.maxSeconds, m > 0 { maxSamples = Int(m * Double(rate)) } else { maxSamples = nil }
    }

    var wasEnded: Bool { lock.withLock { ended } }

    /// Starts on the first device that starts, else the default input.
    func begin() throws {
        if wasEnded { return }
        if let file {
            return try engineLock.withLock {
                if wasEnded { return }
                try startFile(file)
            }
        }
        if system {
            return try queue.sync {
                if wasEnded { return }
                try startSystem()
                let now = monotonicMs()
                systemClock = SystemCaptureClock(sampleRate: rate, startedAt: now)
                sendStarted(at: now)
                startSystemSilenceTimer()
            }
        }
        if tryResumeWarm() {
            return
        }
        var reasons: [String] = []
        for uid in params.devices ?? [] where !uid.isEmpty {
            let started: Bool = engineLock.withLock {
                if wasEnded { return true }
                do {
                    try startEngine(uid: uid)
                    return true
                } catch {
                    reasons.append(errorMessage(error))
                    return false
                }
            }
            if started { break }
        }
        if wasEnded { return }
        var fallbackStarted = false
        try engineLock.withLock {
            if wasEnded { return }
            if lock.withLock({ engineHandle == nil }) {
                if !reasons.isEmpty {
                    lock.withLock {
                        fellBack = true
                        fallbackReason = reasons.joined(separator: "; ")
                    }
                }
                do {
                    try startEngine(uid: nil)
                    fallbackStarted = !reasons.isEmpty
                } catch {
                    throw RPCError(Code.deviceUnavailable, "No input could start: " + (reasons + [errorMessage(error)]).joined(separator: "; "),
                                   data: .object(["device": .string(params.devices?.first ?? "default")]))
                }
            }
            if !wasEnded {
                startWatchers()
            }
        }
        if fallbackStarted && !wasEnded {
            out.logLine("warning", "capture: \(reasons.joined(separator: "; ")): recording from the default input", job: job)
        }
    }

    private var preferBuiltInOverBluetooth: Bool {
        params.preferBuiltInOverBluetooth ?? false
    }

    /// Resolves the target device ID on the hot path without full enumeration
    /// and attempts to claim a matching warm-idle engine with its pre-roll buffer.
    private func tryResumeWarm() -> Bool {
        guard let warmPool else { return false }
        let explicitUIDs = (params.devices ?? []).filter { !$0.isEmpty }
        let targetID: AudioObjectID
        let usingDef: Bool
        if explicitUIDs.isEmpty {
            guard let resolved = resolveDefaultCaptureDevice(preferBuiltInOverBluetooth: preferBuiltInOverBluetooth) else {
                warmPool.release(reason: "no default input")
                return false
            }
            targetID = resolved.device.id
            usingDef = true
        } else {
            var found: AudioObjectID = 0
            for uid in explicitUIDs {
                if let id = findDevice(uid: uid) {
                    found = id
                    break
                }
            }
            if found == 0 {
                warmPool.release(reason: "chosen input unavailable")
                return false
            }
            targetID = found
            usingDef = false
        }

        var resumedPreRollCount = 0
        var resumedDeviceName = ""
        let resumed: Bool = engineLock.withLock {
            if wasEnded { return true }
            let gen: Int = lock.withLock {
                generation += 1
                callbacksThisEngine = 0
                return generation
            }
            guard let claimed = warmPool.claim(expectedDeviceID: targetID, rate: rate) else {
                return false
            }
            let handle = claimed.handle
            if wasEnded {
                handle.teardown()
                return true
            }
            lock.withLock {
                engineHandle = handle
                deviceID = handle.deviceID
                deviceUID = handle.deviceUID
                usingDefault = usingDef
                resampler = handle.resampler
                inputFormat = handle.inputFormat
                callbacksThisEngine = 1
                escalation.engineHeard()
            }
            let now = monotonicMs()
            let preRoll = claimed.preRoll
            resumedPreRollCount = preRoll.count
            resumedDeviceName = handle.deviceName
            // Enqueue pre-roll on the serial capture queue BEFORE attaching the
            // live tap sink so live callbacks can never overtake pre-roll samples.
            queue.async { [weak self] in
                guard let self, !self.wasEnded else { return }
                self.sendStarted(at: now)
                if !preRoll.isEmpty {
                    let (fs, levels) = self.framer.push(preRoll)
                    self.emit(fs, levels)
                    if let maxSamples = self.maxSamples, self.framer.samplesSeen >= maxSamples {
                        self.endAsync(reason: CaptureReason.maxSeconds)
                    }
                }
            }
            handle.setSink { [weak self] monoBuf, at in
                self?.receiveMono(monoBuf, generation: gen, at: at)
            }
            if !wasEnded {
                startWatchers()
            }
            return true
        }
        guard resumed else { return false }
        if wasEnded {
            return true
        }
        if !resumedDeviceName.isEmpty {
            let preRollMs = Int(Double(resumedPreRollCount) * 1000.0 / Double(rate))
            log("capture: resumed warm engine on \(resumedDeviceName) with \(preRollMs) ms pre-roll")
            queue.sync {}
        }
        return true
    }

    /// Builds and starts an engine on uid (nil: the default input, avoiding
    /// Bluetooth when preferBuiltInOverBluetooth is enabled).
    private func startEngine(uid: String?) throws {
        let device: AudioObjectID
        let deviceTransportName: String?
        let mustSelectDevice: Bool
        if let uid {
            guard let id = findDevice(uid: uid) else { throw RPCError(Code.deviceUnavailable, "input \(uid) not found") }
            device = id
            deviceTransportName = deviceTransport(id)
            mustSelectDevice = true
        } else {
            guard let resolved = resolveDefaultCaptureDevice(preferBuiltInOverBluetooth: preferBuiltInOverBluetooth) else {
                throw RPCError(Code.deviceUnavailable, "no default input")
            }
            device = resolved.device.id
            deviceTransportName = resolved.device.transport
            mustSelectDevice = resolved.avoidedBluetooth
            if resolved.avoidedBluetooth {
                log("capture: default input is Bluetooth (\(resolved.defaultName)); using built-in microphone (\(resolved.device.name))")
            }
        }
        let engine = AVAudioEngine()
        let input = engine.inputNode
        if mustSelectDevice, let unit = input.audioUnit {
            var id = device
            let status = AudioUnitSetProperty(unit, kAudioOutputUnitProperty_CurrentDevice, kAudioUnitScope_Global, 0,
                                              &id, UInt32(MemoryLayout<AudioObjectID>.size))
            if status != noErr { throw RPCError(Code.deviceUnavailable, "\(deviceName(device)) cannot be selected (\(status))") }
        }
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else {
            throw RPCError(Code.deviceUnavailable, "\(deviceName(device)) has no usable format")
        }
        guard let res = MonoResampler(inputRate: format.sampleRate, rate: rate) else {
            throw RPCError(Code.deviceUnavailable, "cannot convert \(Int(format.sampleRate)) Hz")
        }
        let uidString = stringProperty(device, kAudioDevicePropertyDeviceUID) ?? ""
        let nameString = deviceName(device)
        let handle = WarmEngineHandle(
            engine: engine,
            deviceID: device,
            deviceUID: uidString,
            deviceName: nameString,
            transport: deviceTransportName,
            inputFormat: format,
            resampler: res,
            rate: rate
        )
        let gen: Int = lock.withLock {
            generation += 1
            callbacksThisEngine = 0
            engineHandle = handle
            deviceID = device
            deviceUID = uidString
            usingDefault = uid == nil
            resampler = res
            inputFormat = format
            return generation
        }
        handle.setSink { [weak self] monoBuf, at in
            self?.receiveMono(monoBuf, generation: gen, at: at)
        }
        input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
            handle.deliver(buffer)
        }
        engine.prepare()
        do {
            try engine.start()
        } catch {
            handle.teardown()
            lock.withLock { if self.engineHandle === handle { self.engineHandle = nil } }
            throw RPCError(Code.deviceUnavailable, "\(nameString) did not start (\((error as NSError).code))")
        }
        armWatchdog(generation: gen)
    }

    private func startSystemSilenceTimer() {
        let timer = DispatchSource.makeTimerSource(queue: queue)
        timer.schedule(deadline: .now() + .milliseconds(100), repeating: .milliseconds(100))
        timer.setEventHandler { [weak self] in
            guard let self, !self.lock.withLock({ self.ended }), let clock = self.systemClock else { return }
            self.padSystemSilence(clock.silenceWhileIdle(at: monotonicMs(), written: self.framer.samplesSeen))
            if let limit = self.maxSamples, self.framer.samplesSeen >= limit {
                self.endAsync(reason: CaptureReason.maxSeconds)
            }
        }
        systemSilenceTimer = timer
        timer.resume()
    }

    func padSystemSilence(_ samples: Int) {
        let capacity = maxSamples.map { max(0, $0 - framer.samplesSeen) } ?? samples
        var remaining = min(samples, capacity)
        Self.silence.withUnsafeBufferPointer { silence in
            while remaining > 0 {
                let count = min(remaining, silence.count)
                let (frames, levels) = framer.push(UnsafeBufferPointer(rebasing: silence[..<count]))
                emit(frames, levels)
                remaining -= count
            }
        }
    }

    /// capture.system: a tap on the default output, whose buffers go
    /// through receive() like the engine's; a new default output restarts it.
    private func startSystem() throws {
        let tap = try SystemTap(systemTapPlan(ownPIDs: [getpid(), getppid()])) { [weak self] in
            guard let self else { return }
            self.queue.async { self.restart(reason: CaptureReason.configurationChange) }
        }
        guard let res = MonoResampler(inputRate: tap.format.sampleRate, rate: rate) else {
            tap.stop()
            throw RPCError(Code.deviceUnavailable, "cannot convert \(Int(tap.format.sampleRate)) Hz")
        }
        let gen: Int = lock.withLock {
            generation += 1
            callbacksThisEngine = 0
            self.tap = tap
            deviceID = tap.deviceID
            deviceUID = tap.outputUID
            usingDefault = true
            resampler = res
            inputFormat = tap.format
            return generation
        }
        do {
            try tap.start { [weak self] b, _ in self?.receive(b, generation: gen) }
        } catch {
            lock.withLock { if self.tap === tap { self.tap = nil } }
            tap.stop()
            throw error
        }
    }

    /// The test-only file input: the file's buffers go through receive()
    /// like the tap's, paced by a timer; no watchdog or device watcher.
    private func startFile(_ fc: CaptureFileConfig) throws {
        let player: CaptureFilePlayer
        do {
            player = try CaptureFilePlayer(path: fc.path, speed: fc.speed)
        } catch {
            throw RPCError(Code.deviceUnavailable, "\(fc.name) cannot be read: \(errorMessage(error))",
                           data: .object(["device": .string("file:" + fc.name)]))
        }
        guard let res = MonoResampler(inputRate: player.format.sampleRate, rate: rate) else {
            throw RPCError(Code.deviceUnavailable, "cannot convert \(Int(player.format.sampleRate)) Hz")
        }
        let gen: Int = lock.withLock {
            generation += 1
            deviceID = 0
            deviceUID = "file:" + fc.name
            sourceName = fc.name
            usingDefault = false
            resampler = res
            inputFormat = player.format
            return generation
        }
        let t = DispatchSource.makeTimerSource(queue: DispatchQueue(label: "voxtnew.capture.file", qos: .userInteractive))
        t.schedule(deadline: .now(), repeating: .milliseconds(10), leeway: .milliseconds(2))
        t.setEventHandler { [weak self] in
            for b in player.due(now: monotonicMs()) { self?.receive(b, generation: gen) }
        }
        lock.withLock { fileTimer = t }
        t.resume()
    }

    private func armWatchdog(generation gen: Int) {
        queue.asyncAfter(deadline: .now() + 1.2) { [weak self] in
            self?.restart(reason: CaptureReason.noCallback, silentGeneration: gen)
        }
    }

    /// Rebuilds the engine (on the queue), on the inputs of restartOrder in
    /// turn. A chosen input that went away makes it deviceLost; when no
    /// other input starts, that recording ends with what it has.
    private func restart(reason: String, silentGeneration: Int? = nil) {
        let restart = lock.withLock { () -> (attempt: Int, preferred: String?, wasDefault: Bool, step: NoAudioEscalation.Step?)? in
            guard !ended else { return nil }
            if let silentGeneration {
                guard generation == silentGeneration, callbacksThisEngine == 0 else { return nil }
            }
            // A microphone rebuild before the first buffer counts like a watchdog timeout.
            // For system audio only the watchdog counts, as output changes can happen before playback begins.
            let silent = callbacksThisEngine == 0 && (!system || silentGeneration != nil)
            restarts += 1
            let step = silent ? escalation.silentEngine() : nil
            return (restarts, usingDefault ? nil : deviceUID, usingDefault, step)
        }
        guard let (attempt, preferred, wasDefault, step) = restart else { return }
        if step == .end {
            let id = lock.withLock { deviceID }
            if system {
                return endAsync(noAudio: "No input gave audio: \(deviceName(id)) delivered nothing within 1.2 s, 2 times")
            }
            return endAsync(noAudio: "No input gave audio: \(deviceName(id)) delivered nothing on three consecutive starts")
        }
        var failure: Error?
        let gone = !system && preferred.map { findDevice(uid: $0).map(isAlive) != true } ?? false
        let aborted = engineLock.withLock { () -> Bool in
            if wasEnded { return true }
            stopEngine()
            for uid in system ? [nil] : restartOrder(devices: params.devices ?? [], current: preferred, gone: gone, toDefault: step == .default) {
                do {
                    try system ? startSystem() : startEngine(uid: uid)
                    failure = nil
                    break
                } catch {
                    failure = error
                }
            }
            return false
        }
        if aborted { return }
        if let failure {
            return gone ? endAsync(reason: CaptureReason.deviceLost) : endAsync(noAudio: "restart failed: \(errorMessage(failure))")
        }
        let (uid, id) = lock.withLock { () -> (String, AudioObjectID) in
            if !wasDefault && !startedSent && (usingDefault || deviceUID != preferred) {
                fellBack = true
                fallbackReason = "\(preferred ?? "the input") " + (gone ? "went away" : "gave no audio")
            }
            return (deviceUID, deviceID)
        }
        out.notify(Method.captureRestarted, RestartedParams(job: job, reason: gone ? CaptureReason.deviceLost : reason, attempt: attempt,
                                                            device: uid, deviceName: system ? nil : deviceName(id)))
    }

    private func startWatchers() {
        configObserver = NotificationCenter.default.addObserver(forName: .AVAudioEngineConfigurationChange, object: nil, queue: nil) { [weak self] n in
            guard let self, let notifiedEngine = n.object as? AVAudioEngine else { return }
            let notifiedGeneration: Int? = self.lock.withLock {
                notifiedEngine === self.engineHandle?.engine && !self.ended ? self.generation : nil
            }
            guard let notifiedGeneration else { return }
            self.queue.async {
                let (engine, usingDefault, deviceID) = self.lock.withLock {
                    (self.generation == notifiedGeneration && !self.ended ? self.engineHandle?.engine : nil, self.usingDefault, self.deviceID)
                }
                guard let engine else { return }
                let expectedDefaultID = resolveDefaultCaptureDevice(preferBuiltInOverBluetooth: self.preferBuiltInOverBluetooth)?.device.id ?? 0
                // Setting CurrentDevice can report a configuration change after the engine is already running on that device.
                if engine.isRunning && (!usingDefault || expectedDefaultID == deviceID) { return }
                self.restart(reason: CaptureReason.configurationChange)
            }
        }
        let t = DispatchSource.makeTimerSource(queue: queue)
        t.schedule(deadline: .now() + 0.25, repeating: 0.25)
        t.setEventHandler { [weak self] in
            guard let self else { return }
            let (id, done) = self.lock.withLock { (self.deviceID, self.ended) }
            // The tap's own listener follows the default output.
            if done || id == 0 || self.system || isAlive(id) { return }
            self.restart(reason: CaptureReason.deviceLost)
        }
        t.resume()
        watcher = t
    }

    private func stopEngine() {
        let (handle, t, tp): (WarmEngineHandle?, DispatchSourceTimer?, SystemTap?) = lock.withLock {
            let r = (engineHandle, fileTimer, tap)
            engineHandle = nil
            fileTimer = nil
            tap = nil
            return r
        }
        t?.cancel()
        tp?.stop()
        handle?.teardown()
    }

    private func detachParkableHandle(reason: String) -> WarmEngineHandle? {
        guard !system, file == nil, warmPool != nil, reason == CaptureReason.stopped,
              (params.keepAliveSeconds ?? 0) > 0 else {
            return nil
        }
        return engineLock.withLock {
            watcher?.cancel()
            watcher = nil
            if let o = configObserver {
                NotificationCenter.default.removeObserver(o)
                configObserver = nil
            }
            guard let handle = lock.withLock({ engineHandle }),
                  isKeepAliveEligibleTransport(handle.transport),
                  handle.engine.isRunning else {
                return nil
            }
            lock.withLock { engineHandle = nil }
            handle.setSink(nil)
            return handle
        }
    }

    private func stopSource() {
        if system && file == nil {
            // The tap and the timer can also be used by work on this queue.
            queue.sync {
                systemSilenceTimer?.cancel()
                systemSilenceTimer = nil
                stopEngine()
            }
        } else {
            engineLock.withLock {
                stopEngine()
            }
        }
    }

    /// The tap (or the file input): downmix to mono at the input's rate,
    /// then convert on the queue.
    private func receive(_ buffer: AVAudioPCMBuffer, generation gen: Int) {
        let mono: AVAudioFormat? = lock.withLock {
            guard gen == generation, !ended else { return nil }
            callbacksThisEngine += 1
            if !system && callbacksThisEngine == 1 { escalation.engineHeard() }
            return resampler?.mono
        }
        guard let mono, let copy = MonoResampler.downmix(buffer, into: mono) else { return }
        let at = monotonicMs()
        queue.async { [weak self] in self?.process(copy, generation: gen, at: at) }
    }

    /// Receives an already-downmixed mono buffer from WarmEngineHandle.
    private func receiveMono(_ monoBuffer: AVAudioPCMBuffer, generation gen: Int, at: Double) {
        let accepted: Bool = lock.withLock {
            guard gen == generation, !ended else { return false }
            callbacksThisEngine += 1
            if !system && callbacksThisEngine == 1 { escalation.engineHeard() }
            return true
        }
        guard accepted else { return }
        queue.async { [weak self] in self?.process(monoBuffer, generation: gen, at: at) }
    }

    /// On the queue: convert and frame the audio. For the mic and file
    /// inputs, the first buffer also marks the start.
    private func process(_ buffer: AVAudioPCMBuffer, generation gen: Int, at: Double) {
        // Not "ended": finish() lets the buffers already queued through.
        guard let res = lock.withLock({ gen == generation ? resampler : nil }) else { return }
        sendStarted(at: at)
        guard let converted = res.convert(buffer), let samples = converted.floatChannelData?[0] else { return }
        if let missing = systemClock?.silenceBeforeBuffer(at: at, samples: Int(converted.frameLength), written: framer.samplesSeen) {
            padSystemSilence(missing)
        }
        let (fs, levels) = framer.push(UnsafeBufferPointer(start: samples, count: Int(converted.frameLength)))
        emit(fs, levels)
        if let maxSamples, framer.samplesSeen >= maxSamples {
            endAsync(reason: CaptureReason.maxSeconds)
        }
    }

    private func sendStarted(at: Double) {
        let started: CaptureStartedParams? = lock.withLock {
            guard !startedSent else { return nil }
            startedSent = true
            // capture.system never names the output (a Bluetooth name may be a person's) and reports the mono mix.
            return CaptureStartedParams(job: job, device: deviceUID, deviceName: system ? "" : sourceName ?? deviceName(deviceID), fellBack: fellBack,
                                        fallbackReason: fellBack ? fallbackReason : nil,
                                        deviceSampleRate: Int(inputFormat?.sampleRate ?? 0), deviceChannels: system ? 1 : Int(inputFormat?.channelCount ?? 0),
                                        sampleRate: rate, startMs: ((at - t0) * 10).rounded() / 10)
        }
        if let started { out.notify(Method.captureStarted, started) }
    }

    private func emit(_ fs: [PCMFramer.Frame], _ levels: [PCMFramer.Level]) {
        for l in levels {
            peak = max(peak, l.peak)
            out.notify(Method.captureLevel, LevelParams(job: job, seconds: l.seconds, rms: l.rms, peak: l.peak))
        }
        for f in fs {
            if firstFrameMs == nil { firstFrameMs = ((monotonicMs() - t0) * 10).rounded() / 10 }
            frames += 1
            out.notify(Method.capturePCM, PCMParams(job: job, seq: f.seq, offset: f.offset, data: f.pcm))
        }
    }

    private func markEnded() -> Bool {
        lock.withLock {
            if ended { return false }
            ended = true
            return true
        }
    }

    private func teardown() {
        if system && file == nil {
            stopSource()
        } else {
            engineLock.withLock {
                watcher?.cancel()
                watcher = nil
                if let o = configObserver {
                    NotificationCenter.default.removeObserver(o)
                    configObserver = nil
                }
                stopEngine()
            }
        }
        onEnd(self)
    }

    /// Ends from the queue's own work (watchdog, device watcher, maxSeconds):
    /// finish() waits on the queue, so it runs off it.
    private func endAsync(reason: String) {
        DispatchQueue.global(qos: .userInitiated).async { _ = self.finish(reason: reason) }
    }

    /// Ends because no audio came: an error when none came at all, else
    /// the recording so far (noCallback).
    private func endAsync(noAudio message: String) {
        DispatchQueue.global(qos: .userInitiated).async {
            if self.lock.withLock({ self.startedSent }) {
                _ = self.finish(reason: CaptureReason.noCallback)
            } else if self.markEnded() {
                self.teardown()
                self.out.fail(self.job, RPCError(Code.deviceUnavailable, message, data: .object(["device": .string(self.lock.withLock { self.deviceUID })])))
            }
        }
    }

    /// Stops and answers the job: the frames already converted (and the
    /// partial last one) are sent first. False when it had ended.
    func finish(reason: String) -> Bool {
        guard markEnded() else { return false }
        let stoppedAt = monotonicMs()
        let parkable = detachParkableHandle(reason: reason)
        if parkable == nil {
            stopSource()
        }
        // Buffers already queued still convert: queue.sync runs after them.
        let result: CaptureResult = queue.sync {
            if let clock = systemClock {
                padSystemSilence(clock.silenceWhileIdle(at: stoppedAt, written: framer.samplesSeen, stopping: true))
            }
            if let last = framer.flush() {
                emit([last], [])
            }
            return CaptureResult(device: lock.withLock { deviceUID }, reason: reason, frames: frames, samples: framer.samplesSeen,
                                 seconds: Double(framer.samplesSeen) / Double(rate), restarts: lock.withLock { restarts }, peak: peak,
                                 firstFrameMs: firstFrameMs, cpuSeconds: ((cpuSeconds() - cpu0) * 1000).rounded() / 1000)
        }
        if let parkable {
            warmPool?.park(parkable, keepAliveSeconds: params.keepAliveSeconds ?? 0)
        }
        teardown()
        out.result(job, result)
        return true
    }

    /// Discards the recording and answers the job cancelled.
    func cancel() -> Bool {
        guard markEnded() else { return false }
        teardown()
        out.fail(job, RPCError(Code.cancelled, "The recording was cancelled"))
        return true
    }
}
