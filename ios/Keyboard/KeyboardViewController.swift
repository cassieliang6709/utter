import SwiftUI
import UIKit

/// Utter's keyboard. It never records: iOS gives keyboard extensions no
/// microphone, so the app records and transcribes in the background (see
/// DictationChannel). With no app session listening, the talk key opens the
/// app to start one.
final class KeyboardViewController: UIInputViewController {
  private let model = KeyboardViewModel()
  private var hosting: UIHostingController<KeyboardView>?
  private var observer: DarwinObserver?
  private var insertedSequence = DictationChannel.read()?.sequence ?? 0
  private var holding = false

  override func viewDidLoad() {
    super.viewDidLoad()
    let hosting = UIHostingController(rootView: makeView())
    hosting.view.backgroundColor = .clear
    hosting.view.translatesAutoresizingMaskIntoConstraints = false
    addChild(hosting)
    view.addSubview(hosting.view)
    NSLayoutConstraint.activate([
      hosting.view.leadingAnchor.constraint(equalTo: view.leadingAnchor),
      hosting.view.trailingAnchor.constraint(equalTo: view.trailingAnchor),
      hosting.view.topAnchor.constraint(equalTo: view.topAnchor),
      hosting.view.bottomAnchor.constraint(equalTo: view.bottomAnchor),
      hosting.view.heightAnchor.constraint(equalToConstant: 216),
    ])
    hosting.didMove(toParent: self)
    self.hosting = hosting
    observer = DictationChannel.observe(DictationChannel.changed) { [weak self] in self?.refresh() }
    if hasFullAccess { DictationChannel.markKeyboardReady() }
    refresh()
  }

  override func viewWillAppear(_ animated: Bool) {
    super.viewWillAppear(animated)
    refresh()
  }

  override func viewWillDisappear(_ animated: Bool) {
    super.viewWillDisappear(animated)
    if holding {
      holding = false
      DictationChannel.post(DictationChannel.stop)
    }
  }

  private func makeView() -> KeyboardView {
    KeyboardView(
      model: model,
      globeKey: needsInputModeSwitchKey ? AnyView(GlobeKey(controller: self)) : nil,
      onTalkDown: { [weak self] in self?.talkDown() },
      onTalkUp: { [weak self] in self?.talkUp() },
      onSpace: { [weak self] in self?.textDocumentProxy.insertText(" ") },
      onDelete: { [weak self] in self?.textDocumentProxy.deleteBackward() },
      onReturn: { [weak self] in self?.textDocumentProxy.insertText("\n") })
  }

  private func show(_ state: KeyboardView.TalkKeyState) {
    guard state != model.talkKeyState else { return }
    model.talkKeyState = state
  }

  private func talkDown() {
    guard model.talkKeyState != .transcribing else { return }
    guard hasFullAccess, DictationChannel.isAppListening(DictationChannel.read()) else {
      openApp()
      return
    }
    holding = true
    UIImpactFeedbackGenerator(style: .medium).impactOccurred()
    show(.recording)
    DictationChannel.post(DictationChannel.start)
  }

  private func talkUp() {
    guard holding else { return }
    holding = false
    UIImpactFeedbackGenerator(style: .light).impactOccurred()
    show(.transcribing)
    DictationChannel.post(DictationChannel.stop)
  }

  /// Inserts each finished dictation once and shows the app's state.
  private func refresh() {
    let state = DictationChannel.read()
    if let state, state.phase == .done, state.sequence > insertedSequence {
      insertedSequence = state.sequence
      textDocumentProxy.insertText(state.text)
    }
    guard hasFullAccess else { return show(.needsFullAccess) }
    guard DictationChannel.isAppListening(state) else { return show(.openApp) }
    if holding { return show(.recording) }
    switch state?.phase {
    case .recording: show(.recording)
    case .transcribing: show(.transcribing)
    case .failed: show(.failed)
    default: show(.ready)
    }
  }

  /// Keyboards have no openURL; the responder chain reaches the
  /// UIApplication of the host app, which does.
  private func openApp() {
    var responder: UIResponder? = self
    while let r = responder {
      if let app = r as? UIApplication {
        app.open(DictationChannel.openURL)
        return
      }
      responder = r.next
    }
  }
}

/// The system's globe behaviour (tap: next keyboard, hold: the list) needs
/// a UIKit control wired to handleInputModeList.
private struct GlobeKey: UIViewRepresentable {
  let controller: UIInputViewController

  func makeUIView(context: Context) -> UIButton {
    let button = UIButton(type: .system)
    button.setImage(UIImage(systemName: "globe"), for: .normal)
    button.tintColor = UIColor(Theme.ink)
    button.backgroundColor = UIColor(Theme.surface)
    button.layer.cornerRadius = 8
    button.layer.borderWidth = 1
    button.layer.borderColor = UIColor(Theme.line).cgColor
    button.accessibilityLabel = "切换键盘"
    button.addTarget(
      controller, action: #selector(UIInputViewController.handleInputModeList(from:with:)),
      for: .allTouchEvents)
    return button
  }

  func updateUIView(_ button: UIButton, context: Context) {}
}
