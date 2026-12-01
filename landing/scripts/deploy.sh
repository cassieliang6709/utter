#!/usr/bin/env bash
set -euo pipefail

# Repeatable Cloudflare R2 + KV + Worker deploy for Utter early-bird landing page.
# Run ONLY after reviewing preview and configuring production KV namespace id in wrangler.toml.

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
LANDING_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$LANDING_DIR/.." && pwd)"
DMG_PATH="${1:-$REPO_ROOT/Voxt/build/darwin-arm64/Utter-2.1.4-arm64.dmg}"
KV_BULK="$LANDING_DIR/.local-secrets/codes-kv-bulk.json"

# Node 26 fetch can time out on 36 MB R2 uploads through local proxies; prefer nvm Node 20 if installed.
if [[ -d "$HOME/.nvm/versions/node" ]]; then
  NODE20_BIN="$(ls -d "$HOME/.nvm/versions/node"/v20.*/bin 2>/dev/null | sort -V | tail -n1 || true)"
  if [[ -n "$NODE20_BIN" ]]; then
    export PATH="$NODE20_BIN:$PATH"
  fi
fi

if [[ ! -f "$DMG_PATH" ]]; then
  echo "ERROR: DMG not found at $DMG_PATH" >&2
  exit 1
fi
if [[ ! -f "$KV_BULK" ]]; then
  echo "ERROR: Missing $KV_BULK — run node landing/scripts/gen-codes.mjs first" >&2
  exit 1
fi
if grep -q "REPLACE_WITH_PRODUCTION_KV_ID" "$LANDING_DIR/wrangler.toml"; then
  echo "ERROR: Replace REPLACE_WITH_PRODUCTION_KV_ID in landing/wrangler.toml first" >&2
  exit 1
fi

EXPECTED_SHA="$(awk -F'"' '/^RELEASE_SHA256/{print $2}' "$LANDING_DIR/wrangler.toml")"
ACTUAL_SHA="$(shasum -a 256 "$DMG_PATH" | awk '{print $1}')"
if [[ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]]; then
  echo "ERROR: SHA-256 mismatch: actual=$ACTUAL_SHA expected=$EXPECTED_SHA" >&2
  exit 1
fi

OBJECT_KEY="$(awk -F'"' '/^RELEASE_OBJECT_KEY/{print $2}' "$LANDING_DIR/wrangler.toml")"
BUCKET_NAME="$(awk -F'"' '/^bucket_name/{print $2}' "$LANDING_DIR/wrangler.toml")"

cd "$LANDING_DIR"
echo "1. Ensuring R2 bucket '$BUCKET_NAME' exists..."
wrangler r2 bucket create "$BUCKET_NAME" 2>/dev/null || true

echo "2. Uploading $OBJECT_KEY to R2 ($BUCKET_NAME)..."
wrangler r2 object put "$BUCKET_NAME/$OBJECT_KEY" --file "$DMG_PATH" --content-type "application/octet-stream" --remote

echo "3. Seeding early-bird codes into KV..."
wrangler kv bulk put "$KV_BULK" --binding CODES_KV --remote

echo "4. Deploying Worker + static landing assets..."
wrangler deploy
