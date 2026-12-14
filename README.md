# Utter

Personal macOS voice dictation build derived from `Voxt/` in [sgl-project/sglang-omni](https://github.com/sgl-project/sglang-omni) (branch `cassie`). Both speech recognition (Qwen3-ASR 0.6B 4-bit) and LLM text polishing run locally on Apple Silicon, cutting median key-release-to-text latency from **1.31 s to 0.44 s** on an M1 Pro.

Website & early-bird signed build: [utter.cassieliang.com](https://utter.cassieliang.com) · Support on Afdian: [afdian.com/a/cassieliang](https://afdian.com/a/cassieliang) · Engineering log: [UTTER.md](UTTER.md) · Polishing inference & fine-tuning: [voxt-polish](https://github.com/cassieliang6709/voxt-polish)

## Benchmark (M1 Pro 16 GB)

Five Chinese recordings (7.4 s–38.7 s) replayed through the audio helper instead of a live microphone, key released 0.5 s after speech end, alternating live-clean OFF/ON × 3 runs per recording. Values are median key-release-to-insertion latency; dictionary terms were omitted during measurement.

| Recording | Duration | 4B (OFF) | 4B (ON) | 0.6B run3 (OFF) | 0.6B run3 (ON) | 0.6B run4 (OFF) | 0.6B run4 (ON) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| A | 7.4 s | 0.80 s | 0.28 s | 0.49 s | 0.32 s | 0.42 s | 0.28 s |
| B | 12.8 s | 1.01 s | 1.44 s | 0.53 s | 0.56 s | 0.48 s | 0.49 s |
| C | 16.5 s | 1.31 s | 0.45 s | 0.70 s | 0.54 s | 0.63 s | 0.44 s |
| D | 23.9 s | 1.60 s | 0.57 s | 0.24 s | 0.26 s | 0.25 s | 0.22 s |
| E | 38.7 s | 2.77 s | 2.78 s | 0.55 s | 0.62 s | 0.54 s | 0.51 s |
| **Overall median** | — | **1.31 s** | **0.57 s** | **0.53 s** | **0.54 s** | **0.48 s** | **0.44 s** |

- **4B baseline**: `llama.cpp` serving `Qwen3-4B-Instruct` Q4_0. Live-clean cuts median latency from 1.31 s to 0.57 s (9/15 runs skip post-release LLM calls).
- **0.6B (`voxt_polish_cpp`)**: fine-tuned `Qwen3-0.6B` Q8_0 (`run3`: 324 cleaned + 24 synthetic anchors; `run4`: +26 mid-sentence self-correction anchors, lifting held-out self-correction from 1/10 to 7/10 on both M1 Pro Q8_0 and RTX 4090 BF16). Switching from 4B to 0.6B accounts for most of the gain (1.31 s → 0.48 s with live-clean off).
- **Long recordings (D, E > 20 s)**: early pause-based segmentation polishes finalized chunks while speaking even with live-clean off.
- **GPU contention cost**: on 0.6B, first-caption latency (0.35 s) and caption update interval (1.02 s) stay unchanged; on 4B, final ASR slows by ~40 ms and first caption shifts by ~60 ms.

## Changes vs upstream Voxt

1. **Local LLM live-clean**: enables streaming polish when the LLM endpoint is `127.0.0.1` via `features.transcribe.liveCleanLocal` (default ON; upstream PR `sgl-project/sglang-omni#4643` defaults OFF).
2. **Punctuation-tolerant reuse**: reuses already-polished chunks when final ASR differs from streaming text only by punctuation, whitespace, or casing, while preserving final ASR text in history.
3. **Chunk-scoped dictionary filtering**: keeps live-clean active with > 30 dictionary entries by sending only terms matched in the current chunk.
4. **Earlier pause segmentation**: lowers `asr.fast` chunk finalization threshold from 60 s to 15 s so long dictation only polishes the trailing segment on key release (further lowering 0.6B median latency to 0.30 s in the 2026-11-28 remeasurement; see [UTTER.md](UTTER.md)).
5. **GPU yield on key release**: pauses new local LLM requests and cancels unadopted in-flight requests on release so final ASR finishes first.
6. **Minimal UI & dual-tier local polish (`-tags utter`)**: keeps Home, History, Transcribe, Dictionary, Logs, and Language Model settings; hides Translation, Rewrite, Notes, Meetings, per-app rules, quick phrases, update checks, and non-Qwen3-ASR models. Supports switching between the bundled 0.6B fast tier and 1.7B quality tier, plus 20 s warm-idle microphone keep-alive with default Bluetooth HFP avoidance.
7. **Isolated storage & coexistence**: packaged as `Utter.app` (`dev.cassie.utter`) alongside official `Voxt.app` with isolated storage under `~/Library/Application Support/Utter` (`utter.db`, `utter.log`, `Utter Models`). Do not run both apps simultaneously if they bind the same hotkeys.

Note: `sglang_omni_mlx/native` contains a C++ cache for Qwen3-ASR positional encodings and prompt tokens. `scripts/build-utter.sh` defaults to official `Voxt.app`'s omni runtime; pass `OMNI_SRC=DIR` (built via `scripts/build-omni.sh --out DIR`) to bundle the runtime with the native ASR cache.

An experimental iPhone app and keyboard extension live under [ios/](ios/README.md) (Apple on-device `SpeechTranscriber` + CPU `voxt_polish_cpp` clean-up).

## Build and test

Requires Go 1.27.4, Xcode, and the sibling `voxt-polish` repository. Run from `Voxt/`:

```bash
~/Developer/voxt-polish/cpp/build-static.sh   # standalone polish binary, no Homebrew deps
scripts/build-helper.sh
scripts/build-utter.sh
```

`build-utter.sh` bundles the polish binary and prompt into `Contents/Resources/polish`, copies the omni runtime from `/Applications/Voxt.app` (stripping 6 unused ASR backends, ~8 MB), compiles with `-tags utter`, and installs `/Applications/Utter.app`. Default builds are ad-hoc signed (macOS resets Accessibility permissions on rebuild); pass `UTTER_SIGN_IDENTITY`, `UTTER_NOTARY_PROFILE`, and `UTTER_DMG=1` for a stable signed DMG.

```bash
scripts/check.sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -tags utter -run TestUtterProfile ./app
```

## Upstream

This repository is a fork of [sgl-project/sglang-omni](https://github.com/sgl-project/sglang-omni). To sync:

```bash
git fetch upstream
git switch cassie
git rebase upstream/main
```

Licensed under [Apache 2.0](LICENSE).
