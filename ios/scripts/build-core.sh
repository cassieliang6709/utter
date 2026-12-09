#!/usr/bin/env bash
# Builds UtterCore for iPhone (or the Mac, for the CLI that checks the same
# code): MLX at the commit and patches sglang_omni_mlx/native pins, llama.cpp at
# the commit voxt-polish/cpp/build-static.sh pins, and ios/core on top. Outputs:
#
#   ios/build/<platform>/lib/libUtterCore.a   every static library, merged
#   ios/build/<platform>/lib/mlx.metallib     MLX's kernels, beside the app binary
#   ios/build/iphoneos/lib/default.metallib   llama.cpp's kernels, likewise
#   ios/build/<platform>/bin/utter_core_cli   (macos only) the check CLI
#
#   scripts/build-core.sh             # iphoneos (default)
#   scripts/build-core.sh macos       # the Mac, for the CLI
#
# VOXT_POLISH_CPP points at voxt-polish's cpp/ (default ~/Developer/voxt-polish/cpp):
# its polish_engine.cpp and number_harness.cpp are compiled in unchanged.
set -euo pipefail

PLATFORM="${1:-iphoneos}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
NATIVE="$REPO/sglang_omni_mlx/native"
VOXT_POLISH_CPP="${VOXT_POLISH_CPP:-$HOME/Developer/voxt-polish/cpp}"
WORK="$HERE/build/work"
OUT="$HERE/build/$PLATFORM"

MLX_COMMIT="$(sed -n 's/^mlx_commit=//p' "$NATIVE/scripts/build_runtime.sh")"
LLAMA_COMMIT="$(sed -n 's/^LLAMA_COMMIT=//p' "$VOXT_POLISH_CPP/build-static.sh")"
[[ -n "$MLX_COMMIT" && -n "$LLAMA_COMMIT" ]] || { echo "cannot read the pinned commits" >&2; exit 1; }

case "$PLATFORM" in
  iphoneos)
    PLATFORM_ARGS=(-DCMAKE_SYSTEM_NAME=iOS -DCMAKE_OSX_SYSROOT=iphoneos
      -DCMAKE_OSX_DEPLOYMENT_TARGET=18.0 -DCMAKE_OSX_ARCHITECTURES=arm64)
    METAL_SDK=iphoneos ;;
  macos)
    PLATFORM_ARGS=(-DCMAKE_OSX_DEPLOYMENT_TARGET=15.0 -DCMAKE_OSX_ARCHITECTURES=arm64)
    METAL_SDK=macosx ;;
  *) echo "platform is iphoneos or macos" >&2; exit 1 ;;
esac

mkdir -p "$WORK"
uv venv -q -p 3.12 --allow-existing "$WORK/venv"
VIRTUAL_ENV="$WORK/venv" uv pip install -q -r "$NATIVE/scripts/build-tools.lock"
export PATH="$WORK/venv/bin:$PATH"

fetch() { # dir url commit [patches...]
  local dir="$1" url="$2" commit="$3"; shift 3
  if [[ "$(git -C "$dir" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$commit" ]]; then
    rm -rf "$dir"; git init -q "$dir"
    git -C "$dir" fetch -q --depth 1 "$url" "$commit"
    git -C "$dir" checkout -q -f --detach FETCH_HEAD
    for p in "$@"; do git -C "$dir" apply "$p"; done
  fi
}

shopt -s nullglob
# Voxt's MLX patches, then ios/scripts/mlx-patches: the kernels built by the
# iphoneos SDK on iOS (the Mac's build is unchanged).
fetch "$WORK/mlx-source" https://github.com/ml-explore/mlx.git "$MLX_COMMIT" \
  "$NATIVE"/scripts/mlx-patches/*.patch "$HERE"/scripts/mlx-patches/*.patch
shopt -u nullglob
fetch "$WORK/llama-source" https://github.com/ggml-org/llama.cpp.git "$LLAMA_COMMIT"

# MLX static, Metal on; its GGUF reader is off, as llama.cpp's gguf_* would clash.
if [[ ! -f "$OUT/mlx/share/cmake/MLX/MLXConfig.cmake" ]]; then
  cmake -S "$WORK/mlx-source" -B "$OUT/mlx-build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF -DMLX_BUILD_TESTS=OFF -DMLX_BUILD_EXAMPLES=OFF \
    -DMLX_BUILD_BENCHMARKS=OFF -DMLX_BUILD_PYTHON_BINDINGS=OFF -DMLX_BUILD_GGUF=OFF \
    -DMLX_USE_CCACHE=OFF -DCMAKE_INSTALL_PREFIX="$OUT/mlx" "${PLATFORM_ARGS[@]}"
  cmake --build "$OUT/mlx-build"
  cmake --install "$OUT/mlx-build"
fi

cmake -S "$HERE/core" -B "$OUT/core-build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DMLX_DIR="$OUT/mlx/share/cmake/MLX" -DCMAKE_FIND_ROOT_PATH="$OUT/mlx" -DSGLANG_OMNI_NATIVE="$NATIVE" \
  -DVOXT_POLISH_CPP="$VOXT_POLISH_CPP" -DLLAMA_SOURCE_DIR="$WORK/llama-source" \
  -DUTTER_CORE_CLI="$([[ $PLATFORM == macos ]] && echo ON || echo OFF)" "${PLATFORM_ARGS[@]}"
cmake --build "$OUT/core-build"

mkdir -p "$OUT/lib" "$OUT/bin"
libs=("$OUT/core-build/libutter_core.a" "$OUT/mlx/lib/libmlx.a")
while IFS= read -r a; do libs+=("$a"); done < <(find "$OUT/core-build" -name '*.a' ! -name libutter_core.a)
libtool -static -o "$OUT/lib/libUtterCore.a" "${libs[@]}" 2>/dev/null
cp -f "$OUT/mlx/lib/mlx.metallib" "$OUT/lib/mlx.metallib"
if [[ $PLATFORM == iphoneos ]]; then
  # llama.cpp's precompiled kernels (core/CMakeLists.txt): the app bundles them.
  ggml_metallib="$(find "$OUT/core-build" -name default.metallib | head -1)"
  [[ -n "$ggml_metallib" ]] || { echo "llama.cpp's default.metallib was not built" >&2; exit 1; }
  cp -f "$ggml_metallib" "$OUT/lib/default.metallib"
fi
[[ $PLATFORM == macos ]] && cp -f "$OUT/core-build/utter_core_cli" "$OUT/bin/"
echo "built $OUT/lib/libUtterCore.a ($(du -h "$OUT/lib/libUtterCore.a" | cut -f1)), metallib for $METAL_SDK"
