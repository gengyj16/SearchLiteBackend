import { createHash, timingSafeEqual } from "node:crypto";
import { loadConfig, SERVICE_NAME, SERVICE_VERSION } from "./config.mjs";
import {
  extractDomainCandidate,
  SiteDiscoveryService,
} from "./discover.mjs";
import { clientIP, RateLimiter } from "./ratelimit.mjs";
import {
  DuplicateError,
  NotFoundError,
  SearchLiteStore,
  toCityV2,
  toPublicProvider,
} from "./store.mjs";
import { renderSubmitPage } from "./submit_page.mjs";
import { WeatherService } from "./weather.mjs";

const MAX_BODY_BYTES = 64 * 1024;
const APPROVE_PATH_RE = /^\/api\/v1\/admin\/search-providers\/([^/]+)\/approve$/;
const DELETE_PATH_RE = /^\/api\/v1\/admin\/search-providers\/([^/]+)$/;
const WEATHER_ID_PATH_RE = /^\/api\/v1\/weather\/([^/]+)$/;

function jsonResponse(data, status = 200, extraHeaders = {}) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      "content-type": "application/json; charset=utf-8",
      ...extraHeaders,
    },
  });
}

function errorResponse(status, message) {
  return jsonResponse({ error: message }, status, {
    "cache-control": "no-store",
  });
}

function htmlResponse(html, status = 200) {
  return new Response(html, {
    status,
    headers: {
      "content-type": "text/html; charset=utf-8",
      "cache-control": "no-store",
      "x-content-type-options": "nosniff",
    },
  });
}

function parseLimit(raw, def = 20, max = 100) {
  const s = String(raw ?? "").trim();
  if (!/^-?\d+$/.test(s)) return def;
  const n = Number.parseInt(s, 10);
  if (!Number.isSafeInteger(n) || n <= 0) return def;
  return n > max ? max : n;
}

function parsePositiveId(raw) {
  const s = String(raw ?? "").trim();
  if (!/^\d+$/.test(s)) return null;
  const n = Number.parseInt(s, 10);
  return Number.isSafeInteger(n) && n > 0 ? n : null;
}

function normalizeOptionalIsSafe(v) {
  if (v === null || v === undefined || v === "") return null;
  const n = typeof v === "number" ? v : Number.parseInt(String(v).trim(), 10);
  if (!Number.isFinite(n)) return null;
  return n === 0 ? 0 : 1;
}

function constantTimeTokenMatch(provided, expected) {
  if (!provided || !expected) return false;
  const a = createHash("sha256").update(provided, "utf8").digest();
  const b = createHash("sha256").update(expected, "utf8").digest();
  return timingSafeEqual(a, b);
}

function extractServerPassword(req) {
  const headerPw = req.headers.get("x-server-password")?.trim() ?? "";
  if (headerPw) return headerPw;
  const auth = req.headers.get("authorization")?.trim() ?? "";
  if (auth.length > 7 && auth.slice(0, 7).toLowerCase() === "bearer ") {
    return auth.slice(7).trim();
  }
  return "";
}

function extractAdminToken(req) {
  const auth = req.headers.get("authorization")?.trim() ?? "";
  if (auth.length > 7 && auth.slice(0, 7).toLowerCase() === "bearer ") {
    return auth.slice(7).trim();
  }
  return req.headers.get("x-admin-token")?.trim() ?? "";
}

export function validateProviderInput(rawName, rawURL, rawAliases) {
  const name = String(rawName ?? "").trim();
  if (!name) {
    return { error: "name is required" };
  }
  if ([...name].length > 64) {
    return { error: "name must be at most 64 characters" };
  }

  const providerURL = String(rawURL ?? "").trim();
  if (!providerURL) {
    return { error: "url is required" };
  }
  if (Buffer.byteLength(providerURL, "utf8") > 1024) {
    return { error: "url is too long" };
  }
  const lowerURL = providerURL.toLowerCase();
  if (!lowerURL.startsWith("http://") && !lowerURL.startsWith("https://")) {
    return { error: "url must start with http:// or https://" };
  }
  if (!providerURL.includes("%s")) {
    return { error: "url must contain %s placeholder" };
  }

  try {
    const parsed = new URL(providerURL.replaceAll("%s", "QUERY"));
    if (!parsed.host || (parsed.protocol !== "http:" && parsed.protocol !== "https:")) {
      return { error: "url is not a valid HTTP(S) URL" };
    }
  } catch {
    return { error: "url is not a valid HTTP(S) URL" };
  }

  const aliases = String(rawAliases ?? "").trim();
  if ([...aliases].length > 256) {
    return { error: "aliases must be at most 256 characters" };
  }

  return { name, url: providerURL, aliases };
}

async function readBoundedBytes(req, maxBytes = MAX_BODY_BYTES) {
  const contentLength = req.headers.get("content-length");
  if (contentLength && Number.parseInt(contentLength, 10) > maxBytes) {
    throw new Error("request body too large");
  }
  const buf = await req.arrayBuffer();
  if (buf.byteLength > maxBytes) {
    throw new Error("request body too large");
  }
  return new Uint8Array(buf);
}

async function decodeSubmitInput(req) {
  const ct = (req.headers.get("content-type") ?? "").trim().toLowerCase();

  if (ct.startsWith("application/x-www-form-urlencoded")) {
    const bytes = await readBoundedBytes(req);
    const params = new URLSearchParams(new TextDecoder().decode(bytes));
    return {
      name: params.get("name") ?? "",
      url: params.get("url") ?? "",
      aliases: params.get("aliases") ?? "",
      isSafe: normalizeOptionalIsSafe(params.get("isSafe")),
    };
  }

  if (ct.startsWith("multipart/form-data")) {
    const contentLength = req.headers.get("content-length");
    if (contentLength && Number.parseInt(contentLength, 10) > MAX_BODY_BYTES) {
      throw new Error("request body too large");
    }
    let form;
    try {
      form = await req.formData();
    } catch {
      throw new Error("invalid form body");
    }
    return {
      name: String(form.get("name") ?? ""),
      url: String(form.get("url") ?? ""),
      aliases: String(form.get("aliases") ?? ""),
      isSafe: normalizeOptionalIsSafe(form.get("isSafe")),
    };
  }

  const bytes = await readBoundedBytes(req);
  const text = new TextDecoder().decode(bytes);
  let data;
  try {
    data = JSON.parse(text);
  } catch {
    throw new Error("invalid JSON body");
  }
  if (!data || typeof data !== "object" || Array.isArray(data)) {
    throw new Error("invalid JSON body");
  }
  return {
    name: data.name ?? "",
    url: data.url ?? "",
    aliases: data.aliases ?? "",
    isSafe: normalizeOptionalIsSafe(data.isSafe),
  };
}

function hasMatchingHost(providers, targetHost) {
  const normTarget = String(targetHost ?? "").toLowerCase().replace(/^www\./, "");
  for (const p of providers) {
    try {
      const h = new URL(String(p.url ?? "").replaceAll("%s", "q")).hostname
        .toLowerCase()
        .replace(/^www\./, "");
      if (h === normTarget || h.endsWith(`.${normTarget}`)) {
        return true;
      }
    } catch {
      // ignore invalid url
    }
  }
  return false;
}

export function createHandler(options = {}) {
  const cfg = { ...loadConfig(options.env), ...(options.config ?? {}) };
  const now = options.now ?? (() => Date.now());
  const store = options.store ?? new SearchLiteStore({ now });
  const weather =
    options.weather ??
    new WeatherService({
      store,
      cacheTTLMs: cfg.weatherCacheTTLMs,
      upstreamTimeoutMs: cfg.weatherUpstreamTimeoutMs,
      openMeteoURL: cfg.openMeteoURL,
      openMeteoAQURL: cfg.openMeteoAQURL,
      metNorwayURL: cfg.metNorwayURL,
      userAgent: cfg.weatherUserAgent,
      fetchImpl: options.fetchImpl ?? globalThis.fetch,
      now,
    });
  const discover =
    options.discover !== undefined
      ? options.discover
      : cfg.autoDiscover
        ? new SiteDiscoveryService({
            cacheKV: options.discoverKV,
            fetchImpl: options.fetchImpl ?? globalThis.fetch,
            timeoutMs: cfg.discoverTimeoutMs,
            cacheTTLMs: cfg.discoverCacheTTLMs,
            wikidataApiURL: cfg.wikidataApiURL,
            allowPrivateHosts: Boolean(options.allowPrivateHosts),
            now,
          })
        : null;
  const limiter =
    options.limiter ?? new RateLimiter(cfg.submitRateLimitPerMin, 60_000, now);
  const discoverLimiter =
    options.discoverLimiter ??
    new RateLimiter(cfg.discoverRateLimitPerMin, 60_000, now);

  const protectedHeaders = cfg.serverPassword
    ? { "cache-control": "private, no-store" }
    : {};

  function checkServerPassword(req, method) {
    if (!cfg.serverPassword) return null;
    const provided = extractServerPassword(req);
    if (!constantTimeTokenMatch(provided, cfg.serverPassword)) {
      const headers = {
        "content-type": "application/json; charset=utf-8",
        "cache-control": "no-store",
        "www-authenticate": 'Bearer realm="searchlite-backend"',
      };
      if (method === "HEAD") {
        return new Response(null, { status: 401, headers });
      }
      return new Response(
        JSON.stringify({ error: "invalid or missing server password" }),
        { status: 401, headers },
      );
    }
    return null;
  }

  function checkAdmin(req) {
    if (!cfg.adminToken) {
      return errorResponse(503, "admin API is disabled; configure ADMIN_TOKEN");
    }
    const provided = extractAdminToken(req);
    if (!constantTimeTokenMatch(provided, cfg.adminToken)) {
      return errorResponse(401, "invalid or missing admin token");
    }
    return null;
  }

  return async function handleRequest(req, context = {}) {
    try {
      const url = new URL(req.url);
      const pathname = url.pathname;
      const method = req.method.toUpperCase();

      // GET / HEAD /healthz
      if (pathname === "/healthz") {
        if (method !== "GET" && method !== "HEAD") {
          return errorResponse(405, "method not allowed");
        }
        const pwErr = checkServerPassword(req, method);
        if (pwErr) return pwErr;
        if (method === "HEAD") {
          return new Response(null, {
            status: 200,
            headers: {
              "content-type": "application/json; charset=utf-8",
              ...protectedHeaders,
            },
          });
        }
        return jsonResponse(
          {
            status: "ok",
            service: SERVICE_NAME,
            version: cfg.version || SERVICE_VERSION,
          },
          200,
          protectedHeaders,
        );
      }

      // GET /submit (stays public 200 OK; renders password input when protected)
      if (pathname === "/submit") {
        if (method !== "GET") return errorResponse(405, "method not allowed");
        const html = renderSubmitPage({
          name: url.searchParams.get("name") ?? "",
          url: url.searchParams.get("url") ?? "",
          autoApprove: cfg.autoApprove,
          requirePassword: Boolean(cfg.serverPassword),
        });
        return htmlResponse(html, 200);
      }

      // GET /api/v1/search-providers/discover
      if (pathname === "/api/v1/search-providers/discover") {
        if (method !== "GET") return errorResponse(405, "method not allowed");
        const pwErr = checkServerPassword(req, method);
        if (pwErr) return pwErr;
        if (!cfg.autoDiscover || !discover) {
          return errorResponse(503, "site search auto-discovery is disabled");
        }
        const key = (
          url.searchParams.get("key") ??
          url.searchParams.get("q") ??
          ""
        ).trim();
        if (!key) {
          return errorResponse(400, "key is required");
        }
        if ([...key].length > 128) {
          return errorResponse(400, "key must be at most 128 characters");
        }
        if (!discoverLimiter.allow(clientIP(req, context))) {
          return errorResponse(
            429,
            "rate limit exceeded, please try again later",
          );
        }
        const result = await discover.discover(key);
        return jsonResponse(result, 200, protectedHeaders);
      }

      // GET/POST /api/v1/search-providers
      if (pathname === "/api/v1/search-providers") {
        if (method === "GET") {
          const pwErr = checkServerPassword(req, method);
          if (pwErr) return pwErr;
          const key = url.searchParams.get("key") ?? "";
          const limit = parseLimit(url.searchParams.get("limit"), 20, 100);
          const discoverParam = (url.searchParams.get("discover") ?? "")
            .trim()
            .toLowerCase();
          const discoverAllowed =
            discoverParam !== "0" && discoverParam !== "false";

          const records = await store.searchProviders(key, limit);
          const out = records.map(toPublicProvider);
          const seenUrls = new Set(out.map((p) => p.url.toLowerCase()));

          const trimmedKey = key.trim();
          if (
            discoverAllowed &&
            cfg.autoDiscover &&
            discover &&
            [...trimmedKey].length >= 2 &&
            out.length < limit
          ) {
            const domain = extractDomainCandidate(trimmedKey);
            let shouldDiscover = false;
            if (domain) {
              if (!hasMatchingHost(out, domain.host)) {
                shouldDiscover = true;
              }
            } else if (out.length === 0) {
              shouldDiscover = true;
            }

            if (
              shouldDiscover &&
              discoverLimiter.allow(clientIP(req, context))
            ) {
              const disc = await discover.discover(trimmedKey);
              for (const p of disc.providers ?? []) {
                if (out.length >= limit) break;
                const k = String(p.url ?? "").toLowerCase();
                if (!k || seenUrls.has(k)) continue;
                seenUrls.add(k);
                out.push(toPublicProvider(p));
              }
            }
          }

          return jsonResponse(out, 200, protectedHeaders);
        }

        if (method === "POST") {
          // Auth check MUST run before rate limiter & body parse.
          const pwErr = checkServerPassword(req, method);
          if (pwErr) return pwErr;

          if (!limiter.allow(clientIP(req, context))) {
            return errorResponse(
              429,
              "rate limit exceeded, please try again later",
            );
          }

          let input;
          try {
            input = await decodeSubmitInput(req);
          } catch (err) {
            return errorResponse(400, err.message || "invalid request body");
          }

          const validated = validateProviderInput(
            input.name,
            input.url,
            input.aliases,
          );
          if (validated.error) {
            return errorResponse(400, validated.error);
          }

          const isSafe = input.isSafe === 0 ? 0 : 1;

          try {
            const created = await store.createProvider({
              name: validated.name,
              url: validated.url,
              aliases: validated.aliases,
              isSafe,
              approved: cfg.autoApprove,
            });
            const statusStr = created.approved ? "approved" : "pending";
            const httpCode = created.approved ? 201 : 202;
            return jsonResponse(
              { status: statusStr, provider: created },
              httpCode,
              { "cache-control": cfg.serverPassword ? "private, no-store" : "no-store" },
            );
          } catch (err) {
            if (err instanceof DuplicateError) {
              return errorResponse(409, "search provider already exists");
            }
            return errorResponse(500, "failed to save search provider");
          }
        }

        return errorResponse(405, "method not allowed");
      }

      // Admin: /api/v1/admin/search-providers
      if (pathname === "/api/v1/admin/search-providers") {
        const authErr = checkAdmin(req);
        if (authErr) return authErr;

        if (method === "GET") {
          const status = url.searchParams.get("status") ?? "";
          const providers = await store.listAllProviders(status);
          return jsonResponse(
            { providers, total: providers.length },
            200,
            { "cache-control": "no-store" },
          );
        }

        if (method === "POST") {
          let body;
          try {
            const bytes = await readBoundedBytes(req);
            body = JSON.parse(new TextDecoder().decode(bytes));
            if (!body || typeof body !== "object" || Array.isArray(body)) {
              throw new Error("invalid JSON body");
            }
          } catch {
            return errorResponse(400, "invalid JSON body");
          }

          const rawId = Number(body.id);
          const action = String(body.action ?? "").trim().toLowerCase();
          const hasNameOrUrl =
            String(body.name ?? "").trim() !== "" ||
            String(body.url ?? "").trim() !== "";

          if (
            Number.isSafeInteger(rawId) &&
            rawId > 0 &&
            (action === "approve" || !hasNameOrUrl)
          ) {
            try {
              const updated = await store.approveProvider(
                rawId,
                normalizeOptionalIsSafe(body.isSafe),
              );
              return jsonResponse(
                { status: "approved", provider: updated },
                200,
                { "cache-control": "no-store" },
              );
            } catch (err) {
              if (err instanceof NotFoundError) {
                return errorResponse(404, "search provider not found");
              }
              return errorResponse(500, "failed to approve search provider");
            }
          }

          const validated = validateProviderInput(
            body.name,
            body.url,
            body.aliases,
          );
          if (validated.error) {
            return errorResponse(400, validated.error);
          }
          const isSafe = normalizeOptionalIsSafe(body.isSafe) === 0 ? 0 : 1;

          try {
            const created = await store.createProvider({
              name: validated.name,
              url: validated.url,
              aliases: validated.aliases,
              isSafe,
              approved: true,
            });
            return jsonResponse(
              { status: "approved", provider: created },
              201,
              { "cache-control": "no-store" },
            );
          } catch (err) {
            if (err instanceof DuplicateError) {
              return errorResponse(409, "search provider already exists");
            }
            return errorResponse(500, "failed to create search provider");
          }
        }

        if (method === "DELETE") {
          const id = parsePositiveId(url.searchParams.get("id"));
          if (!id) return errorResponse(400, "invalid provider id");
          try {
            await store.deleteProvider(id);
            return jsonResponse(
              { status: "deleted", id },
              200,
              { "cache-control": "no-store" },
            );
          } catch (err) {
            if (err instanceof NotFoundError) {
              return errorResponse(404, "search provider not found");
            }
            return errorResponse(500, "failed to delete search provider");
          }
        }

        return errorResponse(405, "method not allowed");
      }

      // Admin: POST /api/v1/admin/search-providers/{id}/approve
      const approveMatch = pathname.match(APPROVE_PATH_RE);
      if (approveMatch) {
        const authErr = checkAdmin(req);
        if (authErr) return authErr;
        if (method !== "POST") return errorResponse(405, "method not allowed");

        const id = parsePositiveId(decodeURIComponent(approveMatch[1]));
        if (!id) return errorResponse(400, "invalid provider id");

        let isSafe = null;
        try {
          const bytes = await readBoundedBytes(req, 4 * 1024);
          if (bytes.byteLength > 0) {
            const body = JSON.parse(new TextDecoder().decode(bytes));
            if (body && typeof body === "object") {
              isSafe = normalizeOptionalIsSafe(body.isSafe);
            }
          }
        } catch {
          // Optional body; ignore malformed/empty body just like Go handler.
        }

        try {
          const updated = await store.approveProvider(id, isSafe);
          return jsonResponse(
            { status: "approved", provider: updated },
            200,
            { "cache-control": "no-store" },
          );
        } catch (err) {
          if (err instanceof NotFoundError) {
            return errorResponse(404, "search provider not found");
          }
          return errorResponse(500, "failed to approve search provider");
        }
      }

      // Admin: DELETE /api/v1/admin/search-providers/{id}
      const deleteMatch = pathname.match(DELETE_PATH_RE);
      if (deleteMatch) {
        const authErr = checkAdmin(req);
        if (authErr) return authErr;
        if (method !== "DELETE") return errorResponse(405, "method not allowed");

        const id = parsePositiveId(decodeURIComponent(deleteMatch[1]));
        if (!id) return errorResponse(400, "invalid provider id");

        try {
          await store.deleteProvider(id);
          return jsonResponse(
            { status: "deleted", id },
            200,
            { "cache-control": "no-store" },
          );
        } catch (err) {
          if (err instanceof NotFoundError) {
            return errorResponse(404, "search provider not found");
          }
          return errorResponse(500, "failed to delete search provider");
        }
      }

      // GET /api/v1/cities
      if (pathname === "/api/v1/cities") {
        if (method !== "GET") return errorResponse(405, "method not allowed");
        const pwErr = checkServerPassword(req, method);
        if (pwErr) return pwErr;
        const key = url.searchParams.get("key") ?? "";
        const limit = parseLimit(url.searchParams.get("limit"), 20, 100);
        const cities = store.searchCities(key, limit);
        return jsonResponse(cities.map(toCityV2), 200, protectedHeaders);
      }

      // GET /api/v1/weather
      if (pathname === "/api/v1/weather") {
        if (method !== "GET") return errorResponse(405, "method not allowed");
        const pwErr = checkServerPassword(req, method);
        if (pwErr) return pwErr;
        const key = url.searchParams.get("key") ?? "";
        try {
          const payload = await weather.fetchByKey(key);
          return jsonResponse(payload, 200, protectedHeaders);
        } catch {
          return jsonResponse({ status: -1 }, 200, {
            "cache-control": cfg.serverPassword ? "private, no-store" : "no-store",
          });
        }
      }

      // GET /api/v1/weather/{cityId}
      const weatherIdMatch = pathname.match(WEATHER_ID_PATH_RE);
      if (weatherIdMatch) {
        if (method !== "GET") return errorResponse(405, "method not allowed");
        const pwErr = checkServerPassword(req, method);
        if (pwErr) return pwErr;
        const cityID = decodeURIComponent(weatherIdMatch[1]).trim();
        try {
          const payload = await weather.fetchById(cityID);
          return jsonResponse(payload, 200, protectedHeaders);
        } catch {
          return jsonResponse({ status: -1 }, 200, {
            "cache-control": cfg.serverPassword ? "private, no-store" : "no-store",
          });
        }
      }

      return errorResponse(404, "not found");
    } catch {
      return errorResponse(500, "internal server error");
    }
  };
}
