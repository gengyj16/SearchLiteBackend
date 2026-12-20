package api

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"searchlite-backend/internal/config"
	"searchlite-backend/internal/discover"
	"searchlite-backend/internal/model"
	"searchlite-backend/internal/store"
	"searchlite-backend/internal/weather"
)

// Server wires HTTP routes for SearchLite companion endpoints.
type Server struct {
	cfg             config.Config
	store           store.Store
	weather         *weather.Service
	discover        *discover.Service
	limiter         *RateLimiter
	discoverLimiter *RateLimiter
	mux             *http.ServeMux
}

// NewServer constructs a configured HTTP handler implementing all REST API & web endpoints.
func NewServer(cfg config.Config, st store.Store, weatherSvc *weather.Service) *Server {
	var discSvc *discover.Service
	if cfg.AutoDiscover {
		discSvc = discover.NewService(discover.Options{
			Timeout:        cfg.DiscoverTimeout,
			CacheTTL:       cfg.DiscoverCacheTTL,
			WikidataAPIURL: cfg.WikidataAPIURL,
		})
	}
	return NewServerWithDiscover(cfg, st, weatherSvc, discSvc)
}

// NewServerWithDiscover constructs an HTTP server with an explicit discovery service (used in tests & custom wiring).
func NewServerWithDiscover(cfg config.Config, st store.Store, weatherSvc *weather.Service, discSvc *discover.Service) *Server {
	discoverLimit := cfg.DiscoverRateLimitPerMin
	if discoverLimit <= 0 {
		discoverLimit = config.DefaultDiscoverRateLimitPerMin
	}
	s := &Server{
		cfg:             cfg,
		store:           st,
		weather:         weatherSvc,
		discover:        discSvc,
		limiter:         NewRateLimiter(cfg.SubmitRateLimitPerMin, time.Minute),
		discoverLimiter: NewRateLimiter(discoverLimit, time.Minute),
		mux:             http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.requireServerPassword(s.handleHealth))

	// Search provider directory & live site-search auto-discovery
	s.mux.HandleFunc("GET /api/v1/search-providers", s.requireServerPassword(s.handleSearchProviders))
	s.mux.HandleFunc("GET /api/v1/search-providers/discover", s.requireServerPassword(s.handleDiscoverProviders))
	s.mux.HandleFunc("POST /api/v1/search-providers", s.requireServerPassword(s.handleSubmitProvider))

	// Web submission form (stays public 200 OK; renders password input when protected)
	s.mux.HandleFunc("GET /submit", s.handleSubmitPage)

	// Admin search provider management (exclusively gated by ADMIN_TOKEN)
	s.mux.HandleFunc("GET /api/v1/admin/search-providers", s.requireAdmin(s.handleAdminListProviders))
	s.mux.HandleFunc("POST /api/v1/admin/search-providers", s.requireAdmin(s.handleAdminCreateOrApproveProvider))
	s.mux.HandleFunc("POST /api/v1/admin/search-providers/{id}/approve", s.requireAdmin(s.handleAdminApproveByPath))
	s.mux.HandleFunc("DELETE /api/v1/admin/search-providers/{id}", s.requireAdmin(s.handleAdminDeleteProvider))
	s.mux.HandleFunc("DELETE /api/v1/admin/search-providers", s.requireAdmin(s.handleAdminDeleteProvider))

	// City lookup
	s.mux.HandleFunc("GET /api/v1/cities", s.requireServerPassword(s.handleCities))

	// Weather query (by keyword or 9-digit city ID)
	s.mux.HandleFunc("GET /api/v1/weather", s.requireServerPassword(s.handleWeatherByKey))
	s.mux.HandleFunc("GET /api/v1/weather/{cityId}", s.requireServerPassword(s.handleWeatherByID))
}

// Handler returns the root http.Handler with recovery & access logging middleware.
func (s *Server) Handler() http.Handler {
	return s.recoverMiddleware(s.loggingMiddleware(s.mux))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	version := s.cfg.Version
	if version == "" {
		version = config.ServiceVersion
	}
	writeJSON(w, http.StatusOK, model.HealthResponse{
		Status:  "ok",
		Service: "searchlite-backend",
		Version: version,
	})
}

func (s *Server) handleSearchProviders(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	limit := parseLimit(r.URL.Query().Get("limit"), 20, 100)
	discoverParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("discover")))
	discoverAllowed := discoverParam != "0" && discoverParam != "false"

	records, err := s.store.SearchProviders(r.Context(), key, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query search providers")
		return
	}

	out := make([]model.CustomerSearchProvider, 0, len(records))
	seenURLs := make(map[string]struct{}, len(records))
	for _, rec := range records {
		pub := rec.ToPublic()
		out = append(out, pub)
		seenURLs[strings.ToLower(pub.URL)] = struct{}{}
	}

	trimmedKey := strings.TrimSpace(key)
	if discoverAllowed && s.cfg.AutoDiscover && s.discover != nil && utf8.RuneCountInString(trimmedKey) >= 2 && len(out) < limit {
		domainHost, _, isDomain := discover.ExtractDomainCandidate(trimmedKey)
		shouldDiscover := false
		if isDomain {
			if !hasMatchingHost(out, domainHost) {
				shouldDiscover = true
			}
		} else if len(out) == 0 {
			shouldDiscover = true
		}

		if shouldDiscover && s.discoverLimiter.Allow(clientIP(r)) {
			disc := s.discover.Discover(r.Context(), trimmedKey)
			for _, p := range disc.Providers {
				if len(out) >= limit {
					break
				}
				k := strings.ToLower(p.URL)
				if _, dup := seenURLs[k]; dup {
					continue
				}
				seenURLs[k] = struct{}{}
				out = append(out, p.ToPublic())
			}
		}
	}

	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDiscoverProviders(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AutoDiscover || s.discover == nil {
		writeError(w, http.StatusServiceUnavailable, "site search auto-discovery is disabled")
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		key = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if key == "" {
		writeError(w, http.StatusBadRequest, "key is required")
		return
	}
	if utf8.RuneCountInString(key) > 128 {
		writeError(w, http.StatusBadRequest, "key must be at most 128 characters")
		return
	}
	if !s.discoverLimiter.Allow(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded, please try again later")
		return
	}
	res := s.discover.Discover(r.Context(), key)
	writeJSON(w, http.StatusOK, res)
}

func hasMatchingHost(providers []model.CustomerSearchProvider, targetHost string) bool {
	normTarget := strings.TrimPrefix(strings.ToLower(targetHost), "www.")
	for _, p := range providers {
		u, err := url.Parse(strings.ReplaceAll(p.URL, "%s", "q"))
		if err != nil {
			continue
		}
		h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if h == normTarget || strings.HasSuffix(h, "."+normTarget) {
			return true
		}
	}
	return false
}

func (s *Server) handleSubmitPage(w http.ResponseWriter, r *http.Request) {
	data := submitPageData{
		Name:            strings.TrimSpace(r.URL.Query().Get("name")),
		URL:             strings.TrimSpace(r.URL.Query().Get("url")),
		AutoApprove:     s.cfg.AutoApprove,
		RequirePassword: s.cfg.ServerPassword != "",
	}
	var buf bytes.Buffer
	if err := submitPageTmpl.Execute(&buf, data); err != nil {
		http.Error(w, "failed to render submission page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

type submitProviderInput struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Aliases string `json:"aliases"`
	IsSafe  *int   `json:"isSafe"`
}

func (s *Server) handleSubmitProvider(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.Allow(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded, please try again later")
		return
	}

	input, err := decodeSubmitInput(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	name, providerURL, aliases, err := validateProviderInput(input.Name, input.URL, input.Aliases)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	isSafe := 1
	if input.IsSafe != nil {
		if *input.IsSafe == 0 {
			isSafe = 0
		} else {
			isSafe = 1
		}
	}

	created, err := s.store.CreateProvider(r.Context(), model.SearchProviderRecord{
		Name:     name,
		URL:      providerURL,
		Aliases:  aliases,
		IsSafe:   isSafe,
		Approved: s.cfg.AutoApprove,
	})
	if errors.Is(err, store.ErrDuplicate) {
		writeError(w, http.StatusConflict, "search provider already exists")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save search provider")
		return
	}

	statusStr := "approved"
	httpCode := http.StatusCreated
	if !created.Approved {
		statusStr = "pending"
		httpCode = http.StatusAccepted
	}
	writeJSON(w, httpCode, map[string]any{
		"status":   statusStr,
		"provider": created,
	})
}

func (s *Server) handleAdminListProviders(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	providers, err := s.store.ListAllProviders(r.Context(), status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list search providers")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": providers,
		"total":     len(providers),
	})
}

type adminProviderRequest struct {
	ID      int64  `json:"id"`
	Action  string `json:"action"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Aliases string `json:"aliases"`
	IsSafe  *int   `json:"isSafe"`
}

func (s *Server) handleAdminCreateOrApproveProvider(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req adminProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// Approve existing provider when id is supplied.
	if req.ID > 0 && (strings.EqualFold(req.Action, "approve") || (strings.TrimSpace(req.Name) == "" && strings.TrimSpace(req.URL) == "")) {
		updated, err := s.store.ApproveProvider(r.Context(), req.ID, normalizeIsSafePtr(req.IsSafe))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "search provider not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to approve search provider")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "approved",
			"provider": updated,
		})
		return
	}

	name, providerURL, aliases, err := validateProviderInput(req.Name, req.URL, req.Aliases)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	isSafe := 1
	if req.IsSafe != nil && *req.IsSafe == 0 {
		isSafe = 0
	}

	created, err := s.store.CreateProvider(r.Context(), model.SearchProviderRecord{
		Name:     name,
		URL:      providerURL,
		Aliases:  aliases,
		IsSafe:   isSafe,
		Approved: true,
	})
	if errors.Is(err, store.ErrDuplicate) {
		writeError(w, http.StatusConflict, "search provider already exists")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create search provider")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":   "approved",
		"provider": created,
	})
}

func (s *Server) handleAdminApproveByPath(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid provider id")
		return
	}

	var isSafe *int
	if r.Body != nil {
		var body struct {
			IsSafe *int `json:"isSafe"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err == nil {
			isSafe = normalizeIsSafePtr(body.IsSafe)
		}
	}

	updated, err := s.store.ApproveProvider(r.Context(), id, isSafe)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "search provider not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to approve search provider")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "approved",
		"provider": updated,
	})
}

func (s *Server) handleAdminDeleteProvider(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	if idStr == "" {
		idStr = r.URL.Query().Get("id")
	}
	id, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid provider id")
		return
	}

	err = s.store.DeleteProvider(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "search provider not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete search provider")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"id":     id,
	})
}

func (s *Server) handleCities(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	limit := parseLimit(r.URL.Query().Get("limit"), 20, 100)

	cities, err := s.store.SearchCities(r.Context(), key, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to search cities")
		return
	}

	out := make([]model.CityV2, len(cities))
	for i, c := range cities {
		out[i] = c.ToCityV2()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWeatherByKey(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	payload, err := s.weather.FetchByKey(r.Context(), key)
	if err != nil {
		writeJSON(w, http.StatusOK, model.WeatherErrorResponse{Status: -1})
		return
	}
	writeRawJSON(w, http.StatusOK, payload)
}

func (s *Server) handleWeatherByID(w http.ResponseWriter, r *http.Request) {
	cityID := strings.TrimSpace(r.PathValue("cityId"))
	payload, err := s.weather.FetchByID(r.Context(), cityID)
	if err != nil {
		writeJSON(w, http.StatusOK, model.WeatherErrorResponse{Status: -1})
		return
	}
	writeRawJSON(w, http.StatusOK, payload)
}

func (s *Server) requireServerPassword(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.ServerPassword == "" {
			next(w, r)
			return
		}
		provided := extractServerPassword(r)
		if !constantTimeSecretMatch(provided, s.cfg.ServerPassword) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("WWW-Authenticate", `Bearer realm="searchlite-backend"`)
			writeError(w, http.StatusUnauthorized, "invalid or missing server password")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		next(w, r)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.cfg.AdminToken == "" {
			writeError(w, http.StatusServiceUnavailable, "admin API is disabled; configure ADMIN_TOKEN")
			return
		}
		provided := extractAdminToken(r)
		if !constantTimeSecretMatch(provided, s.cfg.AdminToken) {
			writeError(w, http.StatusUnauthorized, "invalid or missing admin token")
			return
		}
		next(w, r)
	}
}

func constantTimeSecretMatch(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	a := sha256.Sum256([]byte(provided))
	b := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func extractServerPassword(r *http.Request) string {
	if pw := strings.TrimSpace(r.Header.Get("X-Server-Password")); pw != "" {
		return pw
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func extractAdminToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	return strings.TrimSpace(r.Header.Get("X-Admin-Token"))
}

func decodeSubmitInput(w http.ResponseWriter, r *http.Request) (submitProviderInput, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))

	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseForm(); err != nil {
			return submitProviderInput{}, errors.New("invalid form body")
		}
		var isSafe *int
		if v := strings.TrimSpace(r.FormValue("isSafe")); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				isSafe = &n
			}
		}
		return submitProviderInput{
			Name:    r.FormValue("name"),
			URL:     r.FormValue("url"),
			Aliases: r.FormValue("aliases"),
			IsSafe:  isSafe,
		}, nil
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return submitProviderInput{}, errors.New("failed to read request body")
	}
	var input submitProviderInput
	if err := json.Unmarshal(body, &input); err != nil {
		return submitProviderInput{}, errors.New("invalid JSON body")
	}
	return input, nil
}

func validateProviderInput(rawName, rawURL, rawAliases string) (string, string, string, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return "", "", "", errors.New("name is required")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", "", "", errors.New("name must be at most 64 characters")
	}

	providerURL := strings.TrimSpace(rawURL)
	if providerURL == "" {
		return "", "", "", errors.New("url is required")
	}
	if len(providerURL) > 1024 {
		return "", "", "", errors.New("url is too long")
	}
	lowerURL := strings.ToLower(providerURL)
	if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
		return "", "", "", errors.New("url must start with http:// or https://")
	}
	if !strings.Contains(providerURL, "%s") {
		return "", "", "", errors.New("url must contain %s placeholder")
	}
	// Replace %s temporarily so url.Parse doesn't reject the literal %s escape.
	parsed, err := url.Parse(strings.ReplaceAll(providerURL, "%s", "QUERY"))
	if err != nil || parsed.Host == "" {
		return "", "", "", errors.New("url is not a valid HTTP(S) URL")
	}

	aliases := strings.TrimSpace(rawAliases)
	if utf8.RuneCountInString(aliases) > 256 {
		return "", "", "", errors.New("aliases must be at most 256 characters")
	}
	return name, providerURL, aliases, nil
}

func normalizeIsSafePtr(v *int) *int {
	if v == nil {
		return nil
	}
	out := 1
	if *v == 0 {
		out = 0
	}
	return &out
}

func parseLimit(raw string, def, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		http.Error(w, `{"error":"internal serialization error"}`, http.StatusInternalServerError)
		return
	}
	writeRawJSON(w, code, bytes.TrimRight(buf.Bytes(), "\n"))
}

func writeRawJSON(w http.ResponseWriter, code int, data []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(data)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Microsecond))
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic handling %s %s: %v", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
