package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	Addr                   string
	DBPath                 string
	AutoApprove            bool
	ServerPassword         string
	AdminToken             string
	WeatherCacheTTL        time.Duration
	WeatherUpstreamTimeout time.Duration
	OpenMeteoURL           string
	OpenMeteoAQURL         string
	MetNorwayURL           string
	WeatherUserAgent         string
	SubmitRateLimitPerMin    int
	AutoDiscover             bool
	DiscoverCacheTTL         time.Duration
	DiscoverTimeout          time.Duration
	DiscoverRateLimitPerMin  int
	WikidataAPIURL           string
	Version                  string
}

const (
	DefaultAddr                   = ":8080"
	DefaultDBPath                 = "./data/searchlite.db"
	DefaultWeatherCacheTTL        = 30 * time.Minute
	DefaultWeatherUpstreamTimeout = 5 * time.Second
	DefaultOpenMeteoURL           = "https://api.open-meteo.com/v1/forecast"
	DefaultOpenMeteoAQURL         = "https://air-quality-api.open-meteo.com/v1/air-quality"
	DefaultMetNorwayURL           = "https://api.met.no/weatherapi/locationforecast/2.0/compact"
	DefaultWeatherUserAgent       = "SearchLiteBackend/1.1 (+https://github.com/gengyj16/SearchLiteBackend)"
	DefaultSubmitRateLimitPerMin  = 10
	DefaultDiscoverCacheTTL       = 24 * time.Hour
	DefaultDiscoverTimeout        = 3 * time.Second
	DefaultDiscoverRateLimitPerMin = 30
	DefaultWikidataAPIURL         = "https://www.wikidata.org/w/api.php"
	ServiceVersion                = "1.1.0"
)

// Load reads configuration from environment variables with safe defaults.
func Load() Config {
	return Config{
		Addr:                   envString("ADDR", DefaultAddr),
		DBPath:                 envString("DB_PATH", DefaultDBPath),
		AutoApprove:            envBool("AUTO_APPROVE", true),
		ServerPassword:         strings.TrimSpace(os.Getenv("SERVER_PASSWORD")),
		AdminToken:             strings.TrimSpace(os.Getenv("ADMIN_TOKEN")),
		WeatherCacheTTL:        envDuration("WEATHER_CACHE_TTL", DefaultWeatherCacheTTL),
		WeatherUpstreamTimeout: envDuration("WEATHER_UPSTREAM_TIMEOUT", DefaultWeatherUpstreamTimeout),
		OpenMeteoURL:           envString("OPEN_METEO_URL", DefaultOpenMeteoURL),
		OpenMeteoAQURL:         envString("OPEN_METEO_AQ_URL", DefaultOpenMeteoAQURL),
		MetNorwayURL:           envString("MET_NORWAY_URL", DefaultMetNorwayURL),
		WeatherUserAgent:        envString("WEATHER_USER_AGENT", DefaultWeatherUserAgent),
		SubmitRateLimitPerMin:   envInt("SUBMIT_RATE_LIMIT_PER_MIN", DefaultSubmitRateLimitPerMin),
		AutoDiscover:            envBool("AUTO_DISCOVER", true),
		DiscoverCacheTTL:        envDuration("DISCOVER_CACHE_TTL", DefaultDiscoverCacheTTL),
		DiscoverTimeout:         envDuration("DISCOVER_TIMEOUT", DefaultDiscoverTimeout),
		DiscoverRateLimitPerMin: envInt("DISCOVER_RATE_LIMIT_PER_MIN", DefaultDiscoverRateLimitPerMin),
		WikidataAPIURL:          envString("WIKIDATA_API_URL", DefaultWikidataAPIURL),
		Version:                 ServiceVersion,
	}
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}
