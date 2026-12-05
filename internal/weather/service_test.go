package weather

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"searchlite-backend/internal/model"
	"searchlite-backend/internal/store"
)

const sampleOpenMeteoJSON = `{
  "current": {
    "time": "2026-12-04T14:00",
    "temperature_2m": 21.6,
    "relative_humidity_2m": 55,
    "apparent_temperature": 20.4,
    "weather_code": 2,
    "wind_speed_10m": 13.5,
    "wind_direction_10m": 45
  },
  "daily": {
    "time": ["2026-12-04","2026-12-05","2026-12-06","2026-12-07","2026-12-08","2026-12-09","2026-12-10"],
    "weather_code": [2, 0, 61, 3, 95, 71, 45],
    "temperature_2m_max": [22.4, 24.1, 18.2, 16.9, 19.0, 5.2, 8.7],
    "temperature_2m_min": [11.3, 12.6, 9.8, 7.1, 10.4, -1.3, -0.4],
    "sunrise": ["2026-12-04T07:15","2026-12-05T07:16","2026-12-06T07:17","2026-12-07T07:18","2026-12-08T07:19","2026-12-09T07:20","2026-12-10T07:21"],
    "sunset": ["2026-12-04T16:50","2026-12-05T16:50","2026-12-06T16:50","2026-12-07T16:50","2026-12-08T16:50","2026-12-09T16:50","2026-12-10T16:50"],
    "wind_direction_10m_dominant": [90, 180, 270, 0, 135, 225, 315],
    "wind_speed_10m_max": [8.0, 15.0, 25.0, 32.0, 42.0, 5.0, 18.0]
  }
}`

const sampleOpenMeteoAQJSON = `{
  "current": {
    "time": "2026-12-04T14:00",
    "us_aqi": 142,
    "pm2_5": 52.4,
    "pm10": 88.6,
    "carbon_monoxide": 910.2,
    "nitrogen_dioxide": 34.7,
    "sulphur_dioxide": 12.3,
    "ozone": 61.8
  }
}`

const sampleMetNorwayJSON = `{
  "type": "Feature",
  "properties": {
    "meta": {
      "updated_at": "2026-12-04T06:00:00Z",
      "units": { "air_temperature": "celsius", "wind_speed": "m/s" }
    },
    "timeseries": [
      {"time":"2026-12-04T04:00:00Z","data":{"instant":{"details":{"air_temperature":18.4,"relative_humidity":62.0,"wind_from_direction":180.0,"wind_speed":4.0}},"next_1_hours":{"summary":{"symbol_code":"clearsky_day"}},"next_6_hours":{"summary":{"symbol_code":"clearsky_day"}}}},
      {"time":"2026-12-04T12:00:00Z","data":{"instant":{"details":{"air_temperature":11.2,"relative_humidity":70.0,"wind_from_direction":190.0,"wind_speed":2.0}},"next_1_hours":{"summary":{"symbol_code":"fair_night"}}}},
      {"time":"2026-12-05T04:00:00Z","data":{"instant":{"details":{"air_temperature":20.6,"relative_humidity":58.0,"wind_from_direction":90.0,"wind_speed":6.5}},"next_6_hours":{"summary":{"symbol_code":"partlycloudy_day"}}}},
      {"time":"2026-12-05T12:00:00Z","data":{"instant":{"details":{"air_temperature":10.1,"relative_humidity":65.0,"wind_from_direction":90.0,"wind_speed":3.0}},"next_6_hours":{"summary":{"symbol_code":"cloudy"}}}},
      {"time":"2026-12-06T04:00:00Z","data":{"instant":{"details":{"air_temperature":16.0,"relative_humidity":80.0,"wind_from_direction":0.0,"wind_speed":3.5}},"next_6_hours":{"summary":{"symbol_code":"lightrain"}}}},
      {"time":"2026-12-06T12:00:00Z","data":{"instant":{"details":{"air_temperature":8.4,"relative_humidity":85.0,"wind_from_direction":0.0,"wind_speed":2.0}},"next_6_hours":{"summary":{"symbol_code":"rain"}}}},
      {"time":"2026-12-07T04:00:00Z","data":{"instant":{"details":{"air_temperature":14.5,"relative_humidity":90.0,"wind_from_direction":270.0,"wind_speed":8.5}},"next_6_hours":{"summary":{"symbol_code":"heavyrainandthunder"}}}},
      {"time":"2026-12-08T04:00:00Z","data":{"instant":{"details":{"air_temperature":9.0,"relative_humidity":75.0,"wind_from_direction":315.0,"wind_speed":5.0}},"next_6_hours":{"summary":{"symbol_code":"fog"}}}},
      {"time":"2026-12-09T04:00:00Z","data":{"instant":{"details":{"air_temperature":2.2,"relative_humidity":72.0,"wind_from_direction":45.0,"wind_speed":4.5}},"next_6_hours":{"summary":{"symbol_code":"lightsnow"}}}},
      {"time":"2026-12-10T04:00:00Z","data":{"instant":{"details":{"air_temperature":-0.4,"relative_humidity":78.0,"wind_from_direction":225.0,"wind_speed":7.0}},"next_6_hours":{"summary":{"symbol_code":"heavysnow"}}}},
      {"time":"2026-12-11T04:00:00Z","data":{"instant":{"details":{"air_temperature":4.0,"relative_humidity":60.0,"wind_from_direction":180.0,"wind_speed":2.0}},"next_6_hours":{"summary":{"symbol_code":"cloudy"}}}}
    ]
  }
}`

func newTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestWeatherOpenMeteoParallelAQAndCacheTTL(t *testing.T) {
	st := newTestStore(t)

	var omHits atomic.Int32
	var aqHits atomic.Int32
	var gotDailyQuery atomic.Value
	var gotUA atomic.Value

	omSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		omHits.Add(1)
		gotDailyQuery.Store(r.URL.Query().Get("daily"))
		gotUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoJSON))
	}))
	defer omSrv.Close()

	aqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aqHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoAQJSON))
	}))
	defer aqSrv.Close()

	currentTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc := NewService(Options{
		Store:          st,
		CacheTTL:       30 * time.Minute,
		OpenMeteoURL:   omSrv.URL,
		OpenMeteoAQURL: aqSrv.URL,
		UserAgent:      "TestAgent/2.0",
		Now:            func() time.Time { return currentTime },
	})

	// First call fetches Open-Meteo Forecast & AQ in parallel.
	data, err := svc.FetchByKey(context.Background(), "北京")
	if err != nil {
		t.Fatalf("FetchByKey(北京) failed: %v", err)
	}
	if omHits.Load() != 1 || aqHits.Load() != 1 {
		t.Fatalf("expected 1 forecast + 1 AQ hit, got forecast=%d aq=%d", omHits.Load(), aqHits.Load())
	}
	if dq, _ := gotDailyQuery.Load().(string); !strings.Contains(dq, "wind_direction_10m_dominant") || !strings.Contains(dq, "wind_speed_10m_max") {
		t.Fatalf("expected daily query to request dominant wind direction & max wind speed, got %q", dq)
	}
	if ua, _ := gotUA.Load().(string); ua != "TestAgent/2.0" {
		t.Fatalf("expected User-Agent TestAgent/2.0, got %q", ua)
	}

	var parsed model.WeatherV2
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal WeatherV2: %v", err)
	}
	if parsed.Status != 0 || parsed.City != "北京" || parsed.CityID != "101010100" {
		t.Fatalf("unexpected header: status=%d city=%q cityid=%q", parsed.Status, parsed.City, parsed.CityID)
	}
	if parsed.Pm25 == nil || parsed.Pm25.AQI != "142" || parsed.Pm25.Quality != "轻度污染" ||
		parsed.Pm25.PM25 != "52" || parsed.Pm25.PM10 != "89" || parsed.Pm25.CO != "910" ||
		parsed.Pm25.NO2 != "35" || parsed.Pm25.SO2 != "12" || parsed.Pm25.O3 != "62" {
		t.Fatalf("unexpected real AQ mapping: %+v", parsed.Pm25)
	}
	if parsed.Realtime == nil || parsed.Realtime.Temp != "22" || parsed.Realtime.Weather != "多云" || parsed.Realtime.WD != "东北风" || parsed.Realtime.WS != "3级" {
		t.Fatalf("unexpected realtime: %+v", parsed.Realtime)
	}
	if len(parsed.Weathers) != 7 {
		t.Fatalf("expected 7 daily entries, got %d", len(parsed.Weathers))
	}
	// Daily wind uses daily dominant direction & max wind speed (not copied from current).
	if parsed.Weathers[0].WD != "东风" || parsed.Weathers[0].WS != "2级" {
		t.Fatalf("expected day 0 daily wind 东风/2级, got %+v", parsed.Weathers[0])
	}
	if parsed.Weathers[1].WD != "南风" || parsed.Weathers[1].WS != "3级" {
		t.Fatalf("expected day 1 daily wind 南风/3级, got %+v", parsed.Weathers[1])
	}
	if parsed.Weathers[6].TempNightC != "0" {
		t.Fatalf("expected -0.4 rounded to 0 (no -0), got %q", parsed.Weathers[6].TempNightC)
	}

	// Second call within 30m TTL hits SQLite cache (no extra upstream hits).
	currentTime = currentTime.Add(15 * time.Minute)
	if _, err := svc.FetchByKey(context.Background(), "CN101010100"); err != nil {
		t.Fatalf("cached FetchByKey failed: %v", err)
	}
	if omHits.Load() != 1 || aqHits.Load() != 1 {
		t.Fatalf("expected cache hit with 1/1 hits, got forecast=%d aq=%d", omHits.Load(), aqHits.Load())
	}

	// Call after TTL expires hits upstream again.
	currentTime = currentTime.Add(20 * time.Minute)
	if _, err := svc.FetchByID(context.Background(), "101010100"); err != nil {
		t.Fatalf("post-TTL FetchByID failed: %v", err)
	}
	if omHits.Load() != 2 || aqHits.Load() != 2 {
		t.Fatalf("expected cache refresh with 2/2 hits, got forecast=%d aq=%d", omHits.Load(), aqHits.Load())
	}
}

func TestWeatherAQFailureBestEffortNoFakeQuality(t *testing.T) {
	st := newTestStore(t)

	omSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoJSON))
	}))
	defer omSrv.Close()

	aqFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "aq unavailable", http.StatusBadGateway)
	}))
	defer aqFailSrv.Close()

	svc := NewService(Options{
		Store:          st,
		OpenMeteoURL:   omSrv.URL,
		OpenMeteoAQURL: aqFailSrv.URL,
	})

	data, err := svc.FetchByKey(context.Background(), "南昌")
	if err != nil {
		t.Fatalf("expected weather to succeed even when AQ fails, got %v", err)
	}
	var w model.WeatherV2
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if w.Pm25 == nil || w.Pm25.AQI != "--" || w.Pm25.Quality != "" {
		t.Fatalf("expected fallback pm25 {aqi:--, quality:\"\"} (never fake 良), got %+v", w.Pm25)
	}
}

func TestWeatherFallbackToMetNorwayWithParallelAQ(t *testing.T) {
	st := newTestStore(t)

	omFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "open-meteo down", http.StatusBadGateway)
	}))
	defer omFailSrv.Close()

	aqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoAQJSON))
	}))
	defer aqSrv.Close()

	var metHits atomic.Int32
	var metUA atomic.Value
	metSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		metHits.Add(1)
		metUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleMetNorwayJSON))
	}))
	defer metSrv.Close()

	svc := NewService(Options{
		Store:          st,
		OpenMeteoURL:   omFailSrv.URL,
		OpenMeteoAQURL: aqSrv.URL,
		MetNorwayURL:   metSrv.URL,
	})

	data, err := svc.FetchByKey(context.Background(), "杭州")
	if err != nil {
		t.Fatalf("MET Norway fallback failed: %v", err)
	}
	if metHits.Load() != 1 {
		t.Fatalf("expected 1 MET Norway hit, got %d", metHits.Load())
	}
	if ua, _ := metUA.Load().(string); !strings.Contains(ua, "SearchLiteBackend/1.0") {
		t.Fatalf("expected compliant MET Norway User-Agent, got %q", ua)
	}

	var w model.WeatherV2
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatalf("unmarshal MET Norway WeatherV2: %v", err)
	}
	if w.Status != 0 || w.City != "杭州" || w.CityID != "101210101" {
		t.Fatalf("unexpected header: %+v", w)
	}
	// Paired with parallel Open-Meteo AQ!
	if w.Pm25 == nil || w.Pm25.AQI != "142" || w.Pm25.Quality != "轻度污染" {
		t.Fatalf("expected MET Norway fallback paired with parallel AQ, got %+v", w.Pm25)
	}
	if w.Realtime == nil || w.Realtime.Temp != "18" || w.Realtime.Weather != "晴" || w.Realtime.WD != "南风" || w.Realtime.WS != "3级" || w.Realtime.SD != "62" {
		t.Fatalf("unexpected MET Norway realtime: %+v", w.Realtime)
	}
	if len(w.Weathers) != 7 {
		t.Fatalf("expected 7 daily entries (capped from 8 days), got %d", len(w.Weathers))
	}
	if w.Weathers[0].Date != "2026-12-04" || w.Weathers[0].TempDayC != "18" || w.Weathers[0].TempNightC != "11" || w.Weathers[0].Weather != "晴" {
		t.Fatalf("unexpected day 0: %+v", w.Weathers[0])
	}
	if w.Weathers[1].Weather != "多云" || w.Weathers[2].Weather != "小雨" || w.Weathers[3].Weather != "雷阵雨" ||
		w.Weathers[4].Weather != "雾" || w.Weathers[5].Weather != "小雪" || w.Weathers[6].Weather != "大雪" {
		t.Fatalf("unexpected MET Norway daily weather mapping: %+v", w.Weathers)
	}
	for i, d := range w.Weathers {
		if strings.Contains(d.TempDayC, "°") || strings.Contains(d.TempNightC, "°") {
			t.Fatalf("day %d temps must not contain degree sign: %+v", i, d)
		}
	}
}

func TestWeatherStaleCacheFallbackWhenBothUpstreamsFail(t *testing.T) {
	st := newTestStore(t)

	var failAll atomic.Bool
	omSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAll.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoJSON))
	}))
	defer omSrv.Close()

	aqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAll.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenMeteoAQJSON))
	}))
	defer aqSrv.Close()

	metSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "met down", http.StatusServiceUnavailable)
	}))
	defer metSrv.Close()

	currentTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc := NewService(Options{
		Store:          st,
		CacheTTL:       30 * time.Minute,
		OpenMeteoURL:   omSrv.URL,
		OpenMeteoAQURL: aqSrv.URL,
		MetNorwayURL:   metSrv.URL,
		Now:            func() time.Time { return currentTime },
	})

	// Prime cache.
	initial, err := svc.FetchByKey(context.Background(), "上海")
	if err != nil {
		t.Fatalf("initial fetch failed: %v", err)
	}

	// Expire TTL and fail ALL upstreams -> stale cache must be returned instead of error.
	currentTime = currentTime.Add(2 * time.Hour)
	failAll.Store(true)

	stale, err := svc.FetchByKey(context.Background(), "上海")
	if err != nil {
		t.Fatalf("expected stale cache fallback, got error: %v", err)
	}
	if string(stale) != string(initial) {
		t.Fatalf("stale payload mismatch:\ngot:  %s\nwant: %s", string(stale), string(initial))
	}

	// Uncached city with both upstreams failing returns ErrUpstreamUnavailable.
	if _, err := svc.FetchByKey(context.Background(), "深圳"); !errors.Is(err, ErrUpstreamUnavailable) {
		t.Fatalf("expected ErrUpstreamUnavailable for uncached city, got %v", err)
	}
	// Unknown city returns ErrCityNotFound.
	if _, err := svc.FetchByKey(context.Background(), "不存在的城市xyz"); !errors.Is(err, ErrCityNotFound) {
		t.Fatalf("expected ErrCityNotFound, got %v", err)
	}
}

func TestAQIBucketsAndMetSymbols(t *testing.T) {
	aqiCases := []struct {
		aqi  int
		want string
	}{
		{0, "优"},
		{50, "优"},
		{51, "良"},
		{100, "良"},
		{101, "轻度污染"},
		{150, "轻度污染"},
		{151, "中度污染"},
		{200, "中度污染"},
		{201, "重度污染"},
		{300, "重度污染"},
		{301, "严重污染"},
	}
	for _, tc := range aqiCases {
		got, _ := aqiToChineseQuality(tc.aqi)
		if got != tc.want {
			t.Errorf("aqiToChineseQuality(%d) = %q, want %q", tc.aqi, got, tc.want)
		}
	}

	symCases := map[string]string{
		"clearsky_day":                "晴",
		"fair_night":                  "多云",
		"partlycloudy_polartwilight":  "多云",
		"cloudy":                      "阴",
		"fog":                         "雾",
		"lightrain":                   "小雨",
		"lightrainshowers_day":        "小雨",
		"rain":                        "中雨",
		"rainshowers_night":           "中雨",
		"heavyrain":                   "大雨",
		"heavyrainshowers_day":        "大雨",
		"rainandthunder":              "雷阵雨",
		"heavyrainshowersandthunder":  "雷阵雨",
		"lightsnow":                   "小雪",
		"snow":                        "中雪",
		"heavysnow":                   "大雪",
		"unknown_code":                "多云",
	}
	for sym, want := range symCases {
		if got := metSymbolToZh(sym); got != want {
			t.Errorf("metSymbolToZh(%q) = %q, want %q", sym, got, want)
		}
	}
}
