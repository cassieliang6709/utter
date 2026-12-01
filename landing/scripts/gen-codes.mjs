#!/usr/bin/env node
/**
 * Generates early-bird redemption codes into landing/.local-secrets/ (gitignored).
 * Usage:
 *   node landing/scripts/gen-codes.mjs [--count 50] [--max-downloads 5] [--force]
 */
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ALPHABET = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"; // 32 chars -> 5 bits each, zero modulo bias.
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const secretsDir = path.resolve(__dirname, "../.local-secrets");

const args = process.argv.slice(2);
function getFlagValue(name, fallback) {
  const idx = args.indexOf(name);
  if (idx === -1 || idx + 1 >= args.length) return fallback;
  return args[idx + 1];
}

const count = Number.parseInt(getFlagValue("--count", "50"), 10);
const maxDownloads = Number.parseInt(getFlagValue("--max-downloads", "5"), 10);
const force = args.includes("--force");

if (!Number.isInteger(count) || count < 1 || count > 500) {
  console.error("Invalid --count (must be 1..500)");
  process.exit(1);
}

const kvBulkPath = path.join(secretsDir, "codes-kv-bulk.json");
const afdianPath = path.join(secretsDir, "afdian-codes-50.txt");
const localSeedPath = path.join(secretsDir, "local-dev-seed.json");

fs.mkdirSync(secretsDir, { recursive: true });

if (fs.existsSync(kvBulkPath) && !force) {
  console.error(`Refusing to overwrite existing ${kvBulkPath}. Pass --force if you really want to regenerate.`);
  process.exit(1);
}

function randomChunk(len) {
  const bytes = crypto.randomBytes(len);
  let out = "";
  for (let i = 0; i < len; i += 1) {
    out += ALPHABET[bytes[i] & 31];
  }
  return out;
}

const codes = new Set();
while (codes.size < count) {
  codes.add(`UTTER-${randomChunk(4)}-${randomChunk(4)}`);
}

const createdAt = new Date().toISOString();
const sortedCodes = Array.from(codes);
const kvRecords = sortedCodes.map((code, idx) => ({
  key: `code:${code}`,
  value: JSON.stringify({
    maxDownloads,
    downloads: 0,
    tier: "early-bird-batch-1",
    seat: idx + 1,
    active: true,
    createdAt,
  }),
}));

fs.writeFileSync(kvBulkPath, JSON.stringify(kvRecords, null, 2) + "\n", { mode: 0o600 });
fs.writeFileSync(afdianPath, sortedCodes.join("\n") + "\n", { mode: 0o600 });

const localSeed = [
  {
    key: "code:UTTER-TEST-2345",
    value: JSON.stringify({
      maxDownloads: 5,
      downloads: 0,
      tier: "local-dev-test",
      active: true,
      createdAt,
    }),
  },
];
fs.writeFileSync(localSeedPath, JSON.stringify(localSeed, null, 2) + "\n", { mode: 0o600 });

console.log(`Generated ${sortedCodes.length} early-bird codes (maxDownloads=${maxDownloads}):`);
console.log(`  KV bulk file:   ${kvBulkPath}`);
console.log(`  Afdian paste:   ${afdianPath}`);
console.log(`  Local dev seed: ${localSeedPath} (test code: UTTER-TEST-2345)`);
