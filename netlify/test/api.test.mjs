import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { createHandler } from "../lib/app.mjs";
import { DEFAULTS, loadConfig, parseDurationMs } from "../lib/config.mjs";
import {
  extractDomainCandidate,
  extractHtmlFormSearchProvider,
  extractJsonLdSearchProvider,
  isPrivateOrReservedIP,
  isSafePublicUrl,
  parseOpenSearchXml,
  SiteDiscoveryService,
} from "../lib/discover.mjs";
import { MemoryKV, SearchLiteStore } from "../lib/store.mjs";
import { aqiToChineseQuality, metSymbolToZh } from "../lib/weather.mjs";
import apiFunction, { config as fnConfig } from "../functions/api.mjs";

const SAMPLE_OPEN_METEO = {
  current: {
    time: "2026-12-04T14:00",
    temperature_2m: 21.6,
    relative_humidity_2m: 55,
    apparent_temperature: 20.4,
    weather_code: 2,
    wind_speed_10m: 13.5,
    wind_direction_10m: 45,
  },
  daily: {
    time: [
      "2026-12-04",
      "2026-12-05",
      "2026-12-06",
      "2026-12-07",
      "2026-12-08",
      "2026-12-09",
      "2026-12-10",
    ],
    weather_code: [2, 0, 61, 3, 95, 71, 45],
    temperature_2m_max: [22.4, 24.1, 18.2, 16.9, 19.0, 5.2, 8.7],
    temperature_2m_min: [11.3, 12.6, 9.8, 7.1, 10.4, -1.3, -0.4],
    sunrise: [
      "2026-12-04T07:15",
      "2026-12-05T07:16",
      "2026-12-06T07:17",
      "2026-12-07T07:18",
      "2026-12-08T07:19",
      "2026-12-09T07:20",
      "2026-12-10T07:21",
    ],
    sunset: [
      "2026-12-04T16:50",
      "2026-12-05T16:50",
      "2026-12-06T16:50",
      "2026-12-07T16:50",
      "2026-12-08T16:50",
      "2026-12-09T16:50",
      "2026-12-10T16:50",
    ],
    wind_direction_10m_dominant: [90, 180, 270, 0, 135, 225, 315],
    wind_speed_10m_max: [8.0, 15.0, 25.0, 32.0, 42.0, 5.0, 18.0],
  },
};

const SAMPLE_OPEN_METEO_AQ = {
  current: {
    time: "2026-12-04T14:00",
    us_aqi: 142,
    pm2_5: 52.4,
    pm10: 88.6,
    carbon_monoxide: 910.2,
    nitrogen_dioxide: 34.7,
    sulphur_dioxide: 12.3,
    ozone: 61.8,
  },
};

const SAMPLE_MET_NORWAY = {
  type: "Feature",
  properties: {
    meta: {
      updated_at: "2026-12-04T06:00:00Z",
      units: { air_temperature: "celsius", wind_speed: "m/s" },
    },
    timeseries: [
      {
        time: "2026-12-04T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 18.4,
              relative_humidity: 62.0,
              wind_from_direction: 180.0,
              wind_speed: 4.0,
            },
          },
          next_1_hours: { summary: { symbol_code: "clearsky_day" } },
          next_6_hours: { summary: { symbol_code: "clearsky_day" } },
        },
      },
      {
        time: "2026-12-04T12:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 11.2,
              relative_humidity: 70.0,
              wind_from_direction: 190.0,
              wind_speed: 2.0,
            },
          },
          next_1_hours: { summary: { symbol_code: "fair_night" } },
        },
      },
      {
        time: "2026-12-05T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 20.6,
              relative_humidity: 58.0,
              wind_from_direction: 90.0,
              wind_speed: 6.5,
            },
          },
          next_6_hours: { summary: { symbol_code: "partlycloudy_day" } },
        },
      },
      {
        time: "2026-12-05T12:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 10.1,
              relative_humidity: 65.0,
              wind_from_direction: 90.0,
              wind_speed: 3.0,
            },
          },
          next_6_hours: { summary: { symbol_code: "cloudy" } },
        },
      },
      {
        time: "2026-12-06T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 16.0,
              relative_humidity: 80.0,
              wind_from_direction: 0.0,
              wind_speed: 3.5,
            },
          },
          next_6_hours: { summary: { symbol_code: "lightrain" } },
        },
      },
      {
        time: "2026-12-07T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 14.5,
              relative_humidity: 90.0,
              wind_from_direction: 270.0,
              wind_speed: 8.5,
            },
          },
          next_6_hours: { summary: { symbol_code: "heavyrainandthunder" } },
        },
      },
      {
        time: "2026-12-08T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 9.0,
              relative_humidity: 75.0,
              wind_from_direction: 315.0,
              wind_speed: 5.0,
            },
          },
          next_6_hours: { summary: { symbol_code: "fog" } },
        },
      },
      {
        time: "2026-12-09T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 2.2,
              relative_humidity: 72.0,
              wind_from_direction: 45.0,
              wind_speed: 4.5,
            },
          },
          next_6_hours: { summary: { symbol_code: "lightsnow" } },
        },
      },
      {
        time: "2026-12-10T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: -0.4,
              relative_humidity: 78.0,
              wind_from_direction: 225.0,
              wind_speed: 7.0,
            },
          },
          next_6_hours: { summary: { symbol_code: "heavysnow" } },
        },
      },
      {
        time: "2026-12-11T04:00:00Z",
        data: {
          instant: {
            details: {
              air_temperature: 4.0,
              relative_humidity: 60.0,
              wind_from_direction: 180.0,
              wind_speed: 2.0,
            },
          },
          next_6_hours: { summary: { symbol_code: "cloudy" } },
        },
      },
    ],
  },
};

function makeEnv(configOverrides = {}) {
  let nowMs = Date.parse("2026-12-04T12:00:00Z");
  let meteoFail = false;
  let aqFail = false;
  let metFail = false;
  let meteoHits = 0;
  let aqHits = 0;
  let metHits = 0;
  let lastMeteoUrl = "";
  let lastMetUserAgent = "";

  const store = new SearchLiteStore({
    providersKV: new MemoryKV(),
    weatherKV: new MemoryKV(),
    now: () => nowMs,
  });

  const fetchImpl = async (urlStr, init = {}) => {
    const u = String(urlStr);
    if (u.includes("open-meteo.test")) {
      meteoHits++;
      lastMeteoUrl = u;
      if (meteoFail) {
        return new Response("meteo failed", { status: 502 });
      }
      return new Response(JSON.stringify(SAMPLE_OPEN_METEO), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
    if (u.includes("air-quality.test")) {
      aqHits++;
      if (aqFail) {
        return new Response("aq failed", { status: 502 });
      }
      return new Response(JSON.stringify(SAMPLE_OPEN_METEO_AQ), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
    if (u.includes("met.test")) {
      metHits++;
      lastMetUserAgent = init?.headers?.["User-Agent"] ?? "";
      if (metFail) {
        return new Response("met failed", { status: 502 });
      }
      return new Response(JSON.stringify(SAMPLE_MET_NORWAY), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
    throw new Error(`unexpected fetch URL: ${urlStr}`);
  };

  const handler = createHandler({
    store,
    discoverKV: new MemoryKV(),
    fetchImpl,
    now: () => nowMs,
    config: {
      autoApprove: true,
      autoDiscover: false,
      serverPassword: "",
      adminToken: "secret-admin-token",
      weatherCacheTTLMs: 30 * 60 * 1000,
      weatherUpstreamTimeoutMs: 4500,
      openMeteoURL: "https://open-meteo.test/v1/forecast",
      openMeteoAQURL: "https://air-quality.test/v1/air-quality",
      metNorwayURL: "https://met.test/weatherapi/locationforecast/2.0/compact",
      weatherUserAgent: DEFAULTS.weatherUserAgent,
      submitRateLimitPerMin: 10,
      ...configOverrides,
    },
  });

  const call = (path, init = {}, ctx = {}) =>
    handler(new Request(`https://searchlite.test${path}`, init), ctx);

  return {
    store,
    handler,
    call,
    advanceMs: (ms) => {
      nowMs += ms;
    },
    setMeteoFail: (v) => {
      meteoFail = v;
    },
    setAqFail: (v) => {
      aqFail = v;
    },
    setMetFail: (v) => {
      metFail = v;
    },
    getMeteoHits: () => meteoHits,
    getAqHits: () => aqHits,
    getMetHits: () => metHits,
    getLastMeteoUrl: () => lastMeteoUrl,
    getLastMetUserAgent: () => lastMetUserAgent,
  };
}

describe("SearchLite Netlify Function Adapter", () => {
  it("exports valid Netlify Functions v2 routing config and responds to /healthz", async () => {
    assert.deepEqual(fnConfig.path, ["/healthz", "/api/*", "/submit"]);

    const resp = await apiFunction(
      new Request("https://searchlite.test/healthz"),
      {},
    );
    assert.equal(resp.status, 200);
    assert.deepEqual(await resp.json(), {
      status: "ok",
      service: "searchlite-backend",
      version: "1.1.0",
    });
  });

  it("loads exact 51 curated HTTPS providers and 423 seeded cities", async () => {
    const env = makeEnv();
    const allProviders = await env.store.listAllProviders();
    assert.equal(allProviders.length, 51);
    for (const p of allProviders) {
      assert.ok(p.url.startsWith("https://"), `provider ${p.name} must use https://`);
      assert.ok(p.url.includes("%s"), `provider ${p.name} must include %s`);
      assert.equal(p.isSafe, 1);
    }
    assert.equal(env.store.cities.length, 423);
  });

  it("parses Go duration strings and default config values correctly", () => {
    assert.equal(parseDurationMs("30m"), 30 * 60 * 1000);
    assert.equal(parseDurationMs("5s"), 5000);
    assert.equal(parseDurationMs("4.5s"), 4500);
    assert.equal(parseDurationMs("1h30m"), 90 * 60 * 1000);
    assert.equal(parseDurationMs("500ms"), 500);
    assert.equal(parseDurationMs("invalid"), null);
    assert.equal(parseDurationMs(""), null);

    const cfg = loadConfig({});
    assert.equal(cfg.weatherUpstreamTimeoutMs, 4500);
    assert.equal(cfg.serverPassword, "");
    assert.equal(cfg.openMeteoURL, "https://api.open-meteo.com/v1/forecast");
    assert.equal(
      cfg.openMeteoAQURL,
      "https://air-quality-api.open-meteo.com/v1/air-quality",
    );
    assert.equal(
      cfg.metNorwayURL,
      "https://api.met.no/weatherapi/locationforecast/2.0/compact",
    );
    assert.equal(
      cfg.weatherUserAgent,
      "SearchLiteBackend/1.1 (+https://github.com/gengyj16/SearchLiteBackend)",
    );
  });

  it("serves search provider autocomplete matching Android CustomerSearchProvider contract", async () => {
    const env = makeEnv();

    for (const endpoint of [
      "/api/v1/search-providers?key=%E7%9F%A5%E4%B9%8E",
      "/api/v1/search-providers?key=zhihu",
    ]) {
      const resp = await env.call(endpoint);
      assert.equal(resp.status, 200);
      const list = await resp.json();
      assert.ok(Array.isArray(list) && list.length > 0);
      assert.deepEqual(Object.keys(list[0]).sort(), ["isSafe", "name", "url"]);
      assert.equal(list[0].name, "知乎");
      assert.ok(list[0].url.includes("%s"));
      assert.equal(list[0].isSafe, 1);
    }

    // Non-matching query returns []
    const emptyResp = await env.call(
      "/api/v1/search-providers?key=no_such_engine_xyz",
    );
    assert.equal(emptyResp.status, 200);
    assert.equal(await emptyResp.text(), "[]");

    // Unknown route returns 404
    const notFoundResp = await env.call("/api/v1/unknown");
    assert.equal(notFoundResp.status, 404);
  });

  it("renders /submit with UTF-8 prefill, no-store, and XSS escaping", async () => {
    const env = makeEnv();
    const resp = await env.call(
      `/submit?name=${encodeURIComponent("A&B<script>")}&url=${encodeURIComponent("https://example.com/s?a=1&q=%s")}`,
    );
    assert.equal(resp.status, 200);
    assert.equal(resp.headers.get("cache-control"), "no-store");
    assert.ok(resp.headers.get("content-type")?.includes("text/html"));
    const body = await resp.text();
    assert.ok(body.includes('value="A&amp;B&lt;script&gt;"'));
    assert.ok(body.includes('value="https://example.com/s?a=1&amp;q=%s"'));
    assert.ok(body.includes("提交后立即生效。"));
    assert.ok(!body.includes('id="server-password"'));
  });

  it("validates submissions, detects duplicates, enforces rate limit, and supports form-urlencoded", async () => {
    const env = makeEnv({ autoApprove: true, submitRateLimitPerMin: 5 });

    const badPayloads = [
      { name: "", url: "https://example.com/?q=%s" },
      { name: "NoPlaceholder", url: "https://example.com/?q=abc" },
      { name: "BadScheme", url: "javascript:alert(%s)" },
    ];
    for (const payload of badPayloads) {
      const resp = await env.call("/api/v1/search-providers", {
        method: "POST",
        headers: {
          "content-type": "application/json",
          "x-nf-client-connection-ip": "10.0.0.1",
        },
        body: JSON.stringify(payload),
      });
      assert.equal(resp.status, 400);
    }

    // Valid JSON submit -> 201
    const okResp = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "x-nf-client-connection-ip": "10.0.0.1",
      },
      body: JSON.stringify({
        name: "SearXNG",
        url: "https://searx.example.com/search?q=%s",
        aliases: "searx sx",
      }),
    });
    assert.equal(okResp.status, 201);
    const created = await okResp.json();
    assert.equal(created.status, "approved");
    assert.equal(created.provider.id, 52);

    // Duplicate -> 409
    const dupResp = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "x-nf-client-connection-ip": "10.0.0.1",
      },
      body: JSON.stringify({
        name: "SearXNG",
        url: "https://searx.example.com/search?q=%s",
      }),
    });
    assert.equal(dupResp.status, 409);

    // 6th request from same IP -> 429
    const rlResp = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "x-nf-client-connection-ip": "10.0.0.1",
      },
      body: JSON.stringify({
        name: "Another",
        url: "https://other.example.com/?q=%s",
      }),
    });
    assert.equal(rlResp.status, 429);

    // Form-urlencoded from different IP -> 201
    const formResp = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: {
        "content-type": "application/x-www-form-urlencoded",
        "x-nf-client-connection-ip": "10.0.0.2",
      },
      body: new URLSearchParams({
        name: "FormEngine",
        url: "https://form.example.com/?s=%s",
      }).toString(),
    });
    assert.equal(formResp.status, 201);

    // Immediately searchable in public endpoint
    const searchResp = await env.call("/api/v1/search-providers?key=searx");
    const list = await searchResp.json();
    assert.equal(list[0].name, "SearXNG");
  });

  it("supports pending moderation and full admin API workflow", async () => {
    const env = makeEnv({ autoApprove: false, adminToken: "top-secret" });

    // Submit while AUTO_APPROVE=false -> 202 pending
    const subResp = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        name: "PendingEngine",
        url: "https://pending.example.com/?q=%s",
      }),
    });
    assert.equal(subResp.status, 202);
    const subData = await subResp.json();
    assert.equal(subData.status, "pending");
    assert.equal(subData.provider.approved, false);

    // Not visible in public search yet
    const pub1 = await env.call(
      "/api/v1/search-providers?key=PendingEngine",
    );
    assert.equal(await pub1.text(), "[]");

    // Admin rejects missing or bad token
    for (const auth of ["", "Bearer wrong"]) {
      const headers = auth ? { authorization: auth } : {};
      const r = await env.call("/api/v1/admin/search-providers", { headers });
      assert.equal(r.status, 401);
    }

    // Admin lists pending using X-Admin-Token
    const listResp = await env.call(
      "/api/v1/admin/search-providers?status=pending",
      { headers: { "x-admin-token": "top-secret" } },
    );
    assert.equal(listResp.status, 200);
    const listData = await listResp.json();
    assert.equal(listData.total, 1);
    assert.equal(listData.providers[0].id, subData.provider.id);

    // Approve via path endpoint
    const appResp = await env.call(
      `/api/v1/admin/search-providers/${subData.provider.id}/approve`,
      {
        method: "POST",
        headers: {
          authorization: "Bearer top-secret",
          "content-type": "application/json",
        },
        body: JSON.stringify({ isSafe: 1 }),
      },
    );
    assert.equal(appResp.status, 200);

    // Now visible in public autocomplete
    const pub2 = await env.call(
      "/api/v1/search-providers?key=PendingEngine",
    );
    const pubList = await pub2.json();
    assert.equal(pubList.length, 1);
    assert.equal(pubList[0].name, "PendingEngine");

    // Admin create directly -> 201
    const admCreate = await env.call("/api/v1/admin/search-providers", {
      method: "POST",
      headers: {
        authorization: "Bearer top-secret",
        "content-type": "application/json",
      },
      body: JSON.stringify({
        name: "AdminEngine",
        url: "https://admin.example.com/?q=%s",
        aliases: "adm",
        isSafe: 1,
      }),
    });
    assert.equal(admCreate.status, 201);
    const admCreated = await admCreate.json();

    // Delete by path -> 200, second delete by query -> 404
    const del1 = await env.call(
      `/api/v1/admin/search-providers/${admCreated.provider.id}`,
      {
        method: "DELETE",
        headers: { authorization: "Bearer top-secret" },
      },
    );
    assert.equal(del1.status, 200);

    const del2 = await env.call(
      `/api/v1/admin/search-providers?id=${admCreated.provider.id}`,
      {
        method: "DELETE",
        headers: { authorization: "Bearer top-secret" },
      },
    );
    assert.equal(del2.status, 404);
  });

  it("disables admin API with 503 when ADMIN_TOKEN is unset", async () => {
    const env = makeEnv({ adminToken: "" });
    const resp = await env.call("/api/v1/admin/search-providers");
    assert.equal(resp.status, 503);
  });

  it("matches cities with exact Android CityV2 schema and ranking", async () => {
    const env = makeEnv();
    const cases = [
      ["北京", "CN101010100", "北京"],
      ["北京市", "CN101010100", "北京"],
      ["beijing", "CN101010100", "北京"],
      ["bj", "CN101010100", "北京"],
      ["南昌", "CN101240101", "南昌"],
      ["西双版纳", "CN101291601", "景洪"],
      ["101280601", "CN101280601", "深圳"],
    ];

    for (const [query, wantID, wantName] of cases) {
      const resp = await env.call(
        `/api/v1/cities?key=${encodeURIComponent(query)}`,
      );
      assert.equal(resp.status, 200);
      const list = await resp.json();
      assert.ok(list.length > 0, `/api/v1/cities?key=${query} returned empty`);
      assert.deepEqual(list[0], { id: wantID, name: wantName });
    }

    const unknownResp = await env.call(
      `/api/v1/cities?key=${encodeURIComponent("不存在")}`,
    );
    assert.equal(await unknownResp.text(), "[]");
  });

  it("fetches Open-Meteo + Air Quality in parallel, caches within TTL, falls back to MET Norway & stale cache", async () => {
    const env = makeEnv();

    // 1. Primary Open-Meteo + AQ parallel hit
    const r1 = await env.call(`/api/v1/weather?key=${encodeURIComponent("北京")}`);
    assert.equal(r1.status, 200);
    const w1 = await r1.json();
    assert.equal(w1.status, 0);
    assert.equal(w1.city, "北京");
    assert.equal(w1.cityid, "101010100");
    assert.equal(w1.realtime.temp, "22");
    assert.equal(w1.realtime.weather, "多云");
    assert.equal(w1.realtime.wD, "东北风");
    assert.equal(w1.realtime.wS, "3级");
    assert.equal(w1.realtime.sD, "55");
    assert.equal(w1.pm25.aqi, "142");
    assert.equal(w1.pm25.quality, "轻度污染");
    assert.equal(w1.pm25.pm25, "52");
    assert.equal(w1.pm25.pm10, "89");
    assert.equal(w1.pm25.co, "910");
    assert.equal(w1.pm25.no2, "35");
    assert.equal(w1.pm25.so2, "12");
    assert.equal(w1.pm25.o3, "62");
    assert.equal(w1.weathers.length, 7);
    assert.equal(w1.weathers[0].wd, "东风");
    assert.equal(w1.weathers[0].ws, "2级");
    assert.equal(w1.weathers[1].wd, "南风");
    assert.equal(w1.weathers[1].ws, "3级");
    assert.equal(w1.weathers[6].temp_night_c, "0"); // avoids "-0"
    assert.ok(env.getLastMeteoUrl().includes("wind_direction_10m_dominant"));
    assert.ok(env.getLastMeteoUrl().includes("wind_speed_10m_max"));
    assert.equal(env.getMeteoHits(), 1);
    assert.equal(env.getAqHits(), 1);

    // 2. Cache hit within 30m TTL
    env.advanceMs(15 * 60 * 1000);
    const r2 = await env.call("/api/v1/weather?key=CN101010100");
    assert.equal(r2.status, 200);
    assert.equal(env.getMeteoHits(), 1);
    assert.equal(env.getAqHits(), 1);

    // 3. Cache refresh after TTL expires
    env.advanceMs(20 * 60 * 1000);
    const r3 = await env.call("/api/v1/weather/101010100");
    assert.equal(r3.status, 200);
    assert.equal(env.getMeteoHits(), 2);
    assert.equal(env.getAqHits(), 2);

    // 4. AQ failure is best-effort and NEVER fakes quality="良"
    env.setAqFail(true);
    const rAqFail = await env.call(`/api/v1/weather?key=${encodeURIComponent("南昌")}`);
    assert.equal(rAqFail.status, 200);
    const wAqFail = await rAqFail.json();
    assert.equal(wAqFail.status, 0);
    assert.equal(wAqFail.pm25.aqi, "--");
    assert.equal(wAqFail.pm25.quality, "");

    // 5. MET Norway fallback when Open-Meteo Forecast fails, paired with parallel AQ!
    env.setAqFail(false);
    env.setMeteoFail(true);
    const r4 = await env.call("/api/v1/weather/101210101");
    assert.equal(r4.status, 200);
    const w4 = await r4.json();
    assert.equal(w4.status, 0);
    assert.equal(w4.city, "杭州");
    assert.equal(w4.cityid, "101210101");
    assert.equal(w4.pm25.aqi, "142");
    assert.equal(w4.pm25.quality, "轻度污染");
    assert.equal(w4.realtime.temp, "18");
    assert.equal(w4.realtime.weather, "晴");
    assert.equal(w4.realtime.wD, "南风");
    assert.equal(w4.realtime.wS, "3级");
    assert.equal(w4.realtime.sD, "62");
    assert.equal(w4.weathers.length, 7);
    assert.equal(w4.weathers[0].weather, "晴");
    assert.equal(w4.weathers[1].weather, "多云");
    assert.equal(w4.weathers[2].weather, "小雨");
    assert.equal(w4.weathers[3].weather, "雷阵雨");
    assert.equal(w4.weathers[4].weather, "雾");
    assert.equal(w4.weathers[5].weather, "小雪");
    assert.equal(w4.weathers[6].weather, "大雪");
    assert.equal(env.getMetHits(), 1);
    assert.ok(env.getLastMetUserAgent().includes("SearchLiteBackend/1.1"));
    for (const day of w4.weathers) {
      assert.ok(!day.temp_day_c.includes("°"));
      assert.ok(!day.temp_night_c.includes("°"));
    }

    // 6. Stale-cache fallback: expire TTL on Beijing, fail ALL upstreams -> still returns stale cached Beijing!
    env.advanceMs(60 * 60 * 1000);
    env.setAqFail(true);
    env.setMetFail(true);
    const rStale = await env.call(`/api/v1/weather?key=${encodeURIComponent("北京")}`);
    assert.equal(rStale.status, 200);
    const wStale = await rStale.json();
    assert.equal(wStale.status, 0);
    assert.equal(wStale.city, "北京");
    assert.equal(wStale.pm25.aqi, "142");

    // 7. Unknown city returns 200 {"status":-1}
    const r5 = await env.call(
      `/api/v1/weather?key=${encodeURIComponent("火星基地")}`,
    );
    assert.equal(r5.status, 200);
    assert.deepEqual(await r5.json(), { status: -1 });

    // 8. Uncached city when both upstreams fail returns 200 {"status":-1}
    const r6 = await env.call(`/api/v1/weather?key=${encodeURIComponent("深圳")}`);
    assert.equal(r6.status, 200);
    assert.deepEqual(await r6.json(), { status: -1 });
  });

  it("maps AQI buckets and MET Norway symbols consistently with Go", () => {
    assert.equal(aqiToChineseQuality(50).quality, "优");
    assert.equal(aqiToChineseQuality(100).quality, "良");
    assert.equal(aqiToChineseQuality(150).quality, "轻度污染");
    assert.equal(aqiToChineseQuality(200).quality, "中度污染");
    assert.equal(aqiToChineseQuality(300).quality, "重度污染");
    assert.equal(aqiToChineseQuality(301).quality, "严重污染");

    assert.equal(metSymbolToZh("clearsky_day"), "晴");
    assert.equal(metSymbolToZh("fair_night"), "多云");
    assert.equal(metSymbolToZh("cloudy"), "阴");
    assert.equal(metSymbolToZh("fog"), "雾");
    assert.equal(metSymbolToZh("lightrainshowers_day"), "小雨");
    assert.equal(metSymbolToZh("rain"), "中雨");
    assert.equal(metSymbolToZh("heavyrain"), "大雨");
    assert.equal(metSymbolToZh("rainandthunder"), "雷阵雨");
    assert.equal(metSymbolToZh("lightsnow"), "小雪");
    assert.equal(metSymbolToZh("snow"), "中雪");
    assert.equal(metSymbolToZh("heavysnow"), "大雪");
  });

  it("enforces optional SERVER_PASSWORD across routes, keeps /submit public, and isolates ADMIN_TOKEN", async () => {
    const serverPass = "my-private-pass-123";
    const adminTok = "distinct-admin-token-999";
    const env = makeEnv({
      serverPassword: serverPass,
      adminToken: adminTok,
      submitRateLimitPerMin: 2,
    });

    const protectedRoutes = [
      { method: "GET", path: "/healthz" },
      { method: "HEAD", path: "/healthz" },
      { method: "GET", path: "/api/v1/search-providers?key=zhihu" },
      {
        method: "POST",
        path: "/api/v1/search-providers",
        body: JSON.stringify({
          name: "P1",
          url: "https://p1.example.com/?q=%s",
        }),
      },
      { method: "GET", path: "/api/v1/cities?key=beijing" },
      { method: "GET", path: "/api/v1/weather?key=beijing" },
      { method: "GET", path: "/api/v1/weather/101010100" },
    ];

    // 1. Missing password -> 401 + no-store + WWW-Authenticate (weather returns 401 JSON, NOT 200 {status:-1}).
    for (const rt of protectedRoutes) {
      const init = { method: rt.method };
      if (rt.body) {
        init.headers = { "content-type": "application/json" };
        init.body = rt.body;
      }
      const resp = await env.call(rt.path, init);
      assert.equal(resp.status, 401, `${rt.method} ${rt.path} should be 401`);
      assert.equal(resp.headers.get("cache-control"), "no-store");
      assert.equal(
        resp.headers.get("www-authenticate"),
        'Bearer realm="searchlite-backend"',
      );
      if (rt.method !== "HEAD") {
        assert.deepEqual(await resp.json(), {
          error: "invalid or missing server password",
        });
      }
    }

    // Query-string password MUST NOT be accepted.
    const qsResp = await env.call(`/healthz?password=${serverPass}`);
    assert.equal(qsResp.status, 401);

    // 2. Auth check runs BEFORE rate limiter & body parse on POST /api/v1/search-providers.
    for (let i = 0; i < 5; i++) {
      const r = await env.call("/api/v1/search-providers", {
        method: "POST",
        headers: { "x-nf-client-connection-ip": "192.0.2.55" },
        body: "not-json",
      });
      assert.equal(r.status, 401);
    }
    const postOk = await env.call("/api/v1/search-providers", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "x-nf-client-connection-ip": "192.0.2.55",
        "x-server-password": serverPass,
      },
      body: JSON.stringify({
        name: "AuthEngine",
        url: "https://auth.example.com/?q=%s",
      }),
    });
    assert.equal(postOk.status, 201);
    assert.equal(postOk.headers.get("cache-control"), "private, no-store");

    // 3. X-Server-Password and case-insensitive Bearer both succeed with private, no-store.
    for (const headers of [
      { "x-server-password": serverPass },
      { authorization: `Bearer ${serverPass}` },
      { authorization: `bearer   ${serverPass}  ` },
    ]) {
      const r = await env.call("/healthz", { headers });
      assert.equal(r.status, 200);
      assert.equal(r.headers.get("cache-control"), "private, no-store");
    }

    const headOk = await env.call("/healthz", {
      method: "HEAD",
      headers: { "x-server-password": serverPass },
    });
    assert.equal(headOk.status, 200);
    assert.equal(headOk.headers.get("cache-control"), "private, no-store");

    // X-Server-Password takes precedence over Authorization.
    const precResp = await env.call(
      `/api/v1/weather?key=${encodeURIComponent("北京")}`,
      {
        headers: {
          "x-server-password": serverPass,
          authorization: "Bearer wrong-token",
        },
      },
    );
    assert.equal(precResp.status, 200);
    assert.equal(precResp.headers.get("cache-control"), "private, no-store");

    // 4. GET /submit stays 200 OK with password field and never embeds the secret.
    const pageResp = await env.call("/submit");
    assert.equal(pageResp.status, 200);
    assert.equal(pageResp.headers.get("cache-control"), "no-store");
    const html = await pageResp.text();
    assert.ok(html.includes('id="server-password"'));
    assert.ok(html.includes('type="password"'));
    assert.ok(html.includes("X-Server-Password"));
    assert.ok(html.includes("访问密码错误或未填写"));
    assert.ok(!html.includes(serverPass), "must never leak SERVER_PASSWORD in HTML");

    // 5. ADMIN_TOKEN independence.
    const admOk = await env.call("/api/v1/admin/search-providers", {
      headers: { authorization: `Bearer ${adminTok}` },
    });
    assert.equal(admOk.status, 200);

    const admWithPw = await env.call("/api/v1/admin/search-providers", {
      headers: { "x-server-password": serverPass },
    });
    assert.equal(admWithPw.status, 401);

    const healthWithAdmin = await env.call("/healthz", {
      headers: { authorization: `Bearer ${adminTok}` },
    });
    assert.equal(healthWithAdmin.status, 401);
  });

  it("enforces SSRF checks and parses OpenSearch, JSON-LD, and HTML form search templates", () => {
    for (const ip of [
      "127.0.0.1",
      "10.0.0.1",
      "172.16.0.1",
      "192.168.1.10",
      "169.254.169.254",
      "100.64.0.1",
      "::1",
      "fc00::1",
      "fe80::1",
      "::ffff:127.0.0.1",
    ]) {
      assert.equal(isPrivateOrReservedIP(ip), true, `expected ${ip} blocked`);
    }
    assert.equal(isPrivateOrReservedIP("1.1.1.1"), false);

    assert.equal(isSafePublicUrl("http://127.0.0.1/"), false);
    assert.equal(isSafePublicUrl("http://localhost/"), false);
    assert.equal(isSafePublicUrl("https://foo.local/"), false);
    assert.equal(isSafePublicUrl("https://example.onion/"), false);
    assert.equal(isSafePublicUrl("https://example.com:8443/"), false);
    assert.equal(isSafePublicUrl("https://archlinux.org/"), true);

    assert.deepEqual(extractDomainCandidate("archlinux.org"), {
      host: "archlinux.org",
      url: "https://archlinux.org/",
    });
    assert.equal(extractDomainCandidate("Arch Linux"), null);
    assert.equal(extractDomainCandidate("localhost"), null);

    const os = parseOpenSearchXml(
      `<OpenSearchDescription>
        <ShortName>Arch Packages</ShortName>
        <Url type="text/html" template="https://archlinux.org/packages/?q={searchTerms}&amp;lang={language?}"/>
      </OpenSearchDescription>`,
      "https://archlinux.org/opensearch.xml",
    );
    assert.equal(os?.name, "Arch Packages");
    assert.equal(os?.url, "https://archlinux.org/packages/?q=%s");
    assert.equal(os?.source, "opensearch");

    const jld = extractJsonLdSearchProvider(
      `<script type="application/ld+json">{"@type":"WebSite","name":"DocsSite","potentialAction":{"@type":"SearchAction","target":{"urlTemplate":"https://docs.example.org/search?q={search_term_string}"},"query-input":"required name=search_term_string"}}</script>`,
      "https://docs.example.org/",
    );
    assert.equal(jld?.name, "DocsSite");
    assert.equal(jld?.url, "https://docs.example.org/search?q=%s");
    assert.equal(jld?.source, "jsonld");

    const form = extractHtmlFormSearchProvider(
      `<form role="search" action="/search" method="get">
        <input type="hidden" name="cat" value="docs">
        <input type="hidden" name="csrf_token" value="secret">
        <input type="search" name="q">
      </form>`,
      "https://forum.example.org/",
      "Sample Forum",
    );
    assert.equal(form?.name, "Sample Forum");
    assert.equal(form?.source, "form");
    assert.ok(form?.url.includes("q=%s"));
    assert.ok(form?.url.includes("cat=docs"));
    assert.ok(!form?.url.includes("csrf_token"));
  });

  it("auto-discovers site search via domain and Wikidata keyword and caches results", async () => {
    let siteHits = 0;
    const mockFetch = async (urlStr) => {
      const u = String(urlStr);
      if (u.startsWith("https://wikidata.example.org/")) {
        if (u.includes("wbsearchentities")) {
          return new Response(JSON.stringify({ search: [{ id: "Q777" }] }), {
            status: 200,
            headers: { "content-type": "application/json" },
          });
        }
        return new Response(
          JSON.stringify({
            entities: {
              Q777: {
                labels: { en: { value: "ArchWiki" } },
                claims: {
                  P856: [
                    {
                      mainsnak: {
                        datavalue: { value: "https://wiki.arch.example.org/" },
                      },
                    },
                  ],
                },
              },
            },
          }),
          { status: 200, headers: { "content-type": "application/json" } },
        );
      }
      if (u === "https://wiki.arch.example.org/") {
        siteHits++;
        return new Response(
          `<html><head><title>ArchWiki</title><link rel="search" type="application/opensearchdescription+xml" href="/osd.xml"></head></html>`,
          { status: 200, headers: { "content-type": "text/html" } },
        );
      }
      if (u === "https://wiki.arch.example.org/osd.xml") {
        siteHits++;
        return new Response(
          `<OpenSearchDescription><ShortName>ArchWiki</ShortName><Url type="text/html" template="/index.php?search={searchTerms}"/></OpenSearchDescription>`,
          {
            status: 200,
            headers: { "content-type": "application/opensearchdescription+xml" },
          },
        );
      }
      return new Response("not found", { status: 404 });
    };

    const discover = new SiteDiscoveryService({
      cacheKV: new MemoryKV(),
      fetchImpl: mockFetch,
      wikidataApiURL: "https://wikidata.example.org/w/api.php",
      skipDnsCheck: true,
    });
    const handler = createHandler({
      store: new SearchLiteStore({
        providersKV: new MemoryKV(),
        weatherKV: new MemoryKV(),
      }),
      discover,
      fetchImpl: mockFetch,
      config: {
        autoApprove: true,
        autoDiscover: true,
        serverPassword: "pw-discover",
        adminToken: "adm",
      },
    });

    // Requires password when SERVER_PASSWORD is configured
    const unauth = await handler(
      new Request("https://searchlite.test/api/v1/search-providers/discover?key=ArchWiki"),
      {},
    );
    assert.equal(unauth.status, 401);

    // Keyword discovery via /discover
    const d1 = await handler(
      new Request("https://searchlite.test/api/v1/search-providers/discover?key=ArchWiki", {
        headers: { "x-server-password": "pw-discover" },
      }),
      {},
    );
    assert.equal(d1.status, 200);
    const body1 = await d1.json();
    assert.equal(body1.cached, false);
    assert.equal(body1.providers.length, 1);
    assert.equal(body1.providers[0].name, "ArchWiki");
    assert.equal(body1.providers[0].url, "https://wiki.arch.example.org/index.php?search=%s");
    assert.equal(body1.providers[0].source, "opensearch");

    const hitsAfterFirst = siteHits;

    // Seamless auto-discovery inside GET /api/v1/search-providers hits cache cleanly
    const spResp = await handler(
      new Request("https://searchlite.test/api/v1/search-providers?key=ArchWiki", {
        headers: { "x-server-password": "pw-discover" },
      }),
      {},
    );
    assert.equal(spResp.status, 200);
    const spList = await spResp.json();
    assert.deepEqual(spList, [
      {
        name: "ArchWiki",
        url: "https://wiki.arch.example.org/index.php?search=%s",
        isSafe: 1,
      },
    ]);
    assert.equal(siteHits, hitsAfterFirst);

    // discover=0 opts out
    const spNoDiscover = await handler(
      new Request("https://searchlite.test/api/v1/search-providers?key=ArchWiki&discover=0", {
        headers: { "x-server-password": "pw-discover" },
      }),
      {},
    );
    assert.deepEqual(await spNoDiscover.json(), []);
  });
});
