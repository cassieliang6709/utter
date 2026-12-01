import test from "node:test";
import assert from "node:assert/strict";
import crypto from "node:crypto";
import worker, { normalizeCode, parseByteRange } from "../worker/index.js";

function makeFakeKV(initial = {}) {
  const store = new Map();
  for (const [k, v] of Object.entries(initial)) {
    store.set(k, typeof v === "string" ? v : JSON.stringify(v));
  }
  return {
    store,
    async get(key, opts) {
      if (!store.has(key)) return null;
      const val = store.get(key);
      if (opts && opts.type === "json") return JSON.parse(val);
      return val;
    },
    async put(key, value) {
      store.set(key, String(value));
    },
    async delete(key) {
      store.delete(key);
    },
  };
}

function makeFakeR2(objectKey, bytes) {
  const etag = `"${crypto.createHash("md5").update(bytes).digest("hex")}"`;
  return {
    async head(key) {
      if (key !== objectKey) return null;
      return { size: bytes.length, httpEtag: etag };
    },
    async get(key, opts) {
      if (key !== objectKey) return null;
      let slice = bytes;
      if (opts && opts.range) {
        slice = bytes.subarray(opts.range.offset, opts.range.offset + opts.range.length);
      }
      return {
        size: bytes.length,
        httpEtag: etag,
        body: new ReadableStream({
          start(controller) {
            controller.enqueue(slice);
            controller.close();
          },
        }),
      };
    },
  };
}

function makeEnv(kvInit = {}, payloadBytes = Buffer.from("fake-dmg-payload-bytes-0123456789")) {
  const sha256 = crypto.createHash("sha256").update(payloadBytes).digest("hex");
  return {
    CODES_KV: makeFakeKV(kvInit),
    RELEASES_BUCKET: makeFakeR2("Utter-2.1.4-arm64.dmg", payloadBytes),
    RELEASE_OBJECT_KEY: "Utter-2.1.4-arm64.dmg",
    RELEASE_FILENAME: "Utter-2.1.4-arm64.dmg",
    RELEASE_VERSION: "2.1.4",
    RELEASE_SHA256: sha256,
    RELEASE_SIZE_BYTES: String(payloadBytes.length),
    TOKEN_TTL_SECONDS: "600",
    RATE_LIMIT_MAX_ERRORS: "3",
    RATE_LIMIT_WINDOW_SECONDS: "60",
  };
}

test("normalizeCode accepts canonical, lowercase, spaced, and dashless forms", () => {
  assert.equal(normalizeCode("UTTER-7K9M-2P4X"), "UTTER-7K9M-2P4X");
  assert.equal(normalizeCode("  utter 7k9m 2p4x "), "UTTER-7K9M-2P4X");
  assert.equal(normalizeCode("utter7k9m2p4x"), "UTTER-7K9M-2P4X");
  // Ambiguous characters (0, 1, O, I, L) and malformed strings are rejected.
  assert.equal(normalizeCode("UTTER-0000-1111"), null);
  assert.equal(normalizeCode("UTTER-OOII-LLLL"), null);
  assert.equal(normalizeCode("UTTER-7K9M"), null);
  assert.equal(normalizeCode(""), null);
});

test("parseByteRange handles valid, suffix, and unsatisfiable ranges", () => {
  assert.deepEqual(parseByteRange("bytes=0-9", 100), { start: 0, end: 9, length: 10 });
  assert.deepEqual(parseByteRange("bytes=90-", 100), { start: 90, end: 99, length: 10 });
  assert.deepEqual(parseByteRange("bytes=-10", 100), { start: 90, end: 99, length: 10 });
  assert.deepEqual(parseByteRange("bytes=200-300", 100), { invalid: true });
  assert.equal(parseByteRange("items=0-5", 100), null);
});

test("redeem -> HEAD -> Range GET -> full GET streams exact bytes and counts only once per token", async () => {
  const payload = crypto.randomBytes(4096);
  const env = makeEnv({
    "code:UTTER-7K9M-2P4X": { maxDownloads: 2, downloads: 0, tier: "early-bird", active: true },
  }, payload);

  const redeemResp = await worker.fetch(
    new Request("https://utter.example/api/redeem", {
      method: "POST",
      headers: { "Content-Type": "application/json", "CF-Connecting-IP": "1.2.3.4" },
      body: JSON.stringify({ code: "utter 7k9m 2p4x" }),
    }),
    env
  );
  assert.equal(redeemResp.status, 200);
  const data = await redeemResp.json();
  assert.equal(data.ok, true);
  assert.equal(data.downloadsRemaining, 2);
  assert.match(data.downloadUrl, /^\/api\/download\/[a-f0-9]{64}$/);

  // HEAD probe must not consume download quota.
  const headResp = await worker.fetch(
    new Request(`https://utter.example${data.downloadUrl}`, { method: "HEAD" }),
    env
  );
  assert.equal(headResp.status, 200);
  assert.equal(headResp.headers.get("Content-Length"), String(payload.length));
  assert.equal(JSON.parse(env.CODES_KV.store.get("code:UTTER-7K9M-2P4X")).downloads, 0);

  // First GET (Range) consumes 1 quota and returns 206 Partial Content.
  const rangeResp = await worker.fetch(
    new Request(`https://utter.example${data.downloadUrl}`, {
      method: "GET",
      headers: { Range: "bytes=0-127" },
    }),
    env
  );
  assert.equal(rangeResp.status, 206);
  assert.equal(rangeResp.headers.get("Content-Range"), `bytes 0-127/${payload.length}`);
  assert.deepEqual(Buffer.from(await rangeResp.arrayBuffer()), payload.subarray(0, 128));
  assert.equal(JSON.parse(env.CODES_KV.store.get("code:UTTER-7K9M-2P4X")).downloads, 1);

  // Resume / full retry on the same token does NOT double-count.
  const fullResp = await worker.fetch(
    new Request(`https://utter.example${data.downloadUrl}`, { method: "GET" }),
    env
  );
  assert.equal(fullResp.status, 200);
  assert.equal(
    fullResp.headers.get("Content-Disposition"),
    'attachment; filename="Utter-2.1.4-arm64.dmg"'
  );
  assert.deepEqual(Buffer.from(await fullResp.arrayBuffer()), payload);
  assert.equal(JSON.parse(env.CODES_KV.store.get("code:UTTER-7K9M-2P4X")).downloads, 1);
});

test("enforces maxDownloads even when two tokens are redeemed concurrently", async () => {
  const env = makeEnv({
    "code:UTTER-7K9M-2P4X": { maxDownloads: 1, downloads: 0, tier: "early-bird", active: true },
  });

  const redeem = () =>
    worker.fetch(
      new Request("https://utter.example/api/redeem", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ code: "UTTER-7K9M-2P4X" }),
      }),
      env
    );

  const r1 = await (await redeem()).json();
  const r2 = await (await redeem()).json();
  assert.equal(r1.ok, true);
  assert.equal(r2.ok, true);

  const d1 = await worker.fetch(new Request(`https://utter.example${r1.downloadUrl}`), env);
  assert.equal(d1.status, 200);

  // Second token must be rejected because quota is now exhausted.
  const d2 = await worker.fetch(new Request(`https://utter.example${r2.downloadUrl}`), env);
  assert.equal(d2.status, 403);
  assert.equal((await d2.json()).error, "limit_reached");

  // Subsequent redeem also returns 403 limit_reached.
  const r3 = await redeem();
  assert.equal(r3.status, 403);
  assert.equal((await r3.json()).error, "limit_reached");
});

test("rate-limits repeated invalid code guesses per IP", async () => {
  const env = makeEnv({});
  for (let i = 0; i < 3; i += 1) {
    const resp = await worker.fetch(
      new Request("https://utter.example/api/redeem", {
        method: "POST",
        headers: { "Content-Type": "application/json", "CF-Connecting-IP": "9.9.9.9" },
        body: JSON.stringify({ code: "UTTER-XXXX-YYYY" }),
      }),
      env
    );
    assert.equal(resp.status, 404);
  }

  const blocked = await worker.fetch(
    new Request("https://utter.example/api/redeem", {
      method: "POST",
      headers: { "Content-Type": "application/json", "CF-Connecting-IP": "9.9.9.9" },
      body: JSON.stringify({ code: "UTTER-XXXX-YYYY" }),
    }),
    env
  );
  assert.equal(blocked.status, 429);
  assert.equal((await blocked.json()).error, "rate_limited");
});

test("rejects unknown token with 410 and exposes safe metadata on /api/health", async () => {
  const env = makeEnv({});
  const missing = await worker.fetch(
    new Request(`https://utter.example/api/download/${"a".repeat(64)}`),
    env
  );
  assert.equal(missing.status, 410);

  const health = await worker.fetch(new Request("https://utter.example/api/health"), env);
  assert.equal(health.status, 200);
  const body = await health.json();
  assert.equal(body.ok, true);
  assert.equal(body.filename, "Utter-2.1.4-arm64.dmg");
  assert.equal("objectKey" in body, false);
});
