import UIKit

/// Utter's keyboard: a hold-to-talk key, space, delete, return and the globe.
/// It never records; the app does (see DictationChannel). With no app
/// session listening, the talk key opens the app to start one.
final class KeyboardViewController: UIInputViewController {
  private let talkKey = UIButton(type: .system)
  private let statusLabel = UILabel()
  private var observer: DarwinObserver?
  private var insertedSequence = DictationChannel.read()?.sequence ?? 0
  private var holding = false

  override func viewDidLoad() {
    super.viewDidLoad()
    talkKey.setTitle("Hold to talk", for: .normal)
    talkKey.titleLabel?.font = .preferredFont(forTextStyle: .headline)
    talkKey.backgroundColor = .systemBlue
    talkKey.tintColor = .white
    talkKey.layer.cornerRadius = 10
    talkKey.addTarget(self, action: #selector(talkDown), for: .touchDown)
    talkKey.addTarget(self, action: #selector(talkUp), for: [.touchUpInside, .touchUpOutside, .touchCancel])
    statusLabel.font = .preferredFont(forTextStyle: .caption1)
    statusLabel.textColor = .secondaryLabel
    statusLabel.textAlignment = .center

    let row = UIStackView(arrangedSubviews: [
      key("globe", #selector(handleInputModeList(from:with:))),
      key("space", #selector(space)),
      key("delete.left", #selector(deleteBackward)),
      key("return", #selector(newline)),
    ])
    row.distribution = .fillEqually
    row.spacing = 6
    let stack = UIStackView(arrangedSubviews: [statusLabel, talkKey, row])
    stack.axis = .vertical
    stack.spacing = 8
    stack.translatesAutoresizingMaskIntoConstraints = false
    view.addSubview(stack)
    NSLayoutConstraint.activate([
      stack.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 8),
      stack.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -8),
      stack.topAnchor.constraint(equalTo: view.topAnchor, constant: 8),
      stack.bottomAnchor.constraint(equalTo: view.bottomAnchor, constant: -8),
      talkKey.heightAnchor.constraint(equalToConstant: 96),
      row.heightAnchor.constraint(equalToConstant: 44),
    ])
    observer = DictationChannel.observe(DictationChannel.changed) { [weak self] in self?.refresh() }
    refresh()
  }

  private func key(_ symbol: String, _ action: Selector) -> UIButton {
    let b = UIButton(type: .system)
    b.setImage(UIImage(systemName: symbol), for: .normal)
    b.backgroundColor = .secondarySystemBackground
    b.layer.cornerRadius = 8
    if action == #selector(handleInputModeList(from:with:)) {
      b.addTarget(self, action: action, for: .allTouchEvents)
    } else {
      b.addTarget(self, action: action, for: .touchUpInside)
    }
    return b
  }

  @objc private func talkDown() {
    guard hasFullAccess else {
      statusLabel.text = "Turn on Allow Full Access for Utter in Settings"
      return
    }
    guard DictationChannel.isAppListening(DictationChannel.read()) else {
      openApp()
      return
    }
    holding = true
    DictationChannel.post(DictationChannel.start)
  }

  @objc private func talkUp() {
    guard holding else { return }
    holding = false
    DictationChannel.post(DictationChannel.stop)
  }

  @objc private func space() { textDocumentProxy.insertText(" ") }
  @objc private func deleteBackward() { textDocumentProxy.deleteBackward() }
  @objc private func newline() { textDocumentProxy.insertText("\n") }

  /// Inserts each finished dictation once and shows the app's state.
  private func refresh() {
    let state = DictationChannel.read()
    if let state, state.phase == .done, state.sequence > insertedSequence {
      insertedSequence = state.sequence
      textDocumentProxy.insertText(state.text)
    }
    guard DictationChannel.isAppListening(state) else {
      statusLabel.text = "Tap to open Utter and start listening"
      return
    }
    switch state?.phase {
    case .recording: statusLabel.text = "Listening…"
    case .transcribing: statusLabel.text = "Transcribing…"
    case .failed: statusLabel.text = "Recognition failed"
    default: statusLabel.text = "Utter is listening"
    }
  }

  /// Keyboards have no openURL; the responder chain reaches the
  /// UIApplication of the host app, which does.
  private func openApp() {
    var responder: UIResponder? = self
    while let r = responder {
      if let app = r as? UIApplication {
        app.open(DictationChannel.openURL)
        statusLabel.text = "Opening Utter…"
        return
      }
      responder = r.next
    }
    statusLabel.text = "Open Utter and turn on Listen for the keyboard"
  }
}
