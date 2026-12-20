export const SERVICE_NAME = "searchlite-backend";
export const SERVICE_VERSION = "1.1.0";

export const DEFAULTS = {
  autoApprove: true,
  autoDiscover: true,
  serverPassword: "",
  adminToken: "",
  weatherCacheTTLMs: 30 * 60 * 1000,
  // 4.5s per-upstream timeout on serverless so primary + fallback
  // comfortably complete within Netlify Functions' 10s synchronous execution limit.
  weatherUpstreamTimeoutMs: 4500,
  discoverCacheTTLMs: 24 * 60 * 60 * 1000,
  discoverTimeoutMs: 3000,
  discoverRateLimitPerMin: 30,
  wikidataApiURL: "https://www.wikidata.org/w/api.php",
  openMeteoURL: "https://api.open-meteo.com/v1/forecast",
  openMeteoAQURL: "https://air-quality-api.open-meteo.com/v1/air-quality",
  metNorwayURL: "https://api.met.no/weatherapi/locationforecast/2.0/compact",
  weatherUserAgent:
    "SearchLiteBackend/1.1 (+https://github.com/gengyj16/SearchLiteBackend)",
  submitRateLimitPerMin: 10,
};

/**
 * Parses Go-style duration strings (e.g. "30m", "5s", "4.5s", "1h30m", "500ms") into milliseconds.
 * Returns null if the input is empty or invalid.
 */
export function parseDurationMs(raw) {
  if (raw == null) return null;
  const s = String(raw).trim();
  if (!s) return null;

  // Support plain positive number as seconds if someone configures e.g. "1800"
  if (/^\d+(\.\d+)?$/.test(s)) {
    const secs = Number(s);
    return Number.isFinite(secs) && secs > 0 ? Math.round(secs * 1000) : null;
  }

  const unitMs = {
    ns: 1e-6,
    us: 1e-3,
    "µs": 1e-3,
    ms: 1,
    s: 1000,
    m: 60 * 1000,
    h: 60 * 60 * 1000,
  };

  let total = 0;
  let pos = 0;
  const tokenRe = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g;
  let match;
  while ((match = tokenRe.exec(s)) !== null) {
    if (match.index !== pos) return null;
    total += Number(match[1]) * unitMs[match[2]];
    pos = tokenRe.lastIndex;
  }
  if (pos !== s.length || !Number.isFinite(total) || total <= 0) {
    return null;
  }
  return Math.round(total);
}

function parseBool(raw, fallback) {
  if (raw == null) return fallback;
  const v = String(raw).trim().toLowerCase();
  if (!v) return fallback;
  if (["1", "t", "true", "yes"].includes(v)) return true;
  if (["0", "f", "false", "no"].includes(v)) return false;
  return fallback;
}

function parsePositiveInt(raw, fallback) {
  if (raw == null) return fallback;
  const s = String(raw).trim();
  if (!/^\d+$/.test(s)) return fallback;
  const n = Number.parseInt(s, 10);
  return Number.isSafeInteger(n) && n > 0 ? n : fallback;
}

function envString(env, key, fallback) {
  const v = env?.[key];
  if (typeof v === "string" && v.trim() !== "") {
    return v.trim();
  }
  return fallback;
}

export function loadConfig(env = process.env) {
  return {
    autoApprove: parseBool(env?.AUTO_APPROVE, DEFAULTS.autoApprove),
    autoDiscover: parseBool(env?.AUTO_DISCOVER, DEFAULTS.autoDiscover),
    serverPassword: envString(env, "SERVER_PASSWORD", DEFAULTS.serverPassword),
    adminToken: envString(env, "ADMIN_TOKEN", DEFAULTS.adminToken),
    weatherCacheTTLMs:
      parseDurationMs(env?.WEATHER_CACHE_TTL) ?? DEFAULTS.weatherCacheTTLMs,
    weatherUpstreamTimeoutMs:
      parseDurationMs(env?.WEATHER_UPSTREAM_TIMEOUT) ??
      DEFAULTS.weatherUpstreamTimeoutMs,
    discoverCacheTTLMs:
      parseDurationMs(env?.DISCOVER_CACHE_TTL) ?? DEFAULTS.discoverCacheTTLMs,
    discoverTimeoutMs:
      parseDurationMs(env?.DISCOVER_TIMEOUT) ?? DEFAULTS.discoverTimeoutMs,
    discoverRateLimitPerMin: parsePositiveInt(
      env?.DISCOVER_RATE_LIMIT_PER_MIN,
      DEFAULTS.discoverRateLimitPerMin,
    ),
    wikidataApiURL: envString(
      env,
      "WIKIDATA_API_URL",
      DEFAULTS.wikidataApiURL,
    ),
    openMeteoURL: envString(env, "OPEN_METEO_URL", DEFAULTS.openMeteoURL),
    openMeteoAQURL: envString(
      env,
      "OPEN_METEO_AQ_URL",
      DEFAULTS.openMeteoAQURL,
    ),
    metNorwayURL: envString(env, "MET_NORWAY_URL", DEFAULTS.metNorwayURL),
    weatherUserAgent: envString(
      env,
      "WEATHER_USER_AGENT",
      DEFAULTS.weatherUserAgent,
    ),
    submitRateLimitPerMin: parsePositiveInt(
      env?.SUBMIT_RATE_LIMIT_PER_MIN,
      DEFAULTS.submitRateLimitPerMin,
    ),
    version: SERVICE_VERSION,
  };
}
