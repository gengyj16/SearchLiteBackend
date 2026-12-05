import { stripCNPrefix } from "./store.mjs";

export const DEFAULT_OPEN_METEO_URL = "https://api.open-meteo.com/v1/forecast";
export const DEFAULT_OPEN_METEO_AQ_URL =
  "https://air-quality-api.open-meteo.com/v1/air-quality";
export const DEFAULT_MET_NORWAY_URL =
  "https://api.met.no/weatherapi/locationforecast/2.0/compact";
export const DEFAULT_WEATHER_USER_AGENT =
  "SearchLiteBackend/1.0 (+https://github.com/gengyj16/SearchLiteBackend)";

export class CityNotFoundError extends Error {
  constructor() {
    super("city not found");
    this.name = "CityNotFoundError";
  }
}

export class UpstreamUnavailableError extends Error {
  constructor() {
    super("weather upstream unavailable");
    this.name = "UpstreamUnavailableError";
  }
}

const WEEKDAYS_ZH = [
  "星期日",
  "星期一",
  "星期二",
  "星期三",
  "星期四",
  "星期五",
  "星期六",
];

const WIND_DIRS_ZH = [
  "北风",
  "东北风",
  "东风",
  "东南风",
  "南风",
  "西南风",
  "西风",
  "西北风",
];

const CST_OFFSET_MS = 8 * 60 * 60 * 1000;

function isNineDigitID(s) {
  return /^\d{9}$/.test(s);
}

function roundInt(n) {
  const r = Math.round(n);
  return r === 0 ? 0 : r;
}

function isFiniteNumber(v) {
  return typeof v === "number" && Number.isFinite(v);
}

function formatMetricInt(v) {
  if (!isFiniteNumber(v)) return "";
  return String(roundInt(v));
}

function normalizeDateTime(raw) {
  let s = String(raw ?? "").trim().replace("T", " ");
  if (s.length === 16) {
    s += ":00";
  }
  return s;
}

function pad2(n) {
  return String(n).padStart(2, "0");
}

function toCstParts(isoUtc) {
  const ms = Date.parse(isoUtc);
  if (!Number.isFinite(ms)) return null;
  const d = new Date(ms + CST_OFFSET_MS);
  const year = d.getUTCFullYear();
  const month = pad2(d.getUTCMonth() + 1);
  const day = pad2(d.getUTCDate());
  const hour = d.getUTCHours();
  const minute = pad2(d.getUTCMinutes());
  const second = pad2(d.getUTCSeconds());
  return {
    date: `${year}-${month}-${day}`,
    dateTime: `${year}-${month}-${day} ${pad2(hour)}:${minute}:${second}`,
    hour,
  };
}

export function aqiToChineseQuality(aqi) {
  if (aqi <= 50) return { quality: "优", level: "1" };
  if (aqi <= 100) return { quality: "良", level: "2" };
  if (aqi <= 150) return { quality: "轻度污染", level: "3" };
  if (aqi <= 200) return { quality: "中度污染", level: "4" };
  if (aqi <= 300) return { quality: "重度污染", level: "5" };
  return { quality: "严重污染", level: "6" };
}

export function metSymbolBase(code) {
  return String(code ?? "")
    .trim()
    .toLowerCase()
    .replace(/_(day|night|polartwilight)$/, "");
}

export function metSymbolToZh(code) {
  const base = metSymbolBase(code);
  if (!base) return "多云";
  if (base.includes("thunder")) return "雷阵雨";
  if (base === "clearsky") return "晴";
  if (base === "fair" || base === "partlycloudy") return "多云";
  if (base === "cloudy") return "阴";
  if (base === "fog") return "雾";
  if (base.includes("snow") || base.includes("sleet")) {
    if (base.includes("heavy")) return "大雪";
    if (base.includes("light")) return "小雪";
    return "中雪";
  }
  if (base.includes("rain")) {
    if (base.includes("heavy")) return "大雨";
    if (base.includes("light")) return "小雨";
    return "中雨";
  }
  return "多云";
}

export function wmoCodeToZh(code) {
  switch (code) {
    case 0:
      return "晴";
    case 1:
    case 2:
      return "多云";
    case 3:
      return "阴";
    case 45:
    case 48:
      return "雾";
    case 51:
    case 53:
    case 55:
    case 56:
    case 57:
    case 61:
    case 80:
      return "小雨";
    case 63:
    case 81:
      return "中雨";
    case 65:
    case 66:
    case 67:
    case 82:
      return "大雨";
    case 71:
    case 77:
    case 85:
      return "小雪";
    case 73:
      return "中雪";
    case 75:
    case 86:
      return "大雪";
    case 95:
    case 96:
    case 99:
      return "雷阵雨";
    default:
      return "多云";
  }
}

export function windDirectionZh(deg) {
  const mod = ((Number(deg) % 360) + 360) % 360;
  const idx = Math.round(mod / 45) % 8;
  return WIND_DIRS_ZH[idx];
}

export function windSpeedToLevel(kmh) {
  const v = Number(kmh);
  if (v < 1) return "0级";
  if (v < 6) return "1级";
  if (v < 12) return "2级";
  if (v < 20) return "3级";
  if (v < 29) return "4级";
  if (v < 39) return "5级";
  if (v < 50) return "6级";
  if (v < 62) return "7级";
  return "8级";
}

export function dateToChineseWeekday(dateStr) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(dateStr)) return "";
  const dt = new Date(`${dateStr}T00:00:00Z`);
  if (Number.isNaN(dt.getTime())) return "";
  return WEEKDAYS_ZH[dt.getUTCDay()];
}

function extractHHMM(iso) {
  const s = String(iso ?? "");
  const idx = s.indexOf("T");
  if (idx >= 0 && s.length >= idx + 6) {
    return s.slice(idx + 1, idx + 6);
  }
  return "";
}

function normalizePm25(raw) {
  return {
    advice: raw?.advice ?? "",
    aqi: raw?.aqi ?? "--",
    citycount: Number.isFinite(raw?.citycount) ? raw.citycount : 0,
    cityrank: Number.isFinite(raw?.cityrank) ? raw.cityrank : 0,
    co: raw?.co ?? "",
    color: raw?.color ?? "",
    level: raw?.level ?? "",
    no2: raw?.no2 ?? "",
    o3: raw?.o3 ?? "",
    pm10: raw?.pm10 ?? "",
    pm25: raw?.pm25 ?? "",
    quality: raw?.quality ?? "",
    so2: raw?.so2 ?? "",
    timestamp: raw?.timestamp ?? "",
    upDateTime: raw?.upDateTime ?? "",
  };
}

function resolvePm25(aq, fallbackTime) {
  if (aq) {
    return normalizePm25({
      ...aq,
      upDateTime: aq.upDateTime || fallbackTime,
    });
  }
  return normalizePm25({
    aqi: "--",
    quality: "",
    upDateTime: fallbackTime,
  });
}

function metEntrySymbol(entry, preferSixHour) {
  const data = entry?.data;
  if (!data) return "";
  if (preferSixHour) {
    return (
      data.next_6_hours?.summary?.symbol_code ||
      data.next_1_hours?.summary?.symbol_code ||
      data.next_12_hours?.summary?.symbol_code ||
      ""
    );
  }
  return (
    data.next_1_hours?.summary?.symbol_code ||
    data.next_6_hours?.summary?.symbol_code ||
    data.next_12_hours?.summary?.symbol_code ||
    ""
  );
}

function buildOpenMeteoWeather(city, om, aq) {
  const daily = om.daily;
  const current = om.current;
  const n = daily.time.length;
  const curWindDir = windDirectionZh(current.wind_direction_10m ?? 0);
  const curWindLevel = windSpeedToLevel(current.wind_speed_10m ?? 0);

  const weathers = [];
  for (let i = 0; i < n; i++) {
    const dayC = roundInt(daily.temperature_2m_max[i]);
    const nightC = roundInt(daily.temperature_2m_min[i]);
    const dayF = (dayC * 9) / 5 + 32;
    const nightF = (nightC * 9) / 5 + 32;

    const domDir = daily.wind_direction_10m_dominant?.[i];
    const maxWs = daily.wind_speed_10m_max?.[i];

    weathers.push({
      date: daily.time[i],
      img: String(daily.weather_code[i]),
      sun_down_time: extractHHMM(daily.sunset?.[i] ?? ""),
      sun_rise_time: extractHHMM(daily.sunrise?.[i] ?? ""),
      temp_day_c: String(dayC),
      temp_day_f: dayF.toFixed(1),
      temp_night_c: String(nightC),
      temp_night_f: nightF.toFixed(1),
      wd: isFiniteNumber(domDir) ? windDirectionZh(domDir) : curWindDir,
      weather: wmoCodeToZh(daily.weather_code[i]),
      week: dateToChineseWeekday(daily.time[i]),
      ws: isFiniteNumber(maxWs) ? windSpeedToLevel(maxWs) : curWindLevel,
    });
  }

  const curTime = normalizeDateTime(current.time);

  return {
    status: 0,
    alarms: [],
    city: city.name,
    cityid: city.id,
    indexes: [],
    pm25: resolvePm25(aq, curTime),
    provinceName: city.province,
    realtime: {
      img: String(current.weather_code ?? 0),
      sD: String(roundInt(current.relative_humidity_2m ?? 0)),
      sendibleTemp: String(roundInt(current.apparent_temperature ?? 0)),
      temp: String(roundInt(current.temperature_2m ?? 0)),
      time: curTime,
      wD: curWindDir,
      wS: curWindLevel,
      weather: wmoCodeToZh(current.weather_code),
      ziwaixian: "N/A",
    },
    weathers,
  };
}

function buildMetNorwayWeather(city, met, aq) {
  const series = met?.properties?.timeseries;
  if (!Array.isArray(series) || series.length === 0) return null;

  let realtime = null;
  let curTime = "";
  const dayOrder = [];
  const dayMap = new Map();

  for (const entry of series) {
    const parts = toCstParts(entry?.time);
    if (!parts) continue;
    const details = entry?.data?.instant?.details;
    if (!details) continue;

    if (!realtime && isFiniteNumber(details.air_temperature)) {
      curTime = parts.dateTime;
      const tempStr = String(roundInt(details.air_temperature));
      const humStr = isFiniteNumber(details.relative_humidity)
        ? String(roundInt(details.relative_humidity))
        : "0";
      const windDeg = isFiniteNumber(details.wind_from_direction)
        ? details.wind_from_direction
        : 0;
      const windMS = isFiniteNumber(details.wind_speed) ? details.wind_speed : 0;
      const sym = metEntrySymbol(entry, false);
      realtime = {
        img: metSymbolBase(sym),
        sD: humStr,
        sendibleTemp: tempStr,
        temp: tempStr,
        time: curTime,
        wD: windDirectionZh(windDeg),
        wS: windSpeedToLevel(windMS * 3.6),
        weather: metSymbolToZh(sym),
        ziwaixian: "N/A",
      };
    }

    let bucket = dayMap.get(parts.date);
    if (!bucket) {
      bucket = {
        date: parts.date,
        hasTemp: false,
        minTemp: Infinity,
        maxTemp: -Infinity,
        hasWind: false,
        maxWindMS: -Infinity,
        maxWindDeg: 0,
        bestSymbol: "",
        bestHourDiff: 99,
      };
      dayMap.set(parts.date, bucket);
      dayOrder.push(parts.date);
    }

    if (isFiniteNumber(details.air_temperature)) {
      const t = details.air_temperature;
      bucket.hasTemp = true;
      if (t < bucket.minTemp) bucket.minTemp = t;
      if (t > bucket.maxTemp) bucket.maxTemp = t;
    }

    if (isFiniteNumber(details.wind_speed)) {
      const ws = details.wind_speed;
      if (!bucket.hasWind || ws >= bucket.maxWindMS) {
        bucket.hasWind = true;
        bucket.maxWindMS = ws;
        if (isFiniteNumber(details.wind_from_direction)) {
          bucket.maxWindDeg = details.wind_from_direction;
        }
      }
    }

    const sym = metEntrySymbol(entry, true);
    if (sym) {
      const diff = Math.abs(parts.hour - 12);
      if (diff < bucket.bestHourDiff) {
        bucket.bestHourDiff = diff;
        bucket.bestSymbol = sym;
      }
    }
  }

  if (!realtime) return null;

  const weathers = [];
  for (const dateStr of dayOrder) {
    if (weathers.length >= 7) break;
    const b = dayMap.get(dateStr);
    if (!b || !b.hasTemp) continue;

    const dayC = roundInt(b.maxTemp);
    const nightC = roundInt(b.minTemp);
    const dayF = (dayC * 9) / 5 + 32;
    const nightF = (nightC * 9) / 5 + 32;

    const wd = b.hasWind ? windDirectionZh(b.maxWindDeg) : realtime.wD;
    const ws = b.hasWind ? windSpeedToLevel(b.maxWindMS * 3.6) : realtime.wS;

    weathers.push({
      date: dateStr,
      img: metSymbolBase(b.bestSymbol),
      sun_down_time: "",
      sun_rise_time: "",
      temp_day_c: String(dayC),
      temp_day_f: dayF.toFixed(1),
      temp_night_c: String(nightC),
      temp_night_f: nightF.toFixed(1),
      wd,
      weather: metSymbolToZh(b.bestSymbol),
      week: dateToChineseWeekday(dateStr),
      ws,
    });
  }

  if (weathers.length < 2) return null;

  return {
    status: 0,
    alarms: [],
    city: city.name,
    cityid: city.id,
    indexes: [],
    pm25: resolvePm25(aq, curTime),
    provinceName: city.province,
    realtime,
    weathers,
  };
}

export class WeatherService {
  constructor({
    store,
    cacheTTLMs = 30 * 60 * 1000,
    upstreamTimeoutMs = 4500,
    openMeteoURL = DEFAULT_OPEN_METEO_URL,
    openMeteoAQURL = DEFAULT_OPEN_METEO_AQ_URL,
    metNorwayURL = DEFAULT_MET_NORWAY_URL,
    userAgent = DEFAULT_WEATHER_USER_AGENT,
    fetchImpl = globalThis.fetch,
    now = () => Date.now(),
  }) {
    this.store = store;
    this.cacheTTLMs = cacheTTLMs > 0 ? cacheTTLMs : 30 * 60 * 1000;
    this.upstreamTimeoutMs = upstreamTimeoutMs > 0 ? upstreamTimeoutMs : 4500;
    this.openMeteoURL = openMeteoURL || DEFAULT_OPEN_METEO_URL;
    this.openMeteoAQURL = openMeteoAQURL || DEFAULT_OPEN_METEO_AQ_URL;
    this.metNorwayURL = metNorwayURL || DEFAULT_MET_NORWAY_URL;
    this.userAgent = userAgent || DEFAULT_WEATHER_USER_AGENT;
    this.fetchImpl = fetchImpl;
    this.now = now;
  }

  async fetchByKey(key) {
    const trimmed = String(key ?? "").trim();
    if (!trimmed) throw new CityNotFoundError();

    const city = this.store.findCityByKey(trimmed);
    if (!city) {
      throw new CityNotFoundError();
    }
    return this._fetchByCity(city);
  }

  async fetchById(rawID) {
    const cityID = stripCNPrefix(String(rawID ?? "").trim());
    if (!isNineDigitID(cityID)) {
      throw new CityNotFoundError();
    }
    const city = this.store.getCityById(cityID);
    if (!city) {
      throw new CityNotFoundError();
    }
    return this._fetchByCity(city);
  }

  async _fetchByCity(city) {
    const nowMs = this.now();
    const cached = await this.store.getWeatherCache(city.id);
    if (cached && cached.payload && nowMs - cached.updatedAt < this.cacheTTLMs) {
      return cached.payload;
    }

    // Primary: Fetch Open-Meteo Forecast AND Open-Meteo Air Quality in parallel.
    const [forecastSettled, aqSettled] = await Promise.allSettled([
      this._fetchOpenMeteoForecast(city),
      this._fetchOpenMeteoAQ(city),
    ]);

    const forecast =
      forecastSettled.status === "fulfilled" ? forecastSettled.value : null;
    const aq = aqSettled.status === "fulfilled" ? aqSettled.value : null;

    let result = null;
    if (forecast) {
      result = buildOpenMeteoWeather(city, forecast, aq);
    } else {
      // Fallback: MET Norway paired with parallel Open-Meteo AQ result if it succeeded.
      const met = await this._fetchMetNorway(city);
      if (met) {
        result = buildMetNorwayWeather(city, met, aq);
      }
    }

    if (!result) {
      // Stale-cache fallback if TTL expired and both upstreams failed.
      if (cached && cached.payload) {
        return cached.payload;
      }
      throw new UpstreamUnavailableError();
    }

    await this.store.putWeatherCache(city.id, result, nowMs);
    return result;
  }

  async _fetchJSON(endpoint) {
    const resp = await this.fetchImpl(endpoint, {
      method: "GET",
      headers: {
        "User-Agent": this.userAgent,
        Accept: "application/json",
      },
      signal: AbortSignal.timeout(this.upstreamTimeoutMs),
    });
    if (!resp.ok) return null;
    return await resp.json();
  }

  async _fetchOpenMeteoForecast(city) {
    try {
      const u = new URL(this.openMeteoURL);
      u.searchParams.set("latitude", Number(city.lat).toFixed(4));
      u.searchParams.set("longitude", Number(city.lon).toFixed(4));
      u.searchParams.set(
        "current",
        "temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m,wind_direction_10m",
      );
      u.searchParams.set(
        "daily",
        "weather_code,temperature_2m_max,temperature_2m_min,sunrise,sunset,wind_direction_10m_dominant,wind_speed_10m_max",
      );
      u.searchParams.set("timezone", "Asia/Shanghai");
      u.searchParams.set("forecast_days", "7");

      const om = await this._fetchJSON(u.toString());
      const daily = om?.daily;
      const current = om?.current;
      const n = Array.isArray(daily?.time) ? daily.time.length : 0;
      if (
        !current ||
        n < 2 ||
        !Array.isArray(daily.weather_code) ||
        daily.weather_code.length < n ||
        !Array.isArray(daily.temperature_2m_max) ||
        daily.temperature_2m_max.length < n ||
        !Array.isArray(daily.temperature_2m_min) ||
        daily.temperature_2m_min.length < n
      ) {
        return null;
      }
      return om;
    } catch {
      return null;
    }
  }

  async _fetchOpenMeteoAQ(city) {
    try {
      const u = new URL(this.openMeteoAQURL);
      u.searchParams.set("latitude", Number(city.lat).toFixed(4));
      u.searchParams.set("longitude", Number(city.lon).toFixed(4));
      u.searchParams.set(
        "current",
        "us_aqi,pm2_5,pm10,carbon_monoxide,nitrogen_dioxide,sulphur_dioxide,ozone",
      );
      u.searchParams.set("timezone", "Asia/Shanghai");

      const aq = await this._fetchJSON(u.toString());
      const cur = aq?.current;
      if (!cur || !isFiniteNumber(cur.us_aqi) || cur.us_aqi < 0) {
        return null;
      }
      const aqiVal = roundInt(cur.us_aqi);
      const { quality, level } = aqiToChineseQuality(aqiVal);
      return {
        aqi: String(aqiVal),
        quality,
        level,
        pm25: formatMetricInt(cur.pm2_5),
        pm10: formatMetricInt(cur.pm10),
        co: formatMetricInt(cur.carbon_monoxide),
        no2: formatMetricInt(cur.nitrogen_dioxide),
        so2: formatMetricInt(cur.sulphur_dioxide),
        o3: formatMetricInt(cur.ozone),
        upDateTime: normalizeDateTime(cur.time),
      };
    } catch {
      return null;
    }
  }

  async _fetchMetNorway(city) {
    try {
      const u = new URL(this.metNorwayURL);
      u.searchParams.set("lat", Number(city.lat).toFixed(4));
      u.searchParams.set("lon", Number(city.lon).toFixed(4));

      const met = await this._fetchJSON(u.toString());
      const series = met?.properties?.timeseries;
      if (!Array.isArray(series) || series.length === 0) {
        return null;
      }
      return met;
    } catch {
      return null;
    }
  }
}
