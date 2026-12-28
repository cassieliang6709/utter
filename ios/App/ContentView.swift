import SwiftUI

/// The notepad, the keyboard session switch and the talk button (ios/DESIGN.md).
struct ContentView: View {
  @EnvironmentObject private var dictation: DictationController
  @Environment(\.scenePhase) private var scenePhase
  @State private var showsMetrics = false

  var body: some View {
    VStack(alignment: .leading, spacing: 12) {
      Text("Utter")
        .font(.system(size: 22, weight: .semibold))
        .foregroundStyle(Theme.ink)
        .padding(.top, 8)
      Notepad()
      KeyboardRow()
      if !dictation.metrics.isEmpty {
        VStack(alignment: .leading, spacing: 6) {
          Button {
            showsMetrics.toggle()
          } label: {
            HStack {
              Text("性能")
              Spacer()
              Image(systemName: showsMetrics ? "chevron.down" : "chevron.right")
            }
          }
          if showsMetrics {
            ForEach(Array(dictation.metrics.suffix(6).enumerated()), id: \.offset) { _, line in
              Text(line).font(.caption.monospaced())
            }
          }
        }
        .font(.footnote)
        .foregroundStyle(Theme.secondaryInk)
      }
      if let error = dictation.errorMessage {
        HStack(spacing: 12) {
          Text(error).font(.footnote).foregroundStyle(Theme.recording)
          if dictation.loadFailed {
            Spacer()
            Button("重试") {
              Task { await dictation.loadModels() }
            }
            .font(.footnote.weight(.semibold))
            .foregroundStyle(Theme.accent)
          }
        }
      }
      TalkButton()
    }
    .padding(.horizontal, 20)
    .padding(.bottom, 12)
    .background(Theme.background)
    .onChange(of: scenePhase) { _, phase in
      if phase != .active { dictation.appDidLeaveForeground() }
    }
  }
}

/// The text of past dictations, editable; the newest recognised text under it.
private struct Notepad: View {
  @EnvironmentObject private var dictation: DictationController
  @State private var copied = false

  var body: some View {
    VStack(alignment: .leading, spacing: 8) {
      TextEditor(text: $dictation.text)
        .font(.system(size: 17))
        .foregroundStyle(Theme.ink)
        .scrollContentBackground(.hidden)
        .padding(10)
        .background(Theme.surface, in: .rect(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
      if !dictation.text.isEmpty {
        HStack {
          if !dictation.recognisedText.isEmpty {
            Text(dictation.recognisedText)
              .font(.footnote)
              .foregroundStyle(Theme.secondaryInk)
              .lineLimit(2)
          }
          Spacer()
          Button(copied ? "已复制" : "复制") {
            UIPasteboard.general.string = dictation.text
            copied = true
            Task {
              try? await Task.sleep(nanoseconds: 1_500_000_000)
              copied = false
            }
          }
          .font(.system(size: 15, weight: .semibold))
          .foregroundStyle(Theme.accent)
        }
      }
    }
  }
}

/// The keyboard session switch, or the way to Settings until the keyboard
/// has run with Full Access.
private struct KeyboardRow: View {
  @EnvironmentObject private var dictation: DictationController
  @Environment(\.scenePhase) private var scenePhase
  @State private var keyboardReady = DictationChannel.isKeyboardReady

  var body: some View {
    Group {
      if keyboardReady || dictation.keyboardSessionOpen {
        Toggle(isOn: sessionBinding) {
          VStack(alignment: .leading, spacing: 2) {
            Text("键盘听写").foregroundStyle(Theme.ink)
            if let detail { Text(detail).font(.footnote).foregroundStyle(Theme.secondaryInk) }
          }
        }
        .tint(Theme.accent)
      } else {
        Button {
          UIApplication.shared.open(URL(string: UIApplication.openSettingsURLString)!)
        } label: {
          HStack {
            Text("设置键盘").foregroundStyle(Theme.ink)
            Spacer()
            Image(systemName: "chevron.right").foregroundStyle(Theme.secondaryInk)
          }
        }
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .background(Theme.surface, in: .rect(cornerRadius: 12))
    .onChange(of: scenePhase) { _, phase in
      if phase == .active { keyboardReady = DictationChannel.isKeyboardReady }
    }
  }

  private var sessionBinding: Binding<Bool> {
    Binding(
      get: { dictation.keyboardSessionOpen },
      set: { $0 ? dictation.openKeyboardSession() : dictation.closeKeyboardSession() })
  }

  private var detail: String? {
    guard dictation.keyboardSessionOpen else { return nil }
    if dictation.openedFromKeyboard { return "已开启，点左上角返回继续输入" }
    return "还剩 \((dictation.sessionSecondsLeft + 59) / 60) 分钟"
  }
}

/// Hold to record, release to transcribe; the label is the state.
private struct TalkButton: View {
  @EnvironmentObject private var dictation: DictationController

  var body: some View {
    let title: String = {
      switch dictation.phase {
      case .loading: return dictation.loadFailed ? "加载失败" : "加载中…"
      case .ready: return "按住说话"
      case .recording: return "松开结束"
      case .transcribing: return "识别中…"
      }
    }()
    HStack(spacing: 10) {
      if dictation.phase == .transcribing || (dictation.phase == .loading && !dictation.loadFailed) {
        ProgressView().tint(.white)
      } else if dictation.loadFailed {
        Image(systemName: "exclamationmark.triangle.fill")
      } else {
        Image(systemName: "mic.fill")
      }
      Text(title)
    }
    .font(.system(size: 18, weight: .semibold))
    .foregroundStyle(.white)
    .frame(maxWidth: .infinity, minHeight: 60)
    .background(dictation.isRecording ? Theme.recording : Theme.accent, in: .capsule)
    .opacity(dictation.phase == .ready || dictation.isRecording ? 1 : 0.7)
    .contentShape(.capsule)
    .accessibilityHidden(true)
    .overlay(
      HoldTouchOverlay(
        isEnabled: dictation.phase == .ready || dictation.isRecording,
        accessibilityLabel: title,
        onDown: { dictation.pressBegan() },
        onUp: { dictation.pressEnded() }
      )
    )
  }
}
