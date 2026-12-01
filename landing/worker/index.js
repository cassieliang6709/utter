const CODE_PATTERN = /^UTTER-[2-9A-HJ-NP-Z]{4}-[2-9A-HJ-NP-Z]{4}$/;
const TOKEN_PATTERN = /^[a-f0-9]{64}$/;

const SECURITY_HEADERS = {
  "Cache-Control": "private, no-store",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
};

/**
 * Normalizes a buyer-entered code into canonical UTTER-XXXX-XXXX form.
 * Accepts missing dashes, surrounding spaces, and lowercase input; returns null if invalid.
 */
export function normalizeCode(raw) {
  if (typeof raw !== "string") return null;
  const compact = raw.trim().toUpperCase().replace(/[\s-]+/g, "");
  if (compact.length !== 13 || !compact.startsWith("UTTER")) return null;
  const formatted = `UTTER-${compact.slice(5, 9)}-${compact.slice(9, 13)}`;
  return CODE_PATTERN.test(formatted) ? formatted : null;
}

/**
 * Parses a single HTTP Range header (`bytes=start-end`) against totalSize.
 * Returns null if absent, multi-range, or syntactically invalid; returns `{ invalid: true }`
 * when syntactically valid but unsatisfiable.
 */
export function parseByteRange(rangeHeader, totalSize) {
  if (!rangeHeader || !Number.isFinite(totalSize) || totalSize <= 0) return null;
  const match = /^bytes=(\d*)-(\d*)$/i.exec(rangeHeader.trim());
  if (!match) return null;

  const [, startStr, endStr] = match;
  if (!startStr && !endStr) return { invalid: true };

  let start;
  let end;
  if (!startStr) {
    const suffixLength = Number.parseInt(endStr, 10);
    if (!Number.isFinite(suffixLength) || suffixLength <= 0) return { invalid: true };
    start = Math.max(0, totalSize - suffixLength);
    end = totalSize - 1;
  } else {
    start = Number.parseInt(startStr, 10);
    end = endStr ? Number.parseInt(endStr, 10) : totalSize - 1;
    if (!Number.isFinite(start) || !Number.isFinite(end)) return { invalid: true };
    if (start >= totalSize || start > end) return { invalid: true };
    end = Math.min(end, totalSize - 1);
  }

  return { start, end, length: end - start + 1 };
}

function jsonResponse(payload, status = 200, extraHeaders = {}) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      ...SECURITY_HEADERS,
      ...extraHeaders,
    },
  });
}

function getReleaseConfig(env) {
  return {
    objectKey: env.RELEASE_OBJECT_KEY || "Utter-2.1.4-arm64.dmg",
    filename: env.RELEASE_FILENAME || "Utter-2.1.4-arm64.dmg",
    version: env.RELEASE_VERSION || "2.1.4",
    sha256: env.RELEASE_SHA256 || "",
    sizeBytes: Number.parseInt(env.RELEASE_SIZE_BYTES || "0", 10) || 0,
    tokenTtlSeconds: Math.max(60, Number.parseInt(env.TOKEN_TTL_SECONDS || "600", 10) || 600),
    rateLimitMaxErrors: Math.max(3, Number.parseInt(env.RATE_LIMIT_MAX_ERRORS || "15", 10) || 15),
    rateLimitWindowSeconds: Math.max(60, Number.parseInt(env.RATE_LIMIT_WINDOW_SECONDS || "60", 10) || 60),
  };
}

function getClientIp(request) {
  const cfIp = request.headers.get("CF-Connecting-IP");
  if (cfIp) return cfIp.trim();
  const forwarded = request.headers.get("X-Forwarded-For");
  if (forwarded) return forwarded.split(",")[0].trim();
  return "unknown";
}

function generateHexToken() {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

async function getRateLimitCount(kv, ip) {
  const raw = await kv.get(`rl:${ip}`);
  const parsed = Number.parseInt(raw || "0", 10);
  return Number.isFinite(parsed) ? parsed : 0;
}

async function incrementRateLimit(kv, ip, windowSeconds) {
  const next = (await getRateLimitCount(kv, ip)) + 1;
  // KV minimum expirationTtl is 60s; windowSeconds is clamped to >= 60 above.
  await kv.put(`rl:${ip}`, String(next), { expirationTtl: windowSeconds });
  return next;
}

export async function handleRedeem(request, env) {
  if (request.method !== "POST") {
    return jsonResponse({ ok: false, error: "method_not_allowed" }, 405, { Allow: "POST" });
  }
  if (!env.CODES_KV) {
    return jsonResponse({ ok: false, error: "service_unconfigured" }, 503);
  }

  const cfg = getReleaseConfig(env);
  const ip = getClientIp(request);

  const errorCount = await getRateLimitCount(env.CODES_KV, ip);
  if (errorCount >= cfg.rateLimitMaxErrors) {
    return jsonResponse(
      { ok: false, error: "rate_limited", retryAfterSeconds: cfg.rateLimitWindowSeconds },
      429,
      { "Retry-After": String(cfg.rateLimitWindowSeconds) }
    );
  }

  let body;
  try {
    body = await request.json();
  } catch {
    return jsonResponse({ ok: false, error: "bad_request" }, 400);
  }

  const code = normalizeCode(body?.code);
  if (!code) {
    await incrementRateLimit(env.CODES_KV, ip, cfg.rateLimitWindowSeconds);
    return jsonResponse({ ok: false, error: "invalid_code" }, 404);
  }

  const record = await env.CODES_KV.get(`code:${code}`, { type: "json" });
  if (!record || record.active === false) {
    await incrementRateLimit(env.CODES_KV, ip, cfg.rateLimitWindowSeconds);
    return jsonResponse({ ok: false, error: "invalid_code" }, 404);
  }

  const downloads = Number(record.downloads || 0);
  const maxDownloads = Number(record.maxDownloads || 5);
  if (downloads >= maxDownloads) {
    return jsonResponse(
      { ok: false, error: "limit_reached", downloadsUsed: downloads, maxDownloads },
      403
    );
  }

  const token = generateHexToken();
  await env.CODES_KV.put(
    `dl:${token}`,
    JSON.stringify({ code, counted: false, createdAt: new Date().toISOString() }),
    { expirationTtl: cfg.tokenTtlSeconds }
  );

  return jsonResponse({
    ok: true,
    downloadUrl: `/api/download/${token}`,
    filename: cfg.filename,
    version: cfg.version,
    sha256: cfg.sha256,
    sizeBytes: cfg.sizeBytes,
    downloadsUsed: downloads,
    downloadsRemaining: Math.max(0, maxDownloads - downloads),
    maxDownloads,
    expiresInSeconds: cfg.tokenTtlSeconds,
  });
}

export async function handleDownload(request, env, token) {
  if (request.method !== "GET" && request.method !== "HEAD") {
    return jsonResponse({ ok: false, error: "method_not_allowed" }, 405, { Allow: "GET, HEAD" });
  }
  if (!env.CODES_KV || !env.RELEASES_BUCKET) {
    return jsonResponse({ ok: false, error: "service_unconfigured" }, 503);
  }
  if (!TOKEN_PATTERN.test(token)) {
    return jsonResponse({ ok: false, error: "invalid_token" }, 400);
  }

  const cfg = getReleaseConfig(env);
  const tokenKey = `dl:${token}`;
  const tokenRecord = await env.CODES_KV.get(tokenKey, { type: "json" });
  if (!tokenRecord || !tokenRecord.code) {
    return jsonResponse({ ok: false, error: "token_expired" }, 410);
  }

  // Count once per issued token on the first GET, so HEAD probes and Range retries
  // inside a single browser download do not burn extra quota.
  if (request.method === "GET" && !tokenRecord.counted) {
    const codeKey = `code:${tokenRecord.code}`;
    const codeRecord = await env.CODES_KV.get(codeKey, { type: "json" });
    if (!codeRecord || codeRecord.active === false) {
      await env.CODES_KV.delete(tokenKey);
      return jsonResponse({ ok: false, error: "invalid_code" }, 403);
    }

    const downloads = Number(codeRecord.downloads || 0);
    const maxDownloads = Number(codeRecord.maxDownloads || 5);
    if (downloads >= maxDownloads) {
      await env.CODES_KV.delete(tokenKey);
      return jsonResponse(
        { ok: false, error: "limit_reached", downloadsUsed: downloads, maxDownloads },
        403
      );
    }

    await env.CODES_KV.put(
      codeKey,
      JSON.stringify({
        ...codeRecord,
        downloads: downloads + 1,
        lastDownloadAt: new Date().toISOString(),
      })
    );
    await env.CODES_KV.put(
      tokenKey,
      JSON.stringify({ ...tokenRecord, counted: true }),
      { expirationTtl: cfg.tokenTtlSeconds }
    );
  }

  const baseHeaders = {
    "Content-Type": "application/octet-stream",
    "Content-Disposition": `attachment; filename="${cfg.filename}"`,
    "Accept-Ranges": "bytes",
    ...SECURITY_HEADERS,
  };

  if (request.method === "HEAD") {
    const headObj = await env.RELEASES_BUCKET.head(cfg.objectKey);
    if (!headObj) {
      return jsonResponse({ ok: false, error: "release_unavailable" }, 503);
    }
    return new Response(null, {
      status: 200,
      headers: {
        ...baseHeaders,
        "Content-Length": String(headObj.size),
        ...(headObj.httpEtag ? { ETag: headObj.httpEtag } : {}),
      },
    });
  }

  const rangeHeader = request.headers.get("Range");
  let parsedRange = null;
  if (rangeHeader) {
    const headObj = await env.RELEASES_BUCKET.head(cfg.objectKey);
    if (!headObj) {
      return jsonResponse({ ok: false, error: "release_unavailable" }, 503);
    }
    parsedRange = parseByteRange(rangeHeader, headObj.size);
    if (parsedRange && parsedRange.invalid) {
      return new Response(null, {
        status: 416,
        headers: { "Content-Range": `bytes */${headObj.size}`, ...SECURITY_HEADERS },
      });
    }
  }

  const getOptions = parsedRange
    ? { range: { offset: parsedRange.start, length: parsedRange.length } }
    : undefined;
  const obj = await env.RELEASES_BUCKET.get(cfg.objectKey, getOptions);
  if (!obj) {
    return jsonResponse({ ok: false, error: "release_unavailable" }, 503);
  }

  if (parsedRange) {
    return new Response(obj.body, {
      status: 206,
      headers: {
        ...baseHeaders,
        "Content-Range": `bytes ${parsedRange.start}-${parsedRange.end}/${obj.size}`,
        "Content-Length": String(parsedRange.length),
        ...(obj.httpEtag ? { ETag: obj.httpEtag } : {}),
      },
    });
  }

  return new Response(obj.body, {
    status: 200,
    headers: {
      ...baseHeaders,
      "Content-Length": String(obj.size),
      ...(obj.httpEtag ? { ETag: obj.httpEtag } : {}),
    },
  });
}

export function handleHealth(env) {
  const cfg = getReleaseConfig(env);
  return jsonResponse({
    ok: true,
    version: cfg.version,
    filename: cfg.filename,
    sha256: cfg.sha256,
    sizeBytes: cfg.sizeBytes,
  });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);

    if (url.pathname === "/api/health") {
      return handleHealth(env);
    }
    if (url.pathname === "/api/redeem") {
      return handleRedeem(request, env);
    }
    if (url.pathname.startsWith("/api/download/")) {
      const token = url.pathname.slice("/api/download/".length);
      return handleDownload(request, env, token);
    }
    if (url.pathname.startsWith("/api/")) {
      return jsonResponse({ ok: false, error: "not_found" }, 404);
    }
    if (env.ASSETS) {
      return env.ASSETS.fetch(request);
    }
    return new Response("Not Found", { status: 404, headers: SECURITY_HEADERS });
  },
};
