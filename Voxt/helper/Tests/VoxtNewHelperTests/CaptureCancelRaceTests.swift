import AVFoundation
import Foundation
@testable import VoxtNewHelper
import VoxtNewHelperKit
import XCTest

final class CaptureCancelRaceTests: XCTestCase {
    func testCancelBeforeStartPreventsEngineLaunch() async throws {
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        XCTAssertTrue(FileManager.default.createFile(atPath: url.path, contents: nil))
        defer { try? FileManager.default.removeItem(at: url) }
        let handle = try FileHandle(forUpdating: url)
        defer { try? handle.close() }

        // A bogus file path guarantees start() would throw deviceUnavailable if it tried to open audio.
        let manager = CaptureManager(
            out: Writer(handle: handle),
            environment: [CaptureFileConfig.fileVariable: "/nonexistent/must-not-open.wav"]
        )
        manager.registerStart(job: "early-cancel-1")
        XCTAssertTrue(manager.cancel(job: "early-cancel-1"))

        do {
            try await manager.start(job: "early-cancel-1", CaptureParams(), clock: RequestClock())
            XCTFail("expected start to throw Code.cancelled")
        } catch let error as RPCError {
            XCTAssertEqual(error.code, Code.cancelled)
        }
        // Cancelling again after it has been consumed reports false.
        XCTAssertFalse(manager.cancel(job: "early-cancel-1"))
    }

    func testCancelArrivingBeforeRegisterStartStillAbortsStart() async throws {
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        XCTAssertTrue(FileManager.default.createFile(atPath: url.path, contents: nil))
        defer { try? FileManager.default.removeItem(at: url) }
        let handle = try FileHandle(forUpdating: url)
        defer { try? handle.close() }

        let manager = CaptureManager(
            out: Writer(handle: handle),
            environment: [CaptureFileConfig.fileVariable: "/nonexistent/must-not-open.wav"]
        )
        XCTAssertFalse(manager.cancel(job: "out-of-order-2"))
        manager.registerStart(job: "out-of-order-2")

        do {
            try await manager.start(job: "out-of-order-2", CaptureParams(), clock: RequestClock())
            XCTFail("expected start to throw Code.cancelled")
        } catch let error as RPCError {
            XCTAssertEqual(error.code, Code.cancelled)
        }
    }

    func testConcurrentBeginAndCancelEndsCleanlyOnce() throws {
        let outURL = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        XCTAssertTrue(FileManager.default.createFile(atPath: outURL.path, contents: nil))
        defer { try? FileManager.default.removeItem(at: outURL) }
        let handle = try FileHandle(forUpdating: outURL)
        defer { try? handle.close() }

        let wavURL = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".wav")
        defer { try? FileManager.default.removeItem(at: wavURL) }
        try writeSilentWAV(to: wavURL, sampleRate: 16000, frames: 16000)

        let run = CaptureRun(
            out: Writer(handle: handle),
            job: "race-3",
            params: CaptureParams(sampleRate: 16000, frameMs: 100),
            system: false,
            file: CaptureFileConfig(path: wavURL.path, speed: 1),
            t0: monotonicMs(),
            onEnd: { _ in }
        )

        final class ErrorBox: @unchecked Sendable {
            private let lock = NSLock()
            private var value: Error?
            func set(_ err: Error) { lock.withLock { value = err } }
            func get() -> Error? { lock.withLock { value } }
        }

        let group = DispatchGroup()
        let startGate = DispatchSemaphore(value: 0)
        let beginErr = ErrorBox()
        var cancelled = false

        group.enter()
        DispatchQueue.global(qos: .userInitiated).async {
            startGate.signal()
            do {
                try run.begin()
            } catch {
                beginErr.set(error)
            }
            group.leave()
        }
        startGate.wait()
        cancelled = run.cancel()
        group.wait()

        XCTAssertTrue(cancelled)
        XCTAssertNil(beginErr.get())
        XCTAssertTrue(run.wasEnded)

        try handle.seek(toOffset: 0)
        let data = try XCTUnwrap(handle.readToEnd())
        var responses = 0
        var errorCode: String?
        for line in data.split(separator: 0x0A) {
            let message = try Incoming.decode(Data(line))
            if message.id == "race-3" {
                responses += 1
                errorCode = message.error?.code
            }
        }
        XCTAssertEqual(responses, 1)
        XCTAssertEqual(errorCode, Code.cancelled)
    }

    private func writeSilentWAV(to url: URL, sampleRate: Double, frames: AVAudioFrameCount) throws {
        let format = try XCTUnwrap(AVAudioFormat(standardFormatWithSampleRate: sampleRate, channels: 1))
        let buffer = try XCTUnwrap(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: frames))
        buffer.frameLength = frames
        let file = try AVAudioFile(forWriting: url, settings: format.settings)
        try file.write(from: buffer)
    }
}
