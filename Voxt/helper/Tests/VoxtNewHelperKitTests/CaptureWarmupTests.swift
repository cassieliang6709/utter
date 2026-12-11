import Foundation
import VoxtNewHelperKit
import XCTest

final class CaptureWarmupTests: XCTestCase {
    func testPreRollRingBufferCapsWrapAroundAndClears() {
        var ring = PreRollRingBuffer(capacitySamples: 4)
        ring.append([1, 2])
        XCTAssertEqual(ring.count, 2)
        ring.append([3, 4, 5])
        XCTAssertEqual(ring.count, 4)
        // Oldest sample (1) overwritten; chronological order is [2, 3, 4, 5].
        XCTAssertEqual(ring.drain(), [2, 3, 4, 5])
        XCTAssertEqual(ring.count, 0)
        XCTAssertEqual(ring.drain(), [])

        // Appending more than capacity keeps only the newest `capacity` samples.
        ring.append([10, 20, 30, 40, 50, 60])
        XCTAssertEqual(ring.count, 4)
        ring.clear()
        XCTAssertEqual(ring.count, 0)
        XCTAssertEqual(ring.drain(), [])
    }

    func testResolveDefaultInputAvoidsBluetoothWhenBuiltInAvailable() {
        let bt = InputDeviceDescriptor(id: 10, uid: "AirPodsPro:input", name: "AirPods Pro", transport: "bluetooth")
        let builtIn = InputDeviceDescriptor(id: 20, uid: "BuiltInMicrophoneDevice", name: "MacBook Pro Microphone", transport: "builtin")
        let usb = InputDeviceDescriptor(id: 30, uid: "USBMic:1", name: "USB Mic", transport: "usb")

        let avoided = resolveDefaultInput(defaultDevice: bt, builtInDevice: builtIn, preferBuiltInOverBluetooth: true)
        XCTAssertEqual(avoided?.device, builtIn)
        XCTAssertEqual(avoided?.avoidedBluetooth, true)

        // Setting disabled: respect Bluetooth default.
        let keptBT = resolveDefaultInput(defaultDevice: bt, builtInDevice: builtIn, preferBuiltInOverBluetooth: false)
        XCTAssertEqual(keptBT?.device, bt)
        XCTAssertEqual(keptBT?.avoidedBluetooth, false)

        // Mac Studio / Mac mini with no built-in mic: fall back smoothly to default.
        let noBuiltIn = resolveDefaultInput(defaultDevice: bt, builtInDevice: nil, preferBuiltInOverBluetooth: true)
        XCTAssertEqual(noBuiltIn?.device, bt)
        XCTAssertEqual(noBuiltIn?.avoidedBluetooth, false)

        // Non-Bluetooth default (USB): keep USB without switching.
        let keptUSB = resolveDefaultInput(defaultDevice: usb, builtInDevice: builtIn, preferBuiltInOverBluetooth: true)
        XCTAssertEqual(keptUSB?.device, usb)
        XCTAssertEqual(keptUSB?.avoidedBluetooth, false)

        // No default device at all.
        XCTAssertNil(resolveDefaultInput(defaultDevice: nil, builtInDevice: builtIn, preferBuiltInOverBluetooth: true))
    }

    func testWarmIdleRejectsBluetoothAndPreventsCrossSentenceBleed() {
        var warm = WarmIdleState<String>()

        // Bluetooth, continuity, virtual, aggregate, nil, and 0s duration are strictly rejected.
        for transport in ["bluetooth", "continuity", "virtual", "aggregate", nil] {
            let res = warm.park(engine: "eng-bt", deviceID: 1, deviceUID: "bt", rate: 16000, transport: transport, keepAliveSeconds: 20)
            XCTAssertFalse(res.accepted, "transport \(String(describing: transport)) must not enter warm keep-alive")
            XCTAssertFalse(warm.isWarm)
        }
        let disabled = warm.park(engine: "eng-off", deviceID: 2, deviceUID: "bi", rate: 16000, transport: "builtin", keepAliveSeconds: 0)
        XCTAssertFalse(disabled.accepted)

        // Built-in mic enters warm-idle with an empty buffer (zero audio carried from sentence 1).
        let parked1 = warm.park(engine: "eng-1", deviceID: 20, deviceUID: "BuiltInMicrophoneDevice", rate: 16000, transport: "builtin", keepAliveSeconds: 20, preRollMs: 600)
        XCTAssertTrue(parked1.accepted)
        XCTAssertNil(parked1.evicted)
        XCTAssertEqual(warm.bufferedSamples, 0)

        // Audio arriving during warm-idle fills the 600 ms ring buffer (9600 samples at 16 kHz).
        warm.push([0.1, 0.2, 0.3])
        XCTAssertEqual(warm.bufferedSamples, 3)

        // Mismatched device or sample rate does not claim the parked engine.
        XCTAssertNil(warm.claim(expectedDeviceID: 99, rate: 16000))
        XCTAssertNil(warm.claim(expectedDeviceID: 20, rate: 24000))
        XCTAssertTrue(warm.isWarm)

        // Matching claim returns engine + pre-roll and clears warm state.
        let claimed = warm.claim(expectedDeviceID: 20, rate: 16000)
        XCTAssertEqual(claimed?.engine, "eng-1")
        XCTAssertEqual(claimed?.preRoll, [0.1, 0.2, 0.3])
        XCTAssertFalse(warm.isWarm)

        // Parking again for sentence 2 starts clean (no audio from sentence 1).
        let parked2 = warm.park(engine: "eng-2", deviceID: 30, deviceUID: "USBMic:1", rate: 16000, transport: "usb", keepAliveSeconds: 20)
        XCTAssertTrue(parked2.accepted)
        XCTAssertEqual(warm.bufferedSamples, 0)
        warm.push([0.5, 0.6])

        // Releasing (timeout / sleep / config change / toggle off) returns engine and clears state.
        XCTAssertEqual(warm.release(), "eng-2")
        XCTAssertFalse(warm.isWarm)
        XCTAssertEqual(warm.bufferedSamples, 0)
        XCTAssertNil(warm.release())
    }
}
