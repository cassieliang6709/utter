# Utter for iPhone

A SwiftUI app and a custom keyboard. Production dictation runs fully on-device
in the background (where iOS forbids GPU work):

- **Speech recognition**: Apple's on-device `SpeechTranscriber` (streaming while
  speaking, falling back to `DictationTranscriber`).
- **Clean-up**: voxt-polish's `PolishEngine` on llama.cpp CPU (3 threads +
  n-gram speculative decoding), using the same 610 MB Qwen3-0.6B GGUF and system
  prompt Utter.app ships.

A separate `UtterProbe` target (`dev.cassie.utter.ios.probe`) bundles the 680 MB
Qwen3-ASR 0.6B 4-bit MLX checkpoint, `selftest` WAVs, and Metal shader libraries
for `-selftest` and `-probe-background` benchmarks.

The keyboard does not record and loads no model. iOS gives keyboard
extensions no microphone, and the two models do not fit a keyboard's memory
limit. Instead:

1. The talk key opens `utter://dictate` when the app is not listening. The
   app starts a session: the microphone stays on in the background (audio
   background mode) for five minutes after the last dictation.
2. Holding the key posts a Darwin notification (`…start`); releasing it posts
   `…stop`. The app keeps the audio between them.
3. The app transcribes and cleans up, then writes the text into the App
   Group container (`group.dev.cassie.utter.ios`) and posts `…changed`. The
   keyboard inserts it with `textDocumentProxy` once per dictation.

The keyboard needs Allow Full Access for the App Group.

## Build and install

```sh
scripts/build-core.sh            # MLX + llama.cpp + UtterCore for iphoneos (~30 min the first time)
scripts/build-core.sh macos      # the same for the Mac, with build/macos/bin/utter_core_cli
scripts/stage-models.sh          # ios/Models: weights (not committed) and synthetic test speech
xcodegen generate
xcodebuild -project Utter.xcodeproj -scheme Utter -destination 'id=<UDID>' \
  -allowProvisioningUpdates -configuration Release build
xcrun devicectl device install app --device <UDID> \
  build/DerivedData/Build/Products/Release-iphoneos/Utter.app
```

## Self-test on the iPhone

```sh
xcrun devicectl device process launch --console --device <UDID> dev.cassie.utter.ios -selftest
```

The app loads both models, transcribes each WAV in `Models/selftest` three
times and prints `UTTER_SELFTEST {json}` lines (memory footprint, load time,
ASR and clean-up time, texts). It also writes them to
`Documents/selftest.jsonl`.
