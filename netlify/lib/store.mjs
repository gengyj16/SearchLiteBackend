import { getStore } from "@netlify/blobs";
import seedCities from "../../internal/seed/cities.json" with { type: "json" };
import seedProviders from "../../internal/seed/providers.json" with { type: "json" };

export class DuplicateError extends Error {
  constructor(message = "record already exists") {
    super(message);
    this.name = "DuplicateError";
  }
}

export class NotFoundError extends Error {
  constructor(message = "record not found") {
    super(message);
    this.name = "NotFoundError";
  }
}

const PROVIDERS_BLOB_KEY = "providers_v2";
const SEED_CREATED_AT = "2026-01-01T00:00:00Z";
const CITY_SUFFIXES = ["特别行政区", "自治州", "地区", "市", "区", "县", "盟"];

function buildInitialProviderState() {
  const records = seedProviders.map((p, idx) => ({
    id: idx + 1,
    name: p.name,
    url: p.url,
    aliases: p.aliases ?? "",
    isSafe: p.isSafe === 0 ? 0 : 1,
    approved: true,
    createdAt: SEED_CREATED_AT,
  }));
  return {
    nextId: records.length + 1,
    records,
  };
}

export function stripCNPrefix(raw) {
  const trimmed = String(raw ?? "").trim();
  const upper = trimmed.toUpperCase();
  if (upper.startsWith("CN")) {
    return upper.slice(2);
  }
  return trimmed;
}

export function normalizeCityQuery(raw) {
  let q = String(raw ?? "").trim().toLowerCase();
  for (const suffix of CITY_SUFFIXES) {
    if (q.endsWith(suffix) && [...q].length > [...suffix].length) {
      q = q.slice(0, q.length - suffix.length);
      break;
    }
  }
  return q.trim();
}

function splitTokens(text) {
  const trimmed = String(text ?? "").trim();
  return trimmed ? trimmed.split(/\s+/) : [];
}

function scoreProvider(rec, q) {
  const name = rec.name.toLowerCase();
  const aliases = (rec.aliases ?? "").toLowerCase();
  const urlStr = rec.url.toLowerCase();

  if (name === q) return 100;
  const aliasTokens = splitTokens(aliases);
  for (const tok of aliasTokens) {
    if (tok === q) return 90;
  }
  if (name.startsWith(q)) return 80;
  for (const tok of aliasTokens) {
    if (tok.startsWith(q)) return 70;
  }
  if (name.includes(q)) return 60;
  if (aliases.includes(q)) return 50;
  if (urlStr.includes(q)) return 30;
  return 0;
}

function scoreCity(c, raw, qNorm, qID) {
  if (qID !== "" && c.id === qID) return 120;

  const nameLower = c.name.toLowerCase();
  const rawLower = raw.toLowerCase();
  if (nameLower === rawLower || nameLower === qNorm) return 110;
  if (c.pinyin === qNorm) return 100;

  const aliasesLower = (c.aliases ?? "").toLowerCase();
  const aliasTokens = splitTokens(aliasesLower);
  for (const tok of aliasTokens) {
    if (tok === rawLower || tok === qNorm) return 95;
  }
  if (c.initials === qNorm) return 90;
  if (nameLower.startsWith(qNorm)) return 80;
  if (c.pinyin.startsWith(qNorm)) return 75;
  for (const tok of aliasTokens) {
    if (tok.startsWith(qNorm)) return 70;
  }
  if (c.initials.startsWith(qNorm)) return 65;
  if (nameLower.includes(qNorm)) return 60;
  if (c.pinyin.includes(qNorm)) return 50;
  if (aliasesLower.includes(qNorm)) return 45;
  if ((c.province ?? "").toLowerCase() === qNorm) {
    if (c.id.endsWith("0101") || c.id.endsWith("0100")) return 40;
    return 25;
  }
  return 0;
}

export function toPublicProvider(rec) {
  return {
    name: rec.name,
    url: rec.url,
    isSafe: rec.isSafe === 0 ? 0 : 1,
  };
}

export function toCityV2(city) {
  return {
    id: `CN${city.id}`,
    name: city.name,
  };
}

/**
 * In-memory key-value backend supporting ETag-like optimistic concurrency (for tests & local fallback).
 */
export class MemoryKV {
  constructor() {
    this.map = new Map();
    this.seq = 0;
  }

  async getWithMeta(key) {
    const entry = this.map.get(key);
    if (!entry) return null;
    return {
      data: structuredClone(entry.data),
      etag: entry.etag,
    };
  }

  async setJSON(key, value, options = {}) {
    const existing = this.map.get(key);
    if (options.onlyIfNew && existing) {
      return { modified: false };
    }
    if (options.onlyIfMatch && (!existing || existing.etag !== options.onlyIfMatch)) {
      return { modified: false };
    }
    const etag = String(++this.seq);
    this.map.set(key, { data: structuredClone(value), etag });
    return { modified: true, etag };
  }
}

/**
 * Netlify Blobs KV adapter with lazy initialization and transparent fallback to MemoryKV
 * when executed outside a Netlify runtime (e.g., local unit tests).
 */
export class NetlifyBlobsKV {
  constructor(storeName, { consistency = "strong", fallback = new MemoryKV() } = {}) {
    this.storeName = storeName;
    this.consistency = consistency;
    this.fallback = fallback;
    this.useFallback = false;
  }

  _openStore() {
    if (this.useFallback) return null;
    try {
      return getStore({ name: this.storeName, consistency: this.consistency });
    } catch (err) {
      if (err?.name === "MissingBlobsEnvironmentError") {
        this.useFallback = true;
      }
      return null;
    }
  }

  async getWithMeta(key) {
    const store = this._openStore();
    if (!store) return this.fallback.getWithMeta(key);
    try {
      const res = await store.getWithMetadata(key, {
        type: "json",
        consistency: this.consistency,
      });
      if (!res) return null;
      return { data: res.data, etag: res.etag };
    } catch (err) {
      if (err?.name === "MissingBlobsEnvironmentError") {
        this.useFallback = true;
      }
      return this.fallback.getWithMeta(key);
    }
  }

  async setJSON(key, value, options = {}) {
    const store = this._openStore();
    if (!store) return this.fallback.setJSON(key, value, options);
    try {
      const writeOpts = {};
      if (options.onlyIfNew) writeOpts.onlyIfNew = true;
      else if (options.onlyIfMatch) writeOpts.onlyIfMatch = options.onlyIfMatch;
      return await store.setJSON(key, value, writeOpts);
    } catch (err) {
      if (err?.name === "MissingBlobsEnvironmentError") {
        this.useFallback = true;
      }
      return this.fallback.setJSON(key, value, options);
    }
  }
}

export class SearchLiteStore {
  constructor({ providersKV, weatherKV, now = () => Date.now() } = {}) {
    this.providersKV =
      providersKV ??
      new NetlifyBlobsKV("searchlite-providers", { consistency: "strong" });
    this.weatherKV =
      weatherKV ??
      new NetlifyBlobsKV("searchlite-weather", { consistency: "eventual" });
    this.now = now;

    // Static immutable cities dataset indexed for O(1) lookup by 9-digit ID.
    this.cities = seedCities.map((c) => ({
      id: c.id,
      name: c.name,
      province: c.province,
      pinyin: c.pinyin,
      initials: c.initials,
      aliases: c.aliases ?? "",
      lat: c.lat,
      lon: c.lon,
    }));
    this.cityById = new Map(this.cities.map((c) => [c.id, c]));

    // Warm-instance in-memory cache for weather responses.
    this.weatherMemCache = new Map();
  }

  async _loadProviderState() {
    const res = await this.providersKV.getWithMeta(PROVIDERS_BLOB_KEY);
    if (res && res.data && Array.isArray(res.data.records)) {
      return { state: res.data, etag: res.etag, exists: true };
    }
    return { state: buildInitialProviderState(), etag: undefined, exists: false };
  }

  async _mutateProviders(mutator) {
    const maxRetries = 4;
    for (let attempt = 0; attempt < maxRetries; attempt++) {
      const { state, etag, exists } = await this._loadProviderState();
      const result = mutator(state);
      const writeOpts = exists && etag ? { onlyIfMatch: etag } : { onlyIfNew: true };
      const writeRes = await this.providersKV.setJSON(
        PROVIDERS_BLOB_KEY,
        state,
        writeOpts,
      );
      if (!writeRes || writeRes.modified !== false) {
        return result;
      }
    }
    // Last-resort unconditional write if heavy contention occurred.
    const { state } = await this._loadProviderState();
    const result = mutator(state);
    await this.providersKV.setJSON(PROVIDERS_BLOB_KEY, state);
    return result;
  }

  async searchProviders(query, limit = 20) {
    const maxItems = limit > 0 ? limit : 20;
    const q = String(query ?? "").trim().toLowerCase();
    const { state } = await this._loadProviderState();

    const matched = [];
    for (const rec of state.records) {
      if (!rec.approved) continue;
      if (q === "") {
        matched.push({ rec, score: 1 });
      } else {
        const sc = scoreProvider(rec, q);
        if (sc > 0) matched.push({ rec, score: sc });
      }
    }

    matched.sort((a, b) => {
      if (a.score !== b.score) return b.score - a.score;
      return a.rec.id - b.rec.id;
    });

    return matched.slice(0, maxItems).map((m) => m.rec);
  }

  async listAllProviders(status = "") {
    const filter = String(status ?? "").trim().toLowerCase();
    const { state } = await this._loadProviderState();

    const filtered = state.records.filter((rec) => {
      if (filter === "approved") return Boolean(rec.approved);
      if (filter === "pending") return !rec.approved;
      return true;
    });

    return filtered.sort((a, b) => b.id - a.id);
  }

  async createProvider({ name, url, aliases = "", isSafe = 1, approved = true }) {
    return this._mutateProviders((state) => {
      const dup = state.records.find((r) => r.name === name && r.url === url);
      if (dup) {
        throw new DuplicateError("search provider already exists");
      }
      const created = {
        id: state.nextId++,
        name,
        url,
        aliases,
        isSafe: isSafe === 0 ? 0 : 1,
        approved: Boolean(approved),
        createdAt: new Date(this.now()).toISOString().replace(/\.\d{3}Z$/, "Z"),
      };
      state.records.push(created);
      return created;
    });
  }

  async approveProvider(id, isSafe = null) {
    return this._mutateProviders((state) => {
      const rec = state.records.find((r) => r.id === id);
      if (!rec) {
        throw new NotFoundError("search provider not found");
      }
      rec.approved = true;
      if (isSafe !== null && isSafe !== undefined) {
        rec.isSafe = isSafe === 0 ? 0 : 1;
      }
      return { ...rec };
    });
  }

  async deleteProvider(id) {
    return this._mutateProviders((state) => {
      const idx = state.records.findIndex((r) => r.id === id);
      if (idx === -1) {
        throw new NotFoundError("search provider not found");
      }
      state.records.splice(idx, 1);
      return true;
    });
  }

  searchCities(query, limit = 20) {
    const maxItems = limit > 0 ? limit : 20;
    const raw = String(query ?? "").trim();
    if (!raw) return [];

    const qNorm = normalizeCityQuery(raw);
    if (!qNorm) return [];
    const qID = stripCNPrefix(raw);

    const matched = [];
    for (const c of this.cities) {
      const sc = scoreCity(c, raw, qNorm, qID);
      if (sc > 0) matched.push({ city: c, score: sc });
    }

    matched.sort((a, b) => {
      if (a.score !== b.score) return b.score - a.score;
      const lenDiff = [...a.city.name].length - [...b.city.name].length;
      if (lenDiff !== 0) return lenDiff;
      return a.city.id < b.city.id ? -1 : a.city.id > b.city.id ? 1 : 0;
    });

    return matched.slice(0, maxItems).map((m) => m.city);
  }

  getCityById(id) {
    const cleanID = stripCNPrefix(id);
    return this.cityById.get(cleanID) ?? null;
  }

  findCityByKey(key) {
    const raw = String(key ?? "").trim();
    if (!raw) return null;
    const direct = this.getCityById(raw);
    if (direct) return direct;
    const matches = this.searchCities(raw, 1);
    return matches[0] ?? null;
  }

  async getWeatherCache(cityId) {
    const mem = this.weatherMemCache.get(cityId);
    if (mem) return mem;

    const res = await this.weatherKV.getWithMeta(`weather:${cityId}`);
    if (res && res.data && res.data.payload && typeof res.data.updatedAt === "number") {
      this.weatherMemCache.set(cityId, res.data);
      return res.data;
    }
    return null;
  }

  async putWeatherCache(cityId, payload, updatedAtMs) {
    const entry = { payload, updatedAt: updatedAtMs };
    this.weatherMemCache.set(cityId, entry);
    if (this.weatherMemCache.size > 512) {
      const firstKey = this.weatherMemCache.keys().next().value;
      if (firstKey !== undefined) this.weatherMemCache.delete(firstKey);
    }
    await this.weatherKV.setJSON(`weather:${cityId}`, entry);
  }
}
