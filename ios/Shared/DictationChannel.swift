import Foundation

/// How the keyboard and the app talk. The keyboard cannot record (iOS gives
/// keyboard extensions no microphone) nor hold the models (its memory limit),
/// so the app records and transcribes while it runs in the background, and
/// the keyboard sends it Start and Stop as Darwin notifications. The app
/// writes its state and the finished text into the App Group's container.
enum DictationChannel {
  static let appGroup = "group.dev.cassie.utter.ios"
  static let openURL = URL(string: "utter://dictate")!

  /// Keyboard → app.
  static let start = "dev.cassie.utter.ios.start"
  static let stop = "dev.cassie.utter.ios.stop"
  /// App → keyboard: the state file changed.
  static let changed = "dev.cassie.utter.ios.changed"

  /// A heartbeat older than this means iOS suspended the app or the session ended.
  static let heartbeatTimeout: TimeInterval = 3

  enum Phase: String, Codable { case idle, recording, transcribing, done, failed }

  struct State: Codable {
    var phase: Phase
    var heartbeat: Date
    /// Increases with every finished dictation, so the keyboard inserts each once.
    var sequence: Int
    var text: String
    var error: String?
  }

  static var stateURL: URL? {
    FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroup)?
      .appendingPathComponent("dictation-state.json")
  }

  static func read() -> State? {
    guard let url = stateURL, let data = try? Data(contentsOf: url) else { return nil }
    return try? JSONDecoder().decode(State.self, from: data)
  }

  static func write(_ state: State) {
    guard let url = stateURL, let data = try? JSONEncoder().encode(state) else { return }
    try? data.write(to: url, options: .atomic)
    post(changed)
  }

  /// Written by the keyboard once it runs with Full Access (without it the
  /// App Group is out of reach), so the app knows setup is done.
  static func markKeyboardReady() {
    UserDefaults(suiteName: appGroup)?.set(true, forKey: "keyboardReady")
  }

  static var isKeyboardReady: Bool {
    UserDefaults(suiteName: appGroup)?.bool(forKey: "keyboardReady") ?? false
  }

  static func isAppListening(_ state: State?) -> Bool {
    guard let state else { return false }
    return Date().timeIntervalSince(state.heartbeat) < heartbeatTimeout
  }

  static func post(_ name: String) {
    CFNotificationCenterPostNotification(
      CFNotificationCenterGetDarwinNotifyCenter(), CFNotificationName(name as CFString), nil, nil,
      true)
  }

  /// Calls handler on the main queue for each notification name; keep the
  /// returned observer alive for as long as it should.
  static func observe(_ name: String, _ handler: @escaping () -> Void) -> DarwinObserver {
    DarwinObserver(name: name, handler: handler)
  }
}

final class DarwinObserver {
  private let handler: () -> Void
  private let name: String

  init(name: String, handler: @escaping () -> Void) {
    self.name = name
    self.handler = handler
    let center = CFNotificationCenterGetDarwinNotifyCenter()
    CFNotificationCenterAddObserver(
      center, Unmanaged.passUnretained(self).toOpaque(),
      { _, observer, _, _, _ in
        guard let observer else { return }
        let me = Unmanaged<DarwinObserver>.fromOpaque(observer).takeUnretainedValue()
        DispatchQueue.main.async { me.handler() }
      }, name as CFString, nil, .deliverImmediately)
  }

  deinit {
    CFNotificationCenterRemoveObserver(
      CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(),
      CFNotificationName(name as CFString), nil)
  }
}
