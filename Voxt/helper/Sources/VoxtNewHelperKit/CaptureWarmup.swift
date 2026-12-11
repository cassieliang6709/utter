import Foundation

/// Default warm-idle pre-roll window (600 ms in RAM, <64 KB at 16 kHz mono).
public let defaultWarmPreRollMs = 600

/// Pure circular buffer of mono Float32 samples kept in RAM during warm-idle
/// keep-alive so the next recording receives leading audio immediately.
public struct PreRollRingBuffer: Sendable {
    public let capacity: Int
    private var storage: [Float]
    private var writeIndex = 0
    public private(set) var count = 0

    public init(capacitySamples: Int) {
        let cap = max(0, capacitySamples)
        capacity = cap
        storage = cap > 0 ? [Float](repeating: 0, count: cap) : []
    }

    public init(sampleRate: Int, preRollMs: Int = defaultWarmPreRollMs) {
        let cap = max(0, sampleRate) * max(0, preRollMs) / 1000
        self.init(capacitySamples: cap)
    }

    public mutating func append(_ samples: UnsafeBufferPointer<Float>) {
        guard capacity > 0, !samples.isEmpty else { return }
        if samples.count >= capacity {
            let start = samples.count - capacity
            for i in 0 ..< capacity {
                storage[i] = samples[start + i]
            }
            writeIndex = 0
            count = capacity
            return
        }
        for sample in samples {
            storage[writeIndex] = sample
            writeIndex += 1
            if writeIndex == capacity {
                writeIndex = 0
            }
        }
        count = min(capacity, count + samples.count)
    }

    public mutating func append(_ samples: [Float]) {
        samples.withUnsafeBufferPointer { append($0) }
    }

    /// Empties the ring buffer immediately (called on warm-idle entry and teardown
    /// to prevent cross-sentence audio bleed).
    public mutating func clear() {
        writeIndex = 0
        count = 0
    }

    /// Returns buffered samples in chronological order (oldest to newest) and
    /// clears the buffer.
    public mutating func drain() -> [Float] {
        guard count > 0 else { return [] }
        var out = [Float]()
        out.reserveCapacity(count)
        let start = (writeIndex - count + capacity) % capacity
        let firstPart = min(count, capacity - start)
        out.append(contentsOf: storage[start ..< (start + firstPart)])
        let remaining = count - firstPart
        if remaining > 0 {
            out.append(contentsOf: storage[0 ..< remaining])
        }
        clear()
        return out
    }
}

/// Minimal device descriptor used by the pure input-selection policy.
public struct InputDeviceDescriptor: Equatable, Sendable {
    public var id: UInt32
    public var uid: String
    public var name: String
    public var transport: String?

    public init(id: UInt32, uid: String, name: String, transport: String?) {
        self.id = id
        self.uid = uid
        self.name = name
        self.transport = transport
    }
}

/// Resolves the input device when the user has not pinned a specific device list.
/// When `preferBuiltInOverBluetooth` is true and the system default is Bluetooth,
/// switches to the Mac's built-in microphone when one is available, avoiding
/// A2DP→HFP latency and preserving headphone audio quality.
public func resolveDefaultInput(
    defaultDevice: InputDeviceDescriptor?,
    builtInDevice: InputDeviceDescriptor?,
    preferBuiltInOverBluetooth: Bool
) -> (device: InputDeviceDescriptor, avoidedBluetooth: Bool)? {
    guard let defaultDevice else { return nil }
    if preferBuiltInOverBluetooth,
       defaultDevice.transport == "bluetooth",
       let builtInDevice,
       builtInDevice.id != defaultDevice.id {
        return (builtInDevice, true)
    }
    return (defaultDevice, false)
}

/// Keep-alive is permitted only for built-in and USB wired microphones; Bluetooth
/// inputs are strictly excluded so HFP is never held open between recordings.
public func isKeepAliveEligibleTransport(_ transport: String?) -> Bool {
    transport == "builtin" || transport == "usb"
}

/// Pure warm-idle state machine parameterized over an engine handle type so
/// lifecycle invariants (anti-bleed clear, Bluetooth rejection, claim/release)
/// are deterministically unit-tested without CoreAudio hardware.
public struct WarmIdleState<Engine> {
    public struct Entry {
        public let engine: Engine
        public let deviceID: UInt32
        public let deviceUID: String
        public let rate: Int
        public let transport: String?
        public var ring: PreRollRingBuffer
    }

    private var current: Entry?

    public init() {}

    public var isWarm: Bool { current != nil }
    public var warmDeviceID: UInt32? { current?.deviceID }
    public var bufferedSamples: Int { current?.ring.count ?? 0 }

    /// Attempts to park `engine` for warm keep-alive. Any previously parked engine
    /// is returned in `evicted` so the caller tears it down. If the device or
    /// duration is ineligible, `accepted` is false and the caller must tear down
    /// `engine` immediately.
    public mutating func park(
        engine: Engine,
        deviceID: UInt32,
        deviceUID: String,
        rate: Int,
        transport: String?,
        keepAliveSeconds: Double,
        preRollMs: Int = defaultWarmPreRollMs
    ) -> (accepted: Bool, evicted: Engine?) {
        let evicted = current?.engine
        current = nil
        guard keepAliveSeconds > 0, isKeepAliveEligibleTransport(transport) else {
            return (false, evicted)
        }
        let ring = PreRollRingBuffer(sampleRate: rate, preRollMs: preRollMs)
        current = Entry(engine: engine, deviceID: deviceID, deviceUID: deviceUID, rate: rate, transport: transport, ring: ring)
        return (true, evicted)
    }

    public mutating func push(_ samples: UnsafeBufferPointer<Float>) {
        current?.ring.append(samples)
    }

    public mutating func push(_ samples: [Float]) {
        current?.ring.append(samples)
    }

    /// Claims the parked engine if it matches `expectedDeviceID` and `rate`,
    /// returning the drained pre-roll samples. On mismatch, returns nil and leaves
    /// the parked entry untouched so the caller can release it separately.
    public mutating func claim(expectedDeviceID: UInt32, rate: Int) -> (engine: Engine, preRoll: [Float])? {
        guard var entry = current, entry.deviceID == expectedDeviceID, entry.rate == rate else {
            return nil
        }
        let preRoll = entry.ring.drain()
        current = nil
        return (entry.engine, preRoll)
    }

    /// Releases any parked engine and clears its pre-roll buffer.
    public mutating func release() -> Engine? {
        guard var entry = current else { return nil }
        entry.ring.clear()
        current = nil
        return entry.engine
    }
}
