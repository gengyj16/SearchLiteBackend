import { lookup as dnsLookup } from "node:dns/promises";
import { isIP } from "node:net";
import { NetlifyBlobsKV } from "./store.mjs";

const MAX_HTML_BYTES = 256 * 1024;
const MAX_XML_BYTES = 64 * 1024;
const MAX_REDIRECTS = 3;
const MAX_CANDIDATE_SITES = 2;
const DISCOVER_CACHE_PREFIX = "discover_v1:";

const DOMAIN_LIKE_RE =
  /^(?:https?:\/\/)?([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+)(?::\d{1,5})?(?:\/[^\s]*)?$/i;
const ASCII_BRAND_RE = /^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$/i;
const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf\uf900-\ufaff]/;

const BLOCKED_TLDS = new Set(["local", "localhost", "internal", "onion", "lan", "home", "arpa", "invalid", "test"]);
const SEARCH_PARAM_NAMES = new Set([
  "q",
  "s",
  "wd",
  "word",
  "query",
  "keyword",
  "keywords",
  "search",
  "search_query",
  "searchword",
  "search_text",
  "k",
  "key",
  "term",
  "text",
  "kw",
  "wd0",
]);
const SKIP_HIDDEN_NAMES = new Set([
  "csrf",
  "csrf_token",
  "csrftoken",
  "_csrf",
  "_token",
  "token",
  "authenticity_token",
  "nonce",
  "__requestverificationtoken",
]);

function decodeHtmlEntities(str) {
  if (!str) return "";
  return String(str)
    .replace(/&amp;/gi, "&")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&#39;|&apos;/gi, "'")
    .replace(/&#x([0-9a-f]+);/gi, (_, hex) => {
      const cp = Number.parseInt(hex, 16);
      return Number.isFinite(cp) && cp > 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : "";
    })
    .replace(/&#(\d+);/g, (_, dec) => {
      const cp = Number.parseInt(dec, 10);
      return Number.isFinite(cp) && cp > 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : "";
    });
}

function normalizeSpace(str) {
  return String(str ?? "").replace(/\s+/g, " ").trim();
}

export function isPrivateOrReservedIP(ip) {
  const clean = String(ip ?? "").trim().replace(/^\[|\]$/g, "").toLowerCase();
  const family = isIP(clean);
  if (family === 4) {
    const parts = clean.split(".").map((p) => Number.parseInt(p, 10));
    if (parts.length !== 4 || parts.some((p) => !Number.isInteger(p) || p < 0 || p > 255)) {
      return true;
    }
    const [a, b, c] = parts;
    if (a === 0 || a === 10 || a === 127) return true;
    if (a === 100 && b >= 64 && b <= 127) return true; // CGNAT 100.64.0.0/10
    if (a === 169 && b === 254) return true; // link-local / metadata
    if (a === 172 && b >= 16 && b <= 31) return true;
    if (a === 192 && b === 168) return true;
    if (a === 192 && b === 0 && (c === 0 || c === 2)) return true;
    if (a === 198 && (b === 18 || b === 19)) return true;
    if (a === 198 && b === 51 && c === 100) return true;
    if (a === 203 && b === 0 && c === 113) return true;
    if (a >= 224) return true; // multicast & reserved
    return false;
  }
  if (family === 6) {
    if (clean === "::" || clean === "::1") return true;
    if (clean.startsWith("::ffff:")) {
      const mapped = clean.slice(7);
      if (isIP(mapped) === 4) return isPrivateOrReservedIP(mapped);
      return true;
    }
    if (clean.startsWith("fc") || clean.startsWith("fd")) return true; // ULA fc00::/7
    if (/^fe[89ab]/.test(clean)) return true; // link-local fe80::/10
    if (clean.startsWith("ff")) return true; // multicast
    if (clean.startsWith("2001:db8:")) return true; // documentation
    return false;
  }
  return false;
}

export function isSafePublicUrl(rawUrl, { allowPrivateHosts = false } = {}) {
  let u;
  try {
    u = new URL(rawUrl);
  } catch {
    return false;
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return false;
  if (u.username || u.password) return false;
  const host = u.hostname.toLowerCase().replace(/\.$/, "");
  if (!host) return false;

  if (allowPrivateHosts) return true;

  if (host === "localhost" || host.endsWith(".localhost")) return false;
  const ipHost = host.replace(/^\[|\]$/g, "");
  if (isIP(ipHost)) {
    return !isPrivateOrReservedIP(ipHost);
  }

  const labels = host.split(".");
  if (labels.length < 2) return false;
  const tld = labels[labels.length - 1];
  if (!/^[a-z]{2,24}$/.test(tld) && !/^xn--[a-z0-9-]{2,}$/.test(tld)) {
    return false;
  }
  if (BLOCKED_TLDS.has(tld)) return false;

  if (u.port && u.port !== "80" && u.port !== "443") return false;
  return true;
}

export function extractDomainCandidate(rawQuery) {
  const q = String(rawQuery ?? "").trim();
  if (!q || /\s/.test(q)) return null;
  const m = q.match(DOMAIN_LIKE_RE);
  if (!m) return null;

  const candidateUrl = /^https?:\/\//i.test(q) ? q : `https://${q}`;
  let u;
  try {
    u = new URL(candidateUrl);
  } catch {
    return null;
  }
  const host = u.hostname.toLowerCase().replace(/\.$/, "");
  const labels = host.split(".");
  if (labels.length < 2) return null;
  const tld = labels[labels.length - 1];
  if (!/^[a-z]{2,24}$/.test(tld) && !/^xn--[a-z0-9-]{2,}$/.test(tld)) {
    return null;
  }
  if (BLOCKED_TLDS.has(tld)) return null;
  return {
    host,
    url: u.toString(),
  };
}

function parseAttributes(tagText) {
  const attrs = {};
  const attrRe = /([a-zA-Z_:][a-zA-Z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
  // Skip the tag name itself
  const spaceIdx = tagText.search(/\s/);
  if (spaceIdx === -1) return attrs;
  const body = tagText.slice(spaceIdx);
  let m;
  while ((m = attrRe.exec(body)) !== null) {
    const key = m[1].toLowerCase();
    const val = m[2] ?? m[3] ?? m[4] ?? "";
    attrs[key] = decodeHtmlEntities(val).trim();
  }
  return attrs;
}

function cleanSiteName(raw, fallbackHost) {
  let name = normalizeSpace(decodeHtmlEntities(raw ?? ""));
  if (name) {
    // Strip common title suffixes like "Foo - Official Website" or "Foo | Home"
    const sepRe = /\s+(?:[-–—|·•»:]|::)\s+/;
    const parts = name.split(sepRe).map((s) => s.trim()).filter(Boolean);
    if (parts.length > 1) {
      // Pick the shortest meaningful leading segment if the full title is verbose
      if ([...name].length > 24 && [...parts[0]].length >= 2) {
        name = parts[0];
      }
    }
    if ([...name].length > 48) {
      name = [...name].slice(0, 48).join("").trim();
    }
  }
  if (name) return name;
  return String(fallbackHost ?? "").replace(/^www\./i, "");
}

function extractHtmlSiteName(html, fallbackHost) {
  const metaRe = /<meta\b[^>]*>/gi;
  let ogSiteName = "";
  let appName = "";
  let m;
  while ((m = metaRe.exec(html)) !== null) {
    const attrs = parseAttributes(m[0]);
    const prop = (attrs.property || attrs.name || "").toLowerCase();
    const content = attrs.content || "";
    if (!content) continue;
    if (prop === "og:site_name" && !ogSiteName) ogSiteName = content;
    if (prop === "application-name" && !appName) appName = content;
  }
  if (ogSiteName) return cleanSiteName(ogSiteName, fallbackHost);
  if (appName) return cleanSiteName(appName, fallbackHost);

  const titleMatch = html.match(/<title\b[^>]*>([\s\S]*?)<\/title>/i);
  if (titleMatch && titleMatch[1]) {
    return cleanSiteName(titleMatch[1], fallbackHost);
  }
  return cleanSiteName("", fallbackHost);
}

export function extractOpenSearchLinks(html, baseUrl) {
  const results = [];
  const linkRe = /<link\b[^>]*>/gi;
  let m;
  while ((m = linkRe.exec(html)) !== null) {
    const attrs = parseAttributes(m[0]);
    const rel = (attrs.rel || "").toLowerCase().split(/\s+/);
    const type = (attrs.type || "").toLowerCase();
    if (!attrs.href) continue;
    if (
      type.includes("application/opensearchdescription+xml") ||
      (rel.includes("search") && type.includes("opensearch"))
    ) {
      try {
        const resolved = new URL(attrs.href, baseUrl).toString();
        results.push({ href: resolved, title: attrs.title || "" });
      } catch {
        // ignore invalid href
      }
    }
  }
  return results;
}

export function normalizeTemplateToSearchLiteUrl(rawTemplate, baseUrl, extraParams = []) {
  if (!rawTemplate) return null;
  let tpl = decodeHtmlEntities(rawTemplate).trim();
  if (!tpl) return null;

  const SENTINEL = "SEARCHLITE_PLACEHOLDER_TOKEN";
  let replaced = false;

  // Replace OpenSearch {searchTerms} / {searchTerms?}
  tpl = tpl.replace(/\{(?:[a-z0-9_.-]+:)?searchTerms\??\}/gi, () => {
    replaced = true;
    return SENTINEL;
  });

  // Replace Schema.org / common templates like {search_term_string}, {query}, {q}, {keyword}
  if (!replaced) {
    tpl = tpl.replace(
      /\{(?:search_term_string|search_term|searchTerm|query|q|keyword|keywords|term|terms|input)\??\}/gi,
      () => {
        replaced = true;
        return SENTINEL;
      },
    );
  }

  // Handle extra <Param name="..." value="..."/> from OpenSearch XML
  let extraApplied = false;
  const parsedParams = [];
  for (const p of extraParams) {
    if (!p || !p.name) continue;
    let val = String(p.value ?? "");
    if (/\{(?:[a-z0-9_.-]+:)?searchTerms\??\}/i.test(val)) {
      val = val.replace(/\{(?:[a-z0-9_.-]+:)?searchTerms\??\}/gi, SENTINEL);
      replaced = true;
      extraApplied = true;
    } else if (/^\{[^}]+\?\}$/.test(val.trim())) {
      // Optional unused OpenSearch parameter
      continue;
    }
    parsedParams.push([p.name, val]);
  }

  if (!replaced) return null;

  // Remove optional OpenSearch query parameters like &foo={bar?} or ?foo={bar?}
  tpl = tpl
    .replace(/([?&])[^=&#?]+=\{[^}]+\?\}/g, "$1")
    .replace(/\?&+/, "?")
    .replace(/&&+/g, "&")
    .replace(/[?&]+$/, "");
  // Strip any remaining optional placeholders in path/fragment
  tpl = tpl.replace(/\{[^}]+\?\}/g, "");
  // Reject templates with unresolved mandatory placeholders like {language}
  if (/\{[^}]+\}/.test(tpl)) return null;

  let u;
  try {
    u = new URL(tpl, baseUrl);
  } catch {
    return null;
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return null;
  if (!u.host) return null;

  if (parsedParams.length > 0 && extraApplied) {
    for (const [k, v] of parsedParams) {
      u.searchParams.set(k, v);
    }
  }

  const finalUrl = u.toString().replaceAll(SENTINEL, "%s");
  if (!finalUrl.includes("%s")) return null;
  if (Buffer.byteLength(finalUrl, "utf8") > 1024) return null;
  return finalUrl;
}

export function parseOpenSearchXml(xml, baseUrl, fallbackName = "") {
  if (!xml || !/<OpenSearchDescription\b/i.test(xml)) return null;

  const shortNameMatch = xml.match(/<ShortName\b[^>]*>([\s\S]*?)<\/ShortName>/i);
  const longNameMatch = xml.match(/<LongName\b[^>]*>([\s\S]*?)<\/LongName>/i);
  const rawName = shortNameMatch?.[1] || longNameMatch?.[1] || fallbackName;

  const candidates = [];
  // Match both self-closing <Url .../> and paired <Url ...>...</Url>
  const urlTagRe = /<Url\b([^>]*?)(?:\/>|>([\s\S]*?)<\/Url>)/gi;
  let m;
  while ((m = urlTagRe.exec(xml)) !== null) {
    const attrs = parseAttributes(`<Url ${m[1]}>`);
    const inner = m[2] || "";
    const type = (attrs.type || "text/html").toLowerCase().split(";")[0].trim();
    const method = (attrs.method || "get").toLowerCase();
    const rel = (attrs.rel || "results").toLowerCase();

    if (method !== "get") continue;
    if (rel && rel !== "results" && rel !== "self") {
      if (rel === "suggestions") continue;
    }
    if (
      type &&
      type !== "text/html" &&
      type !== "application/xhtml+xml"
    ) {
      continue;
    }
    if (!attrs.template) continue;

    const params = [];
    if (inner) {
      const paramRe = /<Param\b[^>]*>/gi;
      let pm;
      while ((pm = paramRe.exec(inner)) !== null) {
        const pAttrs = parseAttributes(pm[0]);
        if (pAttrs.name) {
          params.push({ name: pAttrs.name, value: pAttrs.value ?? "" });
        }
      }
    }

    const normalized = normalizeTemplateToSearchLiteUrl(
      attrs.template,
      baseUrl,
      params,
    );
    if (normalized) {
      const score = type === "text/html" ? 2 : 1;
      candidates.push({ url: normalized, score });
    }
  }

  if (candidates.length === 0) return null;
  candidates.sort((a, b) => b.score - a.score);

  let host = "";
  try {
    host = new URL(candidates[0].url.replaceAll("%s", "q")).hostname;
  } catch {
    // ignore
  }
  return {
    name: cleanSiteName(rawName, host),
    url: candidates[0].url,
    isSafe: 1,
    source: "opensearch",
  };
}

function collectSearchActions(node, out) {
  if (!node || typeof node !== "object") return;
  if (Array.isArray(node)) {
    for (const item of node) collectSearchActions(item, out);
    return;
  }
  const typeVal = node["@type"];
  const types = Array.isArray(typeVal) ? typeVal : typeVal ? [typeVal] : [];
  if (types.some((t) => String(t).toLowerCase() === "searchaction")) {
    out.push(node);
  }
  if (node.potentialAction) collectSearchActions(node.potentialAction, out);
  if (node["@graph"]) collectSearchActions(node["@graph"], out);
}

export function extractJsonLdSearchProvider(html, baseUrl, fallbackName = "") {
  const scriptRe =
    /<script\b[^>]*type\s*=\s*["']?application\/ld\+json["']?[^>]*>([\s\S]*?)<\/script>/gi;
  let m;
  while ((m = scriptRe.exec(html)) !== null) {
    let parsed;
    try {
      parsed = JSON.parse(m[1].trim());
    } catch {
      continue;
    }

    let siteName = "";
    const topNodes = Array.isArray(parsed)
      ? parsed
      : Array.isArray(parsed?.["@graph"])
        ? parsed["@graph"]
        : [parsed];
    for (const n of topNodes) {
      if (n && typeof n === "object" && typeof n.name === "string" && n.name.trim()) {
        const t = Array.isArray(n["@type"]) ? n["@type"].join(",") : String(n["@type"] ?? "");
        if (/website/i.test(t)) {
          siteName = n.name.trim();
          break;
        }
      }
    }

    const actions = [];
    collectSearchActions(parsed, actions);
    for (const action of actions) {
      const targets = Array.isArray(action.target) ? action.target : [action.target];
      let queryInputName = "";
      if (typeof action["query-input"] === "string") {
        const nm = action["query-input"].match(/\bname\s*=\s*([a-zA-Z0-9_-]+)/i);
        if (nm) queryInputName = nm[1];
      } else if (
        action["query-input"] &&
        typeof action["query-input"] === "object" &&
        typeof action["query-input"].valueName === "string"
      ) {
        queryInputName = action["query-input"].valueName.trim();
      }

      for (const target of targets) {
        let tpl = "";
        if (typeof target === "string") {
          tpl = target;
        } else if (target && typeof target === "object") {
          tpl = target.urlTemplate || target.url || "";
        }
        if (!tpl) continue;
        if (queryInputName) {
          tpl = tpl.replaceAll(`{${queryInputName}}`, "{searchTerms}");
        }
        const normalized = normalizeTemplateToSearchLiteUrl(tpl, baseUrl);
        if (normalized) {
          let host = "";
          try {
            host = new URL(normalized.replaceAll("%s", "q")).hostname;
          } catch {
            // ignore
          }
          return {
            name: cleanSiteName(siteName || fallbackName, host),
            url: normalized,
            isSafe: 1,
            source: "jsonld",
          };
        }
      }
    }
  }
  return null;
}

export function extractHtmlFormSearchProvider(html, baseUrl, fallbackName = "") {
  const formRe = /<form\b([^>]*)>([\s\S]*?)<\/form>/gi;
  let best = null;
  let m;
  while ((m = formRe.exec(html)) !== null) {
    const formAttrs = parseAttributes(`<form ${m[1]}>`);
    const method = (formAttrs.method || "get").toLowerCase();
    if (method !== "get") continue;

    const actionRaw = formAttrs.action ?? "";
    // Skip javascript: or empty-hash forms
    if (/^\s*javascript:/i.test(actionRaw)) continue;

    const formHint = `${formAttrs.role || ""} ${formAttrs.id || ""} ${formAttrs.class || ""} ${actionRaw}`.toLowerCase();
    const isSearchFormHint =
      (formAttrs.role || "").toLowerCase() === "search" ||
      /(?:^|[^a-z])(search|find|query|lookup)(?:$|[^a-z])/.test(formHint);

    const inner = m[2];
    const inputRe = /<input\b[^>]*>/gi;
    const hiddenInputs = [];
    let chosenInput = null;
    let chosenScore = 0;

    let im;
    while ((im = inputRe.exec(inner)) !== null) {
      const ia = parseAttributes(im[0]);
      const name = (ia.name || "").trim();
      if (!name) continue;
      const type = (ia.type || "text").toLowerCase();

      if (type === "hidden") {
        if (!SKIP_HIDDEN_NAMES.has(name.toLowerCase())) {
          hiddenInputs.push([name, ia.value ?? ""]);
        }
        continue;
      }
      if (
        type !== "search" &&
        type !== "text" &&
        type !== ""
      ) {
        continue;
      }

      const lowerName = name.toLowerCase();
      let score = 0;
      if (type === "search") {
        score = 100;
      } else if (isSearchFormHint && SEARCH_PARAM_NAMES.has(lowerName)) {
        score = 90;
      } else if (isSearchFormHint) {
        score = 70;
      } else if (SEARCH_PARAM_NAMES.has(lowerName)) {
        const placeholder = (ia.placeholder || ia["aria-label"] || "").toLowerCase();
        const inputHint = `${ia.id || ""} ${ia.class || ""} ${placeholder}`.toLowerCase();
        if (/(search|搜索|查找|检索|找|query|find)/.test(inputHint) || actionRaw.toLowerCase().includes("search")) {
          score = 80;
        }
      }

      if (score > chosenScore) {
        chosenScore = score;
        chosenInput = name;
      }
    }

    if (!chosenInput || chosenScore <= 0) continue;

    let actionUrl;
    try {
      actionUrl = new URL(actionRaw || baseUrl, baseUrl);
    } catch {
      continue;
    }
    if (actionUrl.protocol !== "http:" && actionUrl.protocol !== "https:") continue;

    const SENTINEL = "SEARCHLITE_PLACEHOLDER_TOKEN";
    for (const [hk, hv] of hiddenInputs) {
      if (hk !== chosenInput && !actionUrl.searchParams.has(hk)) {
        actionUrl.searchParams.set(hk, hv);
      }
    }
    actionUrl.searchParams.set(chosenInput, SENTINEL);

    const finalUrl = actionUrl.toString().replaceAll(SENTINEL, "%s");
    if (!finalUrl.includes("%s") || Buffer.byteLength(finalUrl, "utf8") > 1024) {
      continue;
    }

    // Prefer forms with an explicit search action path
    let totalScore = chosenScore;
    if (actionUrl.pathname && actionUrl.pathname !== "/") totalScore += 10;

    if (!best || totalScore > best.score) {
      best = {
        score: totalScore,
        provider: {
          name: cleanSiteName(fallbackName, actionUrl.hostname),
          url: finalUrl,
          isSafe: 1,
          source: "form",
        },
      };
    }
  }

  return best ? best.provider : null;
}

async function readBoundedText(response, maxBytes) {
  if (!response.body) {
    const text = await response.text();
    return text.slice(0, maxBytes);
  }
  const reader = response.body.getReader();
  const chunks = [];
  let total = 0;
  try {
    while (total < maxBytes) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value) continue;
      const remaining = maxBytes - total;
      if (value.byteLength > remaining) {
        chunks.push(value.subarray(0, remaining));
        total += remaining;
        await reader.cancel().catch(() => {});
        break;
      }
      chunks.push(value);
      total += value.byteLength;
    }
  } finally {
    reader.releaseLock();
  }
  const merged = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return new TextDecoder("utf-8", { fatal: false }).decode(merged);
}

export class SiteDiscoveryService {
  constructor({
    cacheKV,
    fetchImpl = globalThis.fetch,
    timeoutMs = 3000,
    cacheTTLMs = 24 * 60 * 60 * 1000,
    negativeCacheTTLMs = 10 * 60 * 1000,
    userAgent = "Mozilla/5.0 (compatible; SearchLiteBackend/1.1; +https://github.com/gengyj16/SearchLiteBackend)",
    wikidataApiURL = "https://www.wikidata.org/w/api.php",
    allowPrivateHosts = false,
    skipDnsCheck = false,
    now = () => Date.now(),
  } = {}) {
    this.cacheKV =
      cacheKV ??
      new NetlifyBlobsKV("searchlite-discovery", { consistency: "eventual" });
    this.fetchImpl = fetchImpl;
    this.timeoutMs = timeoutMs;
    this.cacheTTLMs = cacheTTLMs;
    this.negativeCacheTTLMs = negativeCacheTTLMs;
    this.userAgent = userAgent;
    this.wikidataApiURL = wikidataApiURL;
    this.allowPrivateHosts = allowPrivateHosts;
    this.skipDnsCheck = skipDnsCheck || fetchImpl !== globalThis.fetch;
    this.now = now;
    this.memCache = new Map();
  }

  async _ensureSafeHost(rawUrl) {
    if (!isSafePublicUrl(rawUrl, { allowPrivateHosts: this.allowPrivateHosts })) {
      return false;
    }
    if (this.allowPrivateHosts || this.skipDnsCheck) {
      return true;
    }
    try {
      const host = new URL(rawUrl).hostname.replace(/^\[|\]$/g, "");
      if (isIP(host)) return !isPrivateOrReservedIP(host);
      const records = await dnsLookup(host, { all: true });
      if (!records || records.length === 0) return false;
      return records.every((r) => !isPrivateOrReservedIP(r.address));
    } catch {
      return false;
    }
  }

  async _safeFetchText(rawUrl, { accept, maxBytes }) {
    let currentUrl = rawUrl;
    for (let hop = 0; hop <= MAX_REDIRECTS; hop++) {
      const ok = await this._ensureSafeHost(currentUrl);
      if (!ok) {
        throw new Error("blocked unsafe host");
      }

      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), this.timeoutMs);
      let resp;
      try {
        resp = await this.fetchImpl(currentUrl, {
          method: "GET",
          redirect: "manual",
          signal: controller.signal,
          headers: {
            "user-agent": this.userAgent,
            accept,
          },
        });
      } finally {
        clearTimeout(timer);
      }

      if (resp.status >= 300 && resp.status < 400) {
        const loc = resp.headers.get("location");
        if (!loc) throw new Error("redirect without location");
        currentUrl = new URL(loc, currentUrl).toString();
        continue;
      }

      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status}`);
      }

      const text = await readBoundedText(resp, maxBytes);
      return {
        finalUrl: resp.url || currentUrl,
        contentType: (resp.headers.get("content-type") || "").toLowerCase(),
        text,
      };
    }
    throw new Error("too many redirects");
  }

  async _getCache(key) {
    const cacheKey = `${DISCOVER_CACHE_PREFIX}${key}`;
    const mem = this.memCache.get(cacheKey);
    const nowMs = this.now();
    if (mem) {
      const ttl = mem.providers.length > 0 ? this.cacheTTLMs : this.negativeCacheTTLMs;
      if (nowMs - mem.updatedAt < ttl) {
        return mem.providers;
      }
      this.memCache.delete(cacheKey);
    }

    try {
      const res = await this.cacheKV.getWithMeta(cacheKey);
      if (res?.data && Array.isArray(res.data.providers) && typeof res.data.updatedAt === "number") {
        const ttl =
          res.data.providers.length > 0 ? this.cacheTTLMs : this.negativeCacheTTLMs;
        if (nowMs - res.data.updatedAt < ttl) {
          this.memCache.set(cacheKey, res.data);
          return res.data.providers;
        }
      }
    } catch {
      // ignore cache errors
    }
    return null;
  }

  async _putCache(key, providers) {
    const cacheKey = `${DISCOVER_CACHE_PREFIX}${key}`;
    const entry = { providers, updatedAt: this.now() };
    this.memCache.set(cacheKey, entry);
    if (this.memCache.size > 512) {
      const firstKey = this.memCache.keys().next().value;
      if (firstKey !== undefined) this.memCache.delete(firstKey);
    }
    try {
      await this.cacheKV.setJSON(cacheKey, entry);
    } catch {
      // ignore cache write errors
    }
  }

  async probeSite(siteUrl, hintName = "") {
    let page;
    try {
      page = await this._safeFetchText(siteUrl, {
        accept: "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1",
        maxBytes: MAX_HTML_BYTES,
      });
    } catch {
      page = null;
    }

    if (page && page.text) {
      const finalUrl = page.finalUrl || siteUrl;
      let fallbackHost = "";
      try {
        fallbackHost = new URL(finalUrl).hostname;
      } catch {
        // ignore
      }
      const pageSiteName = extractHtmlSiteName(page.text, fallbackHost) || hintName;

      // Layer 1: OpenSearch <link rel="search" ...>
      const osLinks = extractOpenSearchLinks(page.text, finalUrl);
      for (const link of osLinks.slice(0, 2)) {
        try {
          const xmlRes = await this._safeFetchText(link.href, {
            accept: "application/opensearchdescription+xml, application/xml, text/xml, */*;q=0.1",
            maxBytes: MAX_XML_BYTES,
          });
          const parsed = parseOpenSearchXml(
            xmlRes.text,
            xmlRes.finalUrl || link.href,
            link.title || pageSiteName,
          );
          if (parsed) {
            return { ...parsed, siteUrl: finalUrl };
          }
        } catch {
          // try next link or next layer
        }
      }

      // Layer 2: JSON-LD schema.org SearchAction
      const jsonLd = extractJsonLdSearchProvider(page.text, finalUrl, pageSiteName);
      if (jsonLd) {
        return { ...jsonLd, siteUrl: finalUrl };
      }

      // Layer 3: HTML <form> search input
      const formProvider = extractHtmlFormSearchProvider(page.text, finalUrl, pageSiteName);
      if (formProvider) {
        return { ...formProvider, siteUrl: finalUrl };
      }
    }

    // Layer 4: Well-known /opensearch.xml
    try {
      const origin = new URL(siteUrl).origin;
      const osUrl = `${origin}/opensearch.xml`;
      const xmlRes = await this._safeFetchText(osUrl, {
        accept: "application/opensearchdescription+xml, application/xml, text/xml, */*;q=0.1",
        maxBytes: MAX_XML_BYTES,
      });
      const parsed = parseOpenSearchXml(xmlRes.text, xmlRes.finalUrl || osUrl, hintName);
      if (parsed) {
        return { ...parsed, siteUrl: origin };
      }
    } catch {
      // ignore
    }

    return null;
  }

  async _resolveSitesViaWikidata(keyword) {
    if (!this.wikidataApiURL) return [];
    const lang = CJK_RE.test(keyword) ? "zh" : "en";
    const searchUrl =
      `${this.wikidataApiURL}?action=wbsearchentities&search=${encodeURIComponent(keyword)}` +
      `&language=${lang}&uselang=${lang}&type=item&limit=4&format=json`;

    let searchData;
    try {
      const res = await this._safeFetchText(searchUrl, {
        accept: "application/json",
        maxBytes: MAX_XML_BYTES,
      });
      searchData = JSON.parse(res.text);
    } catch {
      return [];
    }

    const ids = (searchData?.search ?? [])
      .map((item) => item?.id)
      .filter((id) => typeof id === "string" && /^Q\d+$/.test(id));
    if (ids.length === 0) return [];

    const entitiesUrl =
      `${this.wikidataApiURL}?action=wbgetentities&ids=${encodeURIComponent(ids.join("|"))}` +
      `&props=claims|labels&languages=zh|en&format=json`;

    let entitiesData;
    try {
      const res = await this._safeFetchText(entitiesUrl, {
        accept: "application/json",
        maxBytes: MAX_HTML_BYTES,
      });
      entitiesData = JSON.parse(res.text);
    } catch {
      return [];
    }

    const seenHosts = new Set();
    const candidates = [];
    for (const id of ids) {
      const ent = entitiesData?.entities?.[id];
      if (!ent) continue;
      const label =
        (lang === "zh" ? ent.labels?.zh?.value : ent.labels?.en?.value) ||
        ent.labels?.zh?.value ||
        ent.labels?.en?.value ||
        keyword;
      const claims = ent.claims?.P856 ?? [];
      for (const claim of claims) {
        const raw = claim?.mainsnak?.datavalue?.value;
        if (typeof raw !== "string") continue;
        if (!isSafePublicUrl(raw, { allowPrivateHosts: this.allowPrivateHosts })) continue;
        let host;
        try {
          host = new URL(raw).hostname.toLowerCase().replace(/^www\./, "");
        } catch {
          continue;
        }
        if (seenHosts.has(host)) continue;
        seenHosts.add(host);
        candidates.push({ url: raw, name: label });
        break; // At most one primary official URL per entity
      }
      if (candidates.length >= MAX_CANDIDATE_SITES) break;
    }
    return candidates;
  }

  async discover(rawQuery) {
    const q = String(rawQuery ?? "").trim();
    if (!q || [...q].length < 2 || [...q].length > 128) {
      return { query: q, cached: false, providers: [] };
    }

    const cacheKey = q.toLowerCase();
    const cached = await this._getCache(cacheKey);
    if (cached !== null) {
      return { query: q, cached: true, providers: cached };
    }

    const candidates = [];
    const domain = extractDomainCandidate(q);
    if (domain) {
      candidates.push({ url: domain.url, name: "" });
    } else {
      const wikidataSites = await this._resolveSitesViaWikidata(q);
      for (const s of wikidataSites) {
        candidates.push(s);
      }
      if (candidates.length < MAX_CANDIDATE_SITES && ASCII_BRAND_RE.test(q)) {
        const guessUrl = `https://${q.toLowerCase()}.com`;
        const guessHost = `${q.toLowerCase()}.com`;
        const already = candidates.some((c) => {
          try {
            return new URL(c.url).hostname.toLowerCase().replace(/^www\./, "") === guessHost;
          } catch {
            return false;
          }
        });
        if (!already) {
          candidates.push({ url: guessUrl, name: "" });
        }
      }
    }

    const probed = await Promise.all(
      candidates.slice(0, MAX_CANDIDATE_SITES).map((c) => this.probeSite(c.url, c.name)),
    );

    const seenUrls = new Set();
    const providers = [];
    for (const item of probed) {
      if (!item || !item.url) continue;
      const key = item.url.toLowerCase();
      if (seenUrls.has(key)) continue;
      seenUrls.add(key);
      providers.push(item);
    }

    await this._putCache(cacheKey, providers);
    return { query: q, cached: false, providers };
  }
}
