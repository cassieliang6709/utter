import AppKit
@preconcurrency import AVFoundation
import CoreAudio
import Foundation
import VoxtNewHelperKit

/// Owns a running AVAudioEngine + MonoResampler and routes tap buffers to
/// either an active CaptureRun or the WarmCapturePool ring buffer without
/// stopping or restarting the engine between consecutive recordings.
final class WarmEngineHandle: @unchecked Sendable {
    let engine: AVAudioEngine
    let deviceID: AudioObjectID
    let deviceUID: String
    let deviceName: String
    let transport: String?
    let inputFormat: AVAudioFormat
    let resampler: MonoResampler
    let rate: Int

    private let sinkLock = NSLock()
    private var sink: ((AVAudioPCMBuffer, Double) -> Void)?
    private var tornDown = false

    init(
        engine: AVAudioEngine,
        deviceID: AudioObjectID,
        deviceUID: String,
        deviceName: String,
        transport: String?,
        inputFormat: AVAudioFormat,
        resampler: MonoResampler,
        rate: Int
    ) {
        self.engine = engine
        self.deviceID = deviceID
        self.deviceUID = deviceUID
        self.deviceName = deviceName
        self.transport = transport
        self.inputFormat = inputFormat
        self.resampler = resampler
        self.rate = rate
    }

    func setSink(_ next: ((AVAudioPCMBuffer, Double) -> Void)?) {
        sinkLock.withLock {
            sink = tornDown ? nil : next
        }
    }

    func deliver(_ rawBuffer: AVAudioPCMBuffer) {
        let currentSink: ((AVAudioPCMBuffer, Double) -> Void)? = sinkLock.withLock {
            tornDown ? nil : sink
        }
        guard let currentSink, let copy = MonoResampler.downmix(rawBuffer, into: resampler.mono) else { return }
        currentSink(copy, monotonicMs())
    }

    /// Permanently removes the input tap, stops, and resets the engine so macOS
    /// extinguishes the microphone indicator immediately.
    func teardown() {
        let shouldTearDown: Bool = sinkLock.withLock {
            if tornDown { return false }
            tornDown = true
            sink = nil
            return true
        }
        guard shouldTearDown else { return }
        engine.inputNode.removeTap(onBus: 0)
        engine.stop()
        engine.reset()
    }
}

/// Manages a single warm-idle built-in or USB microphone engine for up to
/// `keepAliveSeconds` (default 20 s) after capture.stop, maintaining a pure
/// in-RAM 600 ms pre-roll ring buffer and tearing down strictly on timeout,
/// sleep, config change, Bluetooth switch, setting toggle, or helper exit.
final class WarmCapturePool: @unchecked Sendable {
    private let queue = DispatchQueue(label: "voxtnew.capture.warm", qos: .userInteractive)
    private var state = WarmIdleState<WarmEngineHandle>()
    private var idleTimer: DispatchSourceTimer?
    private var configObserver: NSObjectProtocol?
    private var sleepObserver: NSObjectProtocol?
    private var warmGeneration: UInt64 = 0

    init() {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.sleepObserver = NSWorkspace.shared.notificationCenter.addObserver(
                forName: NSWorkspace.willSleepNotification,
                object: nil,
                queue: nil
            ) { [weak self] _ in
                self?.release(reason: "system sleep")
            }
        }
    }

    deinit {
        if let sleepObserver {
            NSWorkspace.shared.notificationCenter.removeObserver(sleepObserver)
        }
    }

    func park(_ handle: WarmEngineHandle, keepAliveSeconds: Double) {
        queue.sync {
            clearWatchersLocked()
            let eligible = keepAliveSeconds > 0
                && isKeepAliveEligibleTransport(handle.transport)
                && handle.engine.isRunning
                && isAlive(handle.deviceID)
            guard eligible else {
                let (_, evicted) = state.park(
                    engine: handle,
                    deviceID: handle.deviceID,
                    deviceUID: handle.deviceUID,
                    rate: handle.rate,
                    transport: handle.transport,
                    keepAliveSeconds: 0
                )
                evicted?.teardown()
                handle.teardown()
                return
            }
            warmGeneration &+= 1
            let gen = warmGeneration
            let (accepted, evicted) = state.park(
                engine: handle,
                deviceID: handle.deviceID,
                deviceUID: handle.deviceUID,
                rate: handle.rate,
                transport: handle.transport,
                keepAliveSeconds: keepAliveSeconds,
                preRollMs: defaultWarmPreRollMs
            )
            evicted?.teardown()
            guard accepted else {
                handle.teardown()
                return
            }
            handle.setSink { [weak self] monoBuffer, _ in
                self?.queue.async { [weak self] in
                    self?.appendWarmLocked(monoBuffer, handle: handle, generation: gen)
                }
            }
            let timer = DispatchSource.makeTimerSource(queue: queue)
            timer.schedule(deadline: .now() + keepAliveSeconds)
            timer.setEventHandler { [weak self] in
                self?.releaseLocked(reason: "idle timeout (\(Int(keepAliveSeconds))s)")
            }
            idleTimer = timer
            timer.resume()

            configObserver = NotificationCenter.default.addObserver(
                forName: .AVAudioEngineConfigurationChange,
                object: handle.engine,
                queue: nil
            ) { [weak self] _ in
                self?.queue.async { [weak self] in
                    self?.releaseLocked(reason: "configuration change")
                }
            }
            log("capture: warm keep-alive parked on \(handle.deviceName) (\(handle.transport ?? "unknown")) for \(Int(keepAliveSeconds))s")
        }
    }

    /// Claims the parked engine if it matches `expectedDeviceID` and `rate`,
    /// atomically redirecting future tap buffers to `onBuffer` and returning
    /// the chronological pre-roll samples. Any mismatched or unhealthy warm
    /// engine is torn down immediately before returning nil.
    func claim(
        expectedDeviceID: AudioObjectID,
        rate: Int,
        onBuffer: @escaping (AVAudioPCMBuffer, Double) -> Void
    ) -> (handle: WarmEngineHandle, preRoll: [Float])? {
        queue.sync {
            guard state.isWarm else { return nil }
            guard expectedDeviceID != 0,
                  let claimed = state.claim(expectedDeviceID: expectedDeviceID, rate: rate) else {
                releaseLocked(reason: "target device or rate changed")
                return nil
            }
            clearWatchersLocked()
            warmGeneration &+= 1
            let handle = claimed.engine
            guard handle.engine.isRunning, isAlive(handle.deviceID) else {
                handle.teardown()
                log("capture: discarded stale warm engine on \(handle.deviceName)")
                return nil
            }
            handle.setSink(onBuffer)
            return (handle, claimed.preRoll)
        }
    }

    func release(reason: String) {
        queue.sync {
            releaseLocked(reason: reason)
        }
    }

    private func appendWarmLocked(_ monoBuffer: AVAudioPCMBuffer, handle: WarmEngineHandle, generation: UInt64) {
        guard generation == warmGeneration, state.isWarm else { return }
        guard let converted = handle.resampler.convert(monoBuffer),
              let samples = converted.floatChannelData?[0],
              converted.frameLength > 0 else { return }
        state.push(UnsafeBufferPointer(start: samples, count: Int(converted.frameLength)))
    }

    private func clearWatchersLocked() {
        idleTimer?.cancel()
        idleTimer = nil
        if let observer = configObserver {
            NotificationCenter.default.removeObserver(observer)
            configObserver = nil
        }
    }

    private func releaseLocked(reason: String) {
        clearWatchersLocked()
        warmGeneration &+= 1
        guard let handle = state.release() else { return }
        handle.teardown()
        log("capture: warm keep-alive released (\(reason)) on \(handle.deviceName)")
    }
}
