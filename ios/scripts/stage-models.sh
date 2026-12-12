#!/usr/bin/env bash
# Stages what the app bundles under Models/ (ios/Models, git-ignored):
#   - Default (lean Utter target): clean-up GGUF + system prompt (~610 MB).
#   - With --with-probe: also stages Qwen3-ASR 0.6B 4bit (680 MB) and synthetic
#     self-test WAVs for the UtterProbe target (-selftest / -probe-background).
#
#   POLISH_GGUF=... scripts/stage-models.sh [--with-probe]
set -euo pipefail
WITH_PROBE=0
if [[ "${1:-}" == "--with-probe" ]]; then
  WITH_PROBE=1
fi
HERE="$(cd "$(dirname "$0")/.." && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
ASR_DIR="${ASR_DIR:-$HOME/Library/Application Support/SGLang Omni/models/models--mlx-community--Qwen3-ASR-0.6B-4bit/snapshots/313d850181767edf09f00a9c289becca70e58cd0}"
POLISH_GGUF="${POLISH_GGUF:-$HOME/Developer/voxt-polish/models/qwen3-0.6b-run8b/qwen3-0.6b-polish-v8b-q8_0.gguf}"
OUT="$HERE/Models"

want_sha="$(sed -n 's/.*polishModelSHA *= *"\([0-9a-f]*\)".*/\1/p' "$REPO/Voxt/models_polish.go")"
got_sha="$(shasum -a 256 "$POLISH_GGUF" | cut -d' ' -f1)"
[[ "$want_sha" == "$got_sha" ]] || { echo "$POLISH_GGUF is not Utter.app's model ($got_sha != $want_sha)" >&2; exit 1; }

mkdir -p "$OUT"
[[ -f "$OUT/qwen3-0.6b-polish-v8b-q8_0.gguf" ]] || cp -c "$POLISH_GGUF" "$OUT/" 2>/dev/null || cp "$POLISH_GGUF" "$OUT/"
# The prompt Voxt/scripts/build-utter.sh ships beside voxt_polish_cpp.
cp "$REPO/voxt-polish/prompts/sft_system_v7.txt" "$OUT/system_prompt.txt"

if [[ "$WITH_PROBE" -eq 1 ]]; then
  mkdir -p "$OUT/qwen3-asr-0.6b-4bit" "$OUT/selftest"
  for f in config.json generation_config.json chat_template.json merges.txt vocab.json \
    tokenizer_config.json preprocessor_config.json model.safetensors model.safetensors.index.json; do
    [[ -e "$ASR_DIR/$f" ]] && cp -cL "$ASR_DIR/$f" "$OUT/qwen3-asr-0.6b-4bit/$f" 2>/dev/null || cp -L "$ASR_DIR/$f" "$OUT/qwen3-asr-0.6b-4bit/$f"
  done

  say_wav() { # name voice text
    say -v "$2" -o "$OUT/selftest/$1.aiff" "$3"
    afconvert -f WAVE -d LEI16@16000 -c 1 "$OUT/selftest/$1.aiff" "$OUT/selftest/$1.wav"
    rm "$OUT/selftest/$1.aiff"
  }
  say_wav zh-short Tingting "我明天下午三点要开会，帮我提醒一下。"
  say_wav zh-long Tingting "嗯，我想说一下这个项目的进度，就是我们现在已经把识别引擎跑通了，然后下一步呢，要把键盘接上去，大概下周可以给大家看一个版本。"
fi
du -sh "$OUT"/*
