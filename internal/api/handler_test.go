package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"searchlite-backend/internal/config"
	"searchlite-backend/internal/discover"
	"searchlite-backend/internal/model"
	"searchlite-backend/internal/store"
	"searchlite-backend/internal/weather"
)

type testEnv struct {
	server    *Server
	handler   http.Handler
	store     *store.SQLiteStore
	meteoSrv  *httptest.Server
	aqSrv     *httptest.Server
	metSrv    *httptest.Server
	meteoFail bool
	aqFail    bool
	metFail   bool
}

func setupTestEnv(t *testing.T, modifyCfg func(*config.Config)) *testEnv {
	t.Helper()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	env := &testEnv{store: st}

	env.meteoSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if env.meteoFail {
			http.Error(w, "meteo failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"current": {"time": "2026-12-04T12:00", "temperature_2m": 22.8, "relative_humidity_2m": 40, "apparent_temperature": 21.5, "weather_code": 0, "wind_speed_10m": 10.0, "wind_direction_10m": 0},
			"daily": {
				"time": ["2026-12-04","2026-12-05","2026-12-06","2026-12-07","2026-12-08"],
				"weather_code": [0, 2, 61, 3, 95],
				"temperature_2m_max": [25.1, 22.3, 19.7, 17.0, 21.4],
				"temperature_2m_min": [12.4, 13.1, 10.2, 9.5, 11.8],
				"sunrise": ["2026-12-04T07:00","2026-12-05T07:01","2026-12-06T07:02","2026-12-07T07:03","2026-12-08T07:04"],
				"sunset": ["2026-12-04T17:10","2026-12-05T17:10","2026-12-06T17:10","2026-12-07T17:10","2026-12-08T17:10"],
				"wind_direction_10m_dominant": [0, 90, 180, 270, 45],
				"wind_speed_10m_max": [10.0, 15.0, 20.0, 8.0, 25.0]
			}
		}`))
	}))
	t.Cleanup(env.meteoSrv.Close)

	env.aqSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if env.aqFail {
			http.Error(w, "aq failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"current": {
				"time": "2026-12-04T12:00",
				"us_aqi": 42,
				"pm2_5": 11.2,
				"pm10": 24.8,
				"carbon_monoxide": 300.0,
				"nitrogen_dioxide": 14.5,
				"sulphur_dioxide": 4.2,
				"ozone": 58.1
			}
		}`))
	}))
	t.Cleanup(env.aqSrv.Close)

	env.metSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if env.metFail {
			http.Error(w, "met failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"properties": {
				"timeseries": [
					{"time":"2026-12-04T04:00:00Z","data":{"instant":{"details":{"air_temperature":18.2,"relative_humidity":60.0,"wind_from_direction":180.0,"wind_speed":3.0}},"next_1_hours":{"summary":{"symbol_code":"lightrain"}}}},
					{"time":"2026-12-05T04:00:00Z","data":{"instant":{"details":{"air_temperature":21.0,"relative_humidity":55.0,"wind_from_direction":90.0,"wind_speed":2.5}},"next_6_hours":{"summary":{"symbol_code":"clearsky_day"}}}},
					{"time":"2026-12-06T04:00:00Z","data":{"instant":{"details":{"air_temperature":19.0,"relative_humidity":65.0,"wind_from_direction":0.0,"wind_speed":4.0}},"next_6_hours":{"summary":{"symbol_code":"cloudy"}}}}
				]
			}
		}`))
	}))
	t.Cleanup(env.metSrv.Close)

	cfg := config.Config{
		Addr:                    ":0",
		DBPath:                  ":memory:",
		AutoApprove:             true,
		AutoDiscover:            false,
		AdminToken:              "secret-admin-token",
		WeatherCacheTTL:         30 * time.Minute,
		WeatherUpstreamTimeout:  3 * time.Second,
		OpenMeteoURL:            env.meteoSrv.URL,
		OpenMeteoAQURL:          env.aqSrv.URL,
		MetNorwayURL:            env.metSrv.URL,
		WeatherUserAgent:        config.DefaultWeatherUserAgent,
		SubmitRateLimitPerMin:   10,
		DiscoverRateLimitPerMin: 30,
		Version:                 config.ServiceVersion,
	}
	if modifyCfg != nil {
		modifyCfg(&cfg)
	}

	weatherSvc := weather.NewService(weather.Options{
		Store:          st,
		CacheTTL:       cfg.WeatherCacheTTL,
		OpenMeteoURL:   cfg.OpenMeteoURL,
		OpenMeteoAQURL: cfg.OpenMeteoAQURL,
		MetNorwayURL:   cfg.MetNorwayURL,
		UserAgent:      cfg.WeatherUserAgent,
	})
	env.server = NewServer(cfg, st, weatherSvc)
	env.handler = env.server.Handler()
	return env
}

func TestHealthz(t *testing.T) {
	env := setupTestEnv(t, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp model.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal healthz: %v", err)
	}
	if resp.Status != "ok" || resp.Service != "searchlite-backend" || resp.Version != "1.1.0" {
		t.Fatalf("unexpected healthz response: %+v", resp)
	}
}

func TestSearchProvidersContract(t *testing.T) {
	env := setupTestEnv(t, nil)

	for _, endpoint := range []string{"/api/v1/search-providers?key=知乎", "/api/v1/search-providers?key=zhihu"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, endpoint, nil)
		env.handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", endpoint, rec.Code)
		}
		var list []model.CustomerSearchProvider
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("%s: unmarshal CustomerSearchProvider[]: %v", endpoint, err)
		}
		if len(list) == 0 || list[0].Name != "知乎" || !strings.Contains(list[0].URL, "%s") || list[0].IsSafe != 1 {
			t.Fatalf("%s: unexpected result: %+v", endpoint, list)
		}
	}

	// Non-matching query must return JSON [] (never null).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=no_such_engine_xyz", nil)
	env.handler.ServeHTTP(rec, req)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected [], got %s", rec.Body.String())
	}

	// Unknown routes return 404.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/unknown", nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown route: expected 404, got %d", rec.Code)
	}
}

func TestSubmitPagePrefillAndXSS(t *testing.T) {
	env := setupTestEnv(t, nil)

	u := "/submit?name=" + url.QueryEscape("A&B<script>") +
		"&url=" + url.QueryEscape("https://example.com/s?a=1&q=%s")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, u, nil)
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, `value="A&amp;B&lt;script&gt;"`) {
		t.Fatalf("expected standard UTF-8 query decoded and HTML-escaped name, got:\n%s", body)
	}
	if !strings.Contains(body, `value="https://example.com/s?a=1&amp;q=%s"`) {
		t.Fatalf("expected prefilled URL in form input, got:\n%s", body)
	}
	if strings.Contains(body, `id="server-password"`) {
		t.Fatalf("password input should NOT render when SERVER_PASSWORD is unset")
	}
}

func TestSubmitProviderValidationAutoApproveAndRateLimit(t *testing.T) {
	env := setupTestEnv(t, func(cfg *config.Config) {
		cfg.AutoApprove = true
		cfg.SubmitRateLimitPerMin = 5
	})

	// 1. Invalid URLs & empty name rejected with 400.
	badPayloads := []string{
		`{"name":"","url":"https://example.com/?q=%s"}`,
		`{"name":"NoPlaceholder","url":"https://example.com/?q=abc"}`,
		`{"name":"BadScheme","url":"javascript:alert(%s)"}`,
	}
	for _, payload := range badPayloads {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.1:1234"
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %s: expected 400, got %d (%s)", payload, rec.Code, rec.Body.String())
		}
	}

	// 2. Valid JSON submission succeeds and is immediately searchable.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(`{"name":"SearXNG","url":"https://searx.example.com/search?q=%s","aliases":"searx sx"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.1:1234"
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. Duplicate submission returns 409 Conflict.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(`{"name":"SearXNG","url":"https://searx.example.com/search?q=%s"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.1:1234"
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate, got %d", rec.Code)
	}

	// 4. 6th request from same IP exceeds rate limit (5/min) -> 429.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(`{"name":"Another","url":"https://other.example.com/?q=%s"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.1:1234"
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after rate limit, got %d", rec.Code)
	}

	// 5. Form-urlencoded from different IP works too.
	form := url.Values{}
	form.Set("name", "FormEngine")
	form.Set("url", "https://form.example.com/?s=%s")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "10.0.0.2:1234"
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for form submission, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Verify SearXNG appears in public autocomplete endpoint.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=searx", nil)
	env.handler.ServeHTTP(rec, req)
	var list []model.CustomerSearchProvider
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal autocomplete: %v", err)
	}
	if len(list) == 0 || list[0].Name != "SearXNG" {
		t.Fatalf("expected SearXNG in autocomplete, got %+v", list)
	}
}

func TestPendingModerationAndAdminAPI(t *testing.T) {
	env := setupTestEnv(t, func(cfg *config.Config) {
		cfg.AutoApprove = false
		cfg.AdminToken = "top-secret"
	})

	// Submit provider while AUTO_APPROVE=false -> 202 pending.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(`{"name":"PendingEngine","url":"https://pending.example.com/?q=%s"}`))
	req.Header.Set("Content-Type", "application/json")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d (%s)", rec.Code, rec.Body.String())
	}
	var createdResp struct {
		Status   string                     `json:"status"`
		Provider model.SearchProviderRecord `json:"provider"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdResp); err != nil {
		t.Fatalf("unmarshal submit resp: %v", err)
	}
	if createdResp.Status != "pending" || createdResp.Provider.Approved {
		t.Fatalf("expected pending provider, got %+v", createdResp)
	}

	// Public autocomplete must NOT return pending provider.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=PendingEngine", nil)
	env.handler.ServeHTTP(rec, req)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("pending provider leaked to public search: %s", rec.Body.String())
	}

	// Admin endpoints reject missing/bad token.
	for _, hdr := range []string{"", "Bearer wrong"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/search-providers", nil)
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: expected 401, got %d", hdr, rec.Code)
		}
	}

	// Admin lists pending providers using X-Admin-Token.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/search-providers?status=pending", nil)
	req.Header.Set("X-Admin-Token", "top-secret")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin list pending expected 200, got %d", rec.Code)
	}
	var listResp struct {
		Providers []model.SearchProviderRecord `json:"providers"`
		Total     int                          `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal admin list: %v", err)
	}
	if listResp.Total != 1 || listResp.Providers[0].ID != createdResp.Provider.ID {
		t.Fatalf("expected 1 pending provider, got %+v", listResp)
	}

	// Admin approves provider via POST /api/v1/admin/search-providers with Bearer token.
	approveBody := fmt.Sprintf(`{"id":%d,"action":"approve","isSafe":1}`, createdResp.Provider.ID)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/search-providers", bytes.NewBufferString(approveBody))
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("Content-Type", "application/json")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin approve expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Now visible in public autocomplete.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=PendingEngine", nil)
	env.handler.ServeHTTP(rec, req)
	var pubList []model.CustomerSearchProvider
	_ = json.Unmarshal(rec.Body.Bytes(), &pubList)
	if len(pubList) != 1 || pubList[0].Name != "PendingEngine" {
		t.Fatalf("expected approved provider in public search, got %+v", pubList)
	}

	// Admin deletes provider.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/admin/search-providers/%d", createdResp.Provider.ID), nil)
	req.Header.Set("Authorization", "Bearer top-secret")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin delete expected 200, got %d", rec.Code)
	}

	// Deleted provider returns 404 on second delete.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/admin/search-providers?id=%d", createdResp.Provider.ID), nil)
	req.Header.Set("Authorization", "Bearer top-secret")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on deleting missing provider, got %d", rec.Code)
	}
}

func TestAdminDisabledWhenTokenEmpty(t *testing.T) {
	env := setupTestEnv(t, func(cfg *config.Config) {
		cfg.AdminToken = ""
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/search-providers", nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when ADMIN_TOKEN unset, got %d", rec.Code)
	}
}

func TestCitiesContractAndRanking(t *testing.T) {
	env := setupTestEnv(t, nil)

	cases := []struct {
		query  string
		wantID string
		wantNm string
	}{
		{"北京", "CN101010100", "北京"},
		{"北京市", "CN101010100", "北京"},
		{"beijing", "CN101010100", "北京"},
		{"bj", "CN101010100", "北京"},
		{"南昌", "CN101240101", "南昌"},
		{"西双版纳", "CN101291601", "景洪"},
		{"101280601", "CN101280601", "深圳"},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/cities?key="+url.QueryEscape(tc.query), nil)
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/api/v1/cities?key=%s: expected 200, got %d", tc.query, rec.Code)
		}
		var list []model.CityV2
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal CityV2[]: %v", err)
		}
		if len(list) == 0 || list[0].ID != tc.wantID || list[0].Name != tc.wantNm {
			t.Fatalf("/api/v1/cities?key=%s: want first={%s %s}, got %+v", tc.query, tc.wantID, tc.wantNm, list)
		}
	}

	// Unknown city returns empty JSON array.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/cities?key=不存在", nil)
	env.handler.ServeHTTP(rec, req)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected [], got %s", rec.Body.String())
	}
}

func TestWeatherEndpointsContract(t *testing.T) {
	env := setupTestEnv(t, nil)

	// 1. Weather by city name (Open-Meteo + parallel AQ primary).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather?key="+url.QueryEscape("北京"), nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var w model.WeatherV2
	if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
		t.Fatalf("unmarshal WeatherV2: %v", err)
	}
	if w.Status != 0 || w.City != "北京" || w.Realtime == nil || w.Realtime.Temp != "23" || w.Pm25 == nil || w.Pm25.AQI != "42" || w.Pm25.Quality != "优" || len(w.Weathers) < 2 {
		t.Fatalf("unexpected WeatherV2: %+v", w)
	}

	// 2. Direct /api/v1/weather/{cityId} route with MET Norway fallback when Open-Meteo fails.
	env.meteoFail = true
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/weather/101210101", nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var w2 model.WeatherV2
	if err := json.Unmarshal(rec.Body.Bytes(), &w2); err != nil {
		t.Fatalf("unmarshal fallback WeatherV2: %v", err)
	}
	if w2.Status != 0 || w2.City != "杭州" || w2.Realtime == nil || w2.Realtime.Weather != "小雨" || w2.Pm25 == nil || w2.Pm25.AQI != "42" || len(w2.Weathers) != 3 {
		t.Fatalf("unexpected fallback WeatherV2: %+v", w2)
	}

	// 3. Unknown city returns 200 {"status":-1}.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/weather?key="+url.QueryEscape("火星基地"), nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on unknown city, got %d", rec.Code)
	}
	var errResp model.WeatherErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Status != -1 {
		t.Fatalf("expected {\"status\":-1}, got %s", rec.Body.String())
	}

	// 4. Both upstreams failing returns 200 {"status":-1}.
	env.metFail = true
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/weather?key="+url.QueryEscape("深圳"), nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when upstreams fail, got %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Status != -1 {
		t.Fatalf("expected {\"status\":-1}, got %s", rec.Body.String())
	}
}

func TestServerPasswordProtectionAndAdminIndependence(t *testing.T) {
	const (
		serverPass = "my-private-pass-123"
		adminTok   = "distinct-admin-token-999"
	)

	env := setupTestEnv(t, func(cfg *config.Config) {
		cfg.ServerPassword = serverPass
		cfg.AdminToken = adminTok
		cfg.SubmitRateLimitPerMin = 2
	})

	protectedRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/healthz", ""},
		{http.MethodHead, "/healthz", ""},
		{http.MethodGet, "/api/v1/search-providers?key=zhihu", ""},
		{http.MethodPost, "/api/v1/search-providers", `{"name":"P1","url":"https://p1.example.com/?q=%s"}`},
		{http.MethodGet, "/api/v1/cities?key=beijing", ""},
		{http.MethodGet, "/api/v1/weather?key=beijing", ""},
		{http.MethodGet, "/api/v1/weather/101010100", ""},
	}

	// 1. Without password (or with query-string password!) -> 401 + no-store + WWW-Authenticate.
	for _, rt := range protectedRoutes {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
		if rt.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s (no auth): expected 401, got %d (%s)", rt.method, rt.path, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: expected Cache-Control: no-store on 401, got %q", rt.method, rt.path, rec.Header().Get("Cache-Control"))
		}
		if rec.Header().Get("WWW-Authenticate") != `Bearer realm="searchlite-backend"` {
			t.Fatalf("%s %s: expected WWW-Authenticate header, got %q", rt.method, rt.path, rec.Header().Get("WWW-Authenticate"))
		}
		if rt.method != http.MethodHead {
			var errBody map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] != "invalid or missing server password" {
				t.Fatalf("%s %s: unexpected 401 JSON body: %s", rt.method, rt.path, rec.Body.String())
			}
		}
	}

	// Query-string password MUST NOT be accepted.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz?password="+serverPass, nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("query-string password must be rejected with 401, got %d", rec.Code)
	}

	// 2. Auth runs BEFORE rate limiter on POST /api/v1/search-providers.
	for i := 0; i < 5; i++ {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader("not-even-json"))
		req.RemoteAddr = "192.0.2.55:1111"
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth POST #%d: expected 401 (before rate limiter / body decode), got %d", i, rec.Code)
		}
	}
	// Authenticated POST from the same IP still succeeds!
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/search-providers", strings.NewReader(`{"name":"AuthEngine","url":"https://auth.example.com/?q=%s"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Server-Password", serverPass)
	req.RemoteAddr = "192.0.2.55:1111"
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after unauth attempts didn't burn quota, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("expected Cache-Control: private, no-store on protected response, got %q", rec.Header().Get("Cache-Control"))
	}

	// 3. X-Server-Password and case-insensitive Authorization: Bearer both work, with private, no-store.
	for _, hdr := range [][2]string{
		{"X-Server-Password", serverPass},
		{"Authorization", "Bearer " + serverPass},
		{"Authorization", "bearer   " + serverPass + "  "},
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set(hdr[0], hdr[1])
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("header %s=%q: expected 200, got %d", hdr[0], hdr[1], rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("header %s: expected private, no-store, got %q", hdr[0], rec.Header().Get("Cache-Control"))
		}
	}

	// X-Server-Password takes precedence over Authorization.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/weather?key=北京", nil)
	req.Header.Set("X-Server-Password", serverPass)
	req.Header.Set("Authorization", "Bearer wrong-token")
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected X-Server-Password precedence -> 200, got %d", rec.Code)
	}

	// 4. GET /submit stays 200 OK with password input and NEVER embeds the actual secret.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/submit", nil)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/submit expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("/submit expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	html := rec.Body.String()
	if !strings.Contains(html, `id="server-password"`) || !strings.Contains(html, `type="password"`) {
		t.Fatalf("expected password field in /submit when SERVER_PASSWORD is set")
	}
	if !strings.Contains(html, "X-Server-Password") || !strings.Contains(html, "访问密码错误或未填写") {
		t.Fatalf("expected X-Server-Password JS handling and 401 message in /submit")
	}
	if strings.Contains(html, serverPass) {
		t.Fatalf("SECURITY BUG: /submit leaked SERVER_PASSWORD into HTML!")
	}

	// 5. ADMIN_TOKEN independence: admin route works with Bearer adminTok alone and rejects serverPass alone.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/search-providers", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin route with ADMIN_TOKEN Bearer alone expected 200, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/search-providers", nil)
	req.Header.Set("X-Server-Password", serverPass)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin route with only SERVER_PASSWORD expected 401, got %d", rec.Code)
	}

	// Admin token must NOT unlock SERVER_PASSWORD-protected routes.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/healthz with ADMIN_TOKEN expected 401, got %d", rec.Code)
	}
}

func TestSiteSearchAutoDiscoveryEndpoints(t *testing.T) {
	siteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
				<title>CrateIndex</title>
				<script type="application/ld+json">{"@type":"WebSite","name":"CrateIndex","potentialAction":{"@type":"SearchAction","target":"` + "http://" + r.Host + `/search?q={search_term_string}","query-input":"required name=search_term_string"}}</script>
			</head><body></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteSrv.Close()

	wikidataSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("action") == "wbsearchentities" {
			_, _ = w.Write([]byte(`{"search":[{"id":"Q4242"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"entities":{"Q4242":{"labels":{"en":{"value":"CrateIndex"}},"claims":{"P856":[{"mainsnak":{"datavalue":{"value":"` + siteSrv.URL + `"}}}]}}}}`))
	}))
	defer wikidataSrv.Close()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite failed: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		AutoApprove:             true,
		AutoDiscover:            true,
		ServerPassword:          "disc-pass",
		SubmitRateLimitPerMin:   10,
		DiscoverRateLimitPerMin: 30,
		Version:                 config.ServiceVersion,
	}
	discSvc := discover.NewService(discover.Options{
		HTTPClient:        siteSrv.Client(),
		WikidataAPIURL:    wikidataSrv.URL,
		AllowPrivateHosts: true,
		CacheTTL:          time.Hour,
	})
	srv := NewServerWithDiscover(cfg, st, nil, discSvc)
	handler := srv.Handler()

	// 1. /api/v1/search-providers/discover requires SERVER_PASSWORD when set
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/search-providers/discover?key=CrateIndex", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without password, got %d", rec.Code)
	}

	// 2. Authorized /discover returns structured JSON-LD discovery result
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers/discover?key=CrateIndex", nil)
	req.Header.Set("X-Server-Password", "disc-pass")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var discResp model.DiscoverResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &discResp); err != nil {
		t.Fatalf("unmarshal discover response: %v", err)
	}
	if len(discResp.Providers) != 1 || discResp.Providers[0].Name != "CrateIndex" || discResp.Providers[0].Source != "jsonld" || !strings.HasSuffix(discResp.Providers[0].URL, "/search?q=%s") {
		t.Fatalf("unexpected discover response: %+v", discResp)
	}

	// 3. Seamless auto-discovery inside GET /api/v1/search-providers?key=CrateIndex returns Android CustomerSearchProvider[]
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=CrateIndex", nil)
	req.Header.Set("X-Server-Password", "disc-pass")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var list []model.CustomerSearchProvider
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal CustomerSearchProvider[]: %v", err)
	}
	if len(list) != 1 || list[0].Name != "CrateIndex" || !strings.HasSuffix(list[0].URL, "/search?q=%s") {
		t.Fatalf("expected seamless auto-discovered provider, got %+v", list)
	}

	// 4. discover=0 opts out of live auto-discovery
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search-providers?key=CrateIndex&discover=0", nil)
	req.Header.Set("X-Server-Password", "disc-pass")
	handler.ServeHTTP(rec, req)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected [] when discover=0, got %s", rec.Body.String())
	}
}
