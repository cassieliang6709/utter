#!/usr/bin/env bash
# Build and install Utter.app (streamlined local-only UI + stripped omni runtime).
# Keeps only qwen3_asr_server + silero_vad_server + shared MLX/soxr libs in omni/bin/
# and removes the 6 unused ASR server binaries (Whisper, Parakeet, SenseVoice, Cohere,
# Nemotron, MOSS).
set -euo pipefail

VOXT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$VOXT_DIR"

# The Omni runtime. Default: Voxt.app's copy, staged once and kept. OMNI_SRC=DIR
# (a runtime from scripts/build-omni.sh --out DIR, with the native ASR cache)
# replaces whatever is staged with DIR's copy.
OMNI_DST="$VOXT_DIR/resources/darwin-arm64/omni"
if [ -n "${OMNI_SRC:-}" ]; then
  if [ ! -x "$OMNI_SRC/bin/qwen3_asr_server" ]; then
    echo "no Omni runtime at $OMNI_SRC (bin/qwen3_asr_server): run scripts/build-omni.sh --out $OMNI_SRC" >&2
    exit 1
  fi
  rm -rf "$OMNI_DST"
  mkdir -p "$OMNI_DST"
  cp -R "$OMNI_SRC/." "$OMNI_DST/"
else
  OMNI_SRC="/Applications/Voxt.app/Contents/Resources/omni"
  if [ ! -d "$OMNI_DST/bin" ] && [ -d "$OMNI_SRC/bin" ]; then
    mkdir -p "$OMNI_DST"
    cp -R "$OMNI_SRC/." "$OMNI_DST/"
  fi
fi

# Strip the 6 unused ASR server binaries (Utter is locked to Qwen3-ASR 0.6B + Silero VAD).
UNUSED_SERVERS=(
  cohere_transcribe_server
  moss_transcribe_diarize_server
  nemotron_asr_server
  parakeet_server
  sensevoice_server
  whisper_server
)
for bin in "${UNUSED_SERVERS[@]}"; do
  rm -f "$OMNI_DST/bin/$bin"
done

# The bundled clean-up engine (models_polish.go): voxt_polish_cpp built
# self-contained by voxt-polish's cpp/build-static.sh, and the prompt the
# model was trained with.
POLISH_ENGINE="${POLISH_ENGINE:-$HOME/Developer/voxt-polish/cpp/build-static/voxt_polish_cpp}"
if [ ! -x "$POLISH_ENGINE" ]; then
  echo "no clean-up engine at $POLISH_ENGINE: run voxt-polish/cpp/build-static.sh, or set POLISH_ENGINE" >&2
  exit 1
fi
POLISH_DST="$VOXT_DIR/resources/darwin-arm64/polish"
mkdir -p "$POLISH_DST"
cp "$POLISH_ENGINE" "$POLISH_DST/voxt_polish_cpp"
cp "$VOXT_DIR/../voxt-polish/prompts/sft_system_v7.txt" "$POLISH_DST/system_prompt.txt"

echo "=== omni/bin contents kept for Utter ==="
ls -lh "$OMNI_DST/bin"

# Signing (optional): UTTER_SIGN_IDENTITY="Developer ID Application: …" signs
# every binary with the hardened runtime and a timestamp; with
# UTTER_NOTARY_PROFILE (xcrun notarytool store-credentials NAME) the app is
# notarized and stapled too. mygo.json is changed for the build only.
# UTTER_DMG=1 also makes the DMG. Without them: ad hoc, the app only.
if [ -n "${UTTER_SIGN_IDENTITY:-}" ]; then
  cp mygo.json mygo.json.orig
  trap 'mv -f mygo.json.orig mygo.json' EXIT
  jq --arg s "$UTTER_SIGN_IDENTITY" --arg p "${UTTER_NOTARY_PROFILE:-}" \
    '.macos.signingIdentity = $s | if $p != "" then .macos.notarize = {keychainProfile: $p} else . end' \
    mygo.json.orig > mygo.json
fi
DMG_FLAG="-skip-dmg"
[ -n "${UTTER_DMG:-}" ] && DMG_FLAG=""

echo "=== Building Utter.app with -tags=utter ==="
GOFLAGS="-tags=utter" go tool mygo build $DMG_FLAG

echo "=== Installing to /Applications/Utter.app ==="
osascript -e 'tell application "Utter" to quit' 2>/dev/null || true
sleep 0.5
pkill -f "/Applications/Utter.app/Contents/MacOS/Utter" 2>/dev/null || true
sleep 0.3
rm -rf /Applications/Utter.app
ditto build/darwin-arm64/Utter.app /Applications/Utter.app
touch /Applications/Utter.app
echo "Installed /Applications/Utter.app ($(du -sh /Applications/Utter.app | awk '{print $1}'))"
