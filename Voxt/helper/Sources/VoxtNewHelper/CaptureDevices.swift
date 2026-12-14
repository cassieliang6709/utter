import VoxtNewHelperKit
import CoreAudio
import Foundation

// The Mac's audio inputs, from Core Audio: capture.devices lists them
// (the default first, with the transport kind), findDevice finds one by
// its UID for capture.start, isAlive tells a connected one from a gone
// one. cpuSeconds is a recording's CPU use, for its log line.

// MARK: Devices (Core Audio)

func property<T>(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector,
                         scope: AudioObjectPropertyScope = kAudioObjectPropertyScopeGlobal, _ value: inout T) -> Bool {
    var address = AudioObjectPropertyAddress(mSelector: selector, mScope: scope, mElement: kAudioObjectPropertyElementMain)
    var size = UInt32(MemoryLayout<T>.size)
    return withUnsafeMutablePointer(to: &value) { AudioObjectGetPropertyData(object, &address, 0, nil, &size, $0) } == noErr
}

func stringProperty(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector) -> String? {
    var address = AudioObjectPropertyAddress(mSelector: selector, mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
    var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
    let value = UnsafeMutablePointer<Unmanaged<CFString>?>.allocate(capacity: 1)
    defer { value.deallocate() }
    value.initialize(to: nil)
    guard AudioObjectGetPropertyData(object, &address, 0, nil, &size, value) == noErr, let s = value.pointee?.takeRetainedValue() else { return nil }
    return s as String
}

/// How long sound takes between a device's time stamps and the air, in ms:
/// device latency + safety offset + first stream's latency, plus the IO
/// buffer for an output (written a buffer ahead). 0 when unknown or past
/// maxIOLatencyMs. It queries Core Audio: call it outside the locks the IO
/// thread takes.
func ioLatencyMs(_ device: AudioObjectID, input: Bool) -> Double {
    let scope = input ? kAudioDevicePropertyScopeInput : kAudioDevicePropertyScopeOutput
    var rate = 0.0
    guard property(device, kAudioDevicePropertyNominalSampleRate, &rate), rate > 0 else { return 0 }
    var latency: UInt32 = 0, safety: UInt32 = 0, buffer: UInt32 = 0, streamLatency: UInt32 = 0
    _ = property(device, kAudioDevicePropertyLatency, scope: scope, &latency)
    _ = property(device, kAudioDevicePropertySafetyOffset, scope: scope, &safety)
    if !input { _ = property(device, kAudioDevicePropertyBufferFrameSize, &buffer) }
    if let stream = objectList(device, kAudioDevicePropertyStreams, scope: scope).first {
        _ = property(stream, kAudioStreamPropertyLatency, &streamLatency)
    }
    let ms = (Double(latency) + Double(safety) + Double(buffer) + Double(streamLatency)) * 1000 / rate
    return ms <= maxIOLatencyMs ? ms : 0
}

/// Past this a reported latency is a driver's mistake (AirPlay's is about 2 s).
private let maxIOLatencyMs = 5000.0

func objectList(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector, scope: AudioObjectPropertyScope) -> [AudioObjectID] {
    var address = AudioObjectPropertyAddress(mSelector: selector, mScope: scope, mElement: kAudioObjectPropertyElementMain)
    var size: UInt32 = 0
    guard AudioObjectGetPropertyDataSize(object, &address, 0, nil, &size) == noErr else { return [] }
    var ids = [AudioObjectID](repeating: 0, count: Int(size) / MemoryLayout<AudioObjectID>.size)
    guard !ids.isEmpty, AudioObjectGetPropertyData(object, &address, 0, nil, &size, &ids) == noErr else { return [] }
    return Array(ids.prefix(Int(size) / MemoryLayout<AudioObjectID>.size))
}

private func inputChannelCount(_ device: AudioObjectID) -> Int {
    var address = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyStreamConfiguration,
                                             mScope: kAudioDevicePropertyScopeInput, mElement: kAudioObjectPropertyElementMain)
    var size: UInt32 = 0
    guard AudioObjectGetPropertyDataSize(device, &address, 0, nil, &size) == noErr, size > 0 else { return 0 }
    let raw = UnsafeMutableRawPointer.allocate(byteCount: Int(size), alignment: MemoryLayout<AudioBufferList>.alignment)
    defer { raw.deallocate() }
    guard AudioObjectGetPropertyData(device, &address, 0, nil, &size, raw) == noErr else { return 0 }
    let list = UnsafeMutableAudioBufferListPointer(raw.assumingMemoryBound(to: AudioBufferList.self))
    return list.reduce(0) { $0 + Int($1.mNumberChannels) }
}

private func transportName(_ t: UInt32) -> String? {
    switch t {
    case kAudioDeviceTransportTypeBuiltIn: "builtin"
    case kAudioDeviceTransportTypeUSB: "usb"
    case kAudioDeviceTransportTypeBluetooth, kAudioDeviceTransportTypeBluetoothLE: "bluetooth"
    case kAudioDeviceTransportTypeAggregate, kAudioDeviceTransportTypeAutoAggregate: "aggregate"
    case kAudioDeviceTransportTypeVirtual: "virtual"
    case kAudioDeviceTransportTypeContinuityCaptureWired, kAudioDeviceTransportTypeContinuityCaptureWireless: "continuity"
    default: nil
    }
}

private func rawDeviceIDs() -> [AudioObjectID] {
    var address = AudioObjectPropertyAddress(mSelector: kAudioHardwarePropertyDevices,
                                             mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
    var size: UInt32 = 0
    var ids: [AudioObjectID] = []
    if AudioObjectGetPropertyDataSize(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size) == noErr, size > 0 {
        ids = [AudioObjectID](repeating: 0, count: Int(size) / MemoryLayout<AudioObjectID>.size)
        AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size, &ids)
    }
    return ids
}

/// Fast lookup of the system default input device without enumerating other CoreAudio devices.
func defaultInputDeviceID() -> AudioObjectID {
    var def = AudioObjectID(0)
    guard property(AudioObjectID(kAudioObjectSystemObject), kAudioHardwarePropertyDefaultInputDevice, &def),
          def != 0, def != kAudioObjectUnknown, inputChannelCount(def) > 0 else {
        return 0
    }
    return def
}

func deviceTransport(_ id: AudioObjectID) -> String? {
    var transport = UInt32(0)
    guard property(id, kAudioDevicePropertyTransportType, &transport) else { return nil }
    return transportName(transport)
}

func deviceDescriptor(_ id: AudioObjectID) -> InputDeviceDescriptor? {
    guard id != 0, id != kAudioObjectUnknown else { return nil }
    let uid = stringProperty(id, kAudioDevicePropertyDeviceUID) ?? ""
    return InputDeviceDescriptor(id: id, uid: uid, name: deviceName(id), transport: deviceTransport(id))
}

/// Fast direct CoreAudio UID translation that skips full device enumeration
/// (avoids probing Continuity iPhone mics and virtual audio drivers).
func translateUIDToDevice(_ uid: String) -> AudioObjectID? {
    var cfUID: CFString = uid as CFString
    var deviceID = AudioObjectID(kAudioObjectUnknown)
    var address = AudioObjectPropertyAddress(
        mSelector: kAudioHardwarePropertyTranslateUIDToDevice,
        mScope: kAudioObjectPropertyScopeGlobal,
        mElement: kAudioObjectPropertyElementMain
    )
    var size = UInt32(MemoryLayout<AudioObjectID>.size)
    let status = withUnsafePointer(to: &cfUID) { uidPtr in
        AudioObjectGetPropertyData(
            AudioObjectID(kAudioObjectSystemObject),
            &address,
            UInt32(MemoryLayout<CFString>.size),
            uidPtr,
            &size,
            &deviceID
        )
    }
    guard status == noErr, deviceID != 0, deviceID != kAudioObjectUnknown, inputChannelCount(deviceID) > 0 else {
        return nil
    }
    return deviceID
}

/// Finds the Mac's built-in microphone without probing Bluetooth, Continuity,
/// or virtual audio stream configurations.
func findBuiltInInputDevice() -> AudioObjectID? {
    if let fast = translateUIDToDevice("BuiltInMicrophoneDevice"),
       deviceTransport(fast) == "builtin", isAlive(fast) {
        return fast
    }
    for id in rawDeviceIDs() {
        var transport = UInt32(0)
        guard property(id, kAudioDevicePropertyTransportType, &transport),
              transport == kAudioDeviceTransportTypeBuiltIn else { continue }
        if inputChannelCount(id) > 0 && isAlive(id) {
            return id
        }
    }
    return nil
}

/// Resolves the default capture input on the hot path without full enumeration.
func resolveDefaultCaptureDevice(preferBuiltInOverBluetooth: Bool) -> (device: InputDeviceDescriptor, avoidedBluetooth: Bool, defaultName: String)? {
    let defID = defaultInputDeviceID()
    guard defID != 0, let defDesc = deviceDescriptor(defID) else { return nil }
    let builtInDesc: InputDeviceDescriptor?
    if preferBuiltInOverBluetooth && defDesc.transport == "bluetooth" {
        builtInDesc = findBuiltInInputDevice().flatMap(deviceDescriptor)
    } else {
        builtInDesc = nil
    }
    guard let chosen = resolveDefaultInput(
        defaultDevice: defDesc,
        builtInDevice: builtInDesc,
        preferBuiltInOverBluetooth: preferBuiltInOverBluetooth
    ) else { return nil }
    return (chosen.device, chosen.avoidedBluetooth, defDesc.name)
}

func inputDeviceIDs() -> (all: [AudioObjectID], defaultID: AudioObjectID) {
    let ids = rawDeviceIDs()
    var def = AudioObjectID(0)
    _ = property(AudioObjectID(kAudioObjectSystemObject), kAudioHardwarePropertyDefaultInputDevice, &def)
    return (ids.filter { inputChannelCount($0) > 0 }, def)
}

/// The audio inputs, the default one first.
func captureDevices() -> [CaptureDevice] {
    let (ids, def) = inputDeviceIDs()
    var out: [CaptureDevice] = []
    for id in ids {
        guard let uid = stringProperty(id, kAudioDevicePropertyDeviceUID) else { continue }
        var rate = Float64(0)
        _ = property(id, kAudioDevicePropertyNominalSampleRate, &rate)
        var transport = UInt32(0)
        _ = property(id, kAudioDevicePropertyTransportType, &transport)
        out.append(CaptureDevice(id: uid, name: stringProperty(id, kAudioObjectPropertyName) ?? uid,
                                 channels: inputChannelCount(id), sampleRate: Int(rate), default: id == def,
                                 transport: transportName(transport)))
    }
    return out.sorted { $0.default && !$1.default }
}

func findDevice(uid: String) -> AudioObjectID? {
    if let fast = translateUIDToDevice(uid) {
        return fast
    }
    for id in rawDeviceIDs() {
        if stringProperty(id, kAudioDevicePropertyDeviceUID) == uid && inputChannelCount(id) > 0 {
            return id
        }
    }
    return nil
}

func deviceName(_ id: AudioObjectID) -> String {
    stringProperty(id, kAudioObjectPropertyName) ?? stringProperty(id, kAudioDevicePropertyDeviceUID) ?? "input \(id)"
}

func isAlive(_ id: AudioObjectID) -> Bool {
    var alive = UInt32(0)
    return property(id, kAudioDevicePropertyDeviceIsAlive, &alive) && alive != 0
}

/// CPU time of the process, in seconds.
func cpuSeconds() -> Double {
    var u = rusage()
    getrusage(RUSAGE_SELF, &u)
    func s(_ tv: timeval) -> Double { Double(tv.tv_sec) + Double(tv.tv_usec) / 1e6 }
    return s(u.ru_utime) + s(u.ru_stime)
}
