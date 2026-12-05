package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"searchlite-backend/internal/model"
	"searchlite-backend/internal/store"
)

const (
	DefaultOpenMeteoURL   = "https://api.open-meteo.com/v1/forecast"
	DefaultOpenMeteoAQURL = "https://air-quality-api.open-meteo.com/v1/air-quality"
	DefaultMetNorwayURL   = "https://api.met.no/weatherapi/locationforecast/2.0/compact"
	DefaultUserAgent      = "SearchLiteBackend/1.0 (+https://github.com/gengyj16/SearchLiteBackend)"
)

var (
	ErrCityNotFound        = errors.New("city not found")
	ErrUpstreamUnavailable = errors.New("weather upstream unavailable")
	chinaLoc               = time.FixedZone("CST", 8*3600)
)

// Service resolves cities, caches weather responses in SQLite, and fetches from
// Open-Meteo Forecast + Open-Meteo Air Quality in parallel, with automatic
// fallback to MET Norway Locationforecast and stale-cache fallback.
type Service struct {
	store          store.Store
	httpClient     *http.Client
	cacheTTL       time.Duration
	openMeteoURL   string
	openMeteoAQURL string
	metNorwayURL   string
	userAgent      string
	now            func() time.Time
}

// Options configures the weather Service.
type Options struct {
	Store          store.Store
	HTTPClient     *http.Client
	CacheTTL       time.Duration
	OpenMeteoURL   string
	OpenMeteoAQURL string
	MetNorwayURL   string
	UserAgent      string
	Now            func() time.Time
}

// NewService constructs a weather Service with defaults for unset fields.
func NewService(opts Options) *Service {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	openMeteo := strings.TrimSpace(opts.OpenMeteoURL)
	if openMeteo == "" {
		openMeteo = DefaultOpenMeteoURL
	}
	openMeteoAQ := strings.TrimSpace(opts.OpenMeteoAQURL)
	if openMeteoAQ == "" {
		openMeteoAQ = DefaultOpenMeteoAQURL
	}
	metNorway := strings.TrimSpace(opts.MetNorwayURL)
	if metNorway == "" {
		metNorway = DefaultMetNorwayURL
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = DefaultUserAgent
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		store:          opts.Store,
		httpClient:     client,
		cacheTTL:       ttl,
		openMeteoURL:   openMeteo,
		openMeteoAQURL: openMeteoAQ,
		metNorwayURL:   metNorway,
		userAgent:      ua,
		now:            nowFn,
	}
}

// FetchByKey resolves a city name, pinyin, or city ID (with or without CN prefix)
// and returns WeatherV2 JSON bytes.
func (s *Service) FetchByKey(ctx context.Context, key string) ([]byte, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil, ErrCityNotFound
	}

	city, err := s.store.FindCityByKey(ctx, trimmed)
	if err != nil || city == nil {
		return nil, ErrCityNotFound
	}

	return s.fetchByCity(ctx, *city)
}

// FetchByID fetches weather directly for a 9-digit (or CN-prefixed) city ID.
func (s *Service) FetchByID(ctx context.Context, rawID string) ([]byte, error) {
	cityID := stripCNPrefix(strings.TrimSpace(rawID))
	if !isNineDigitID(cityID) {
		return nil, ErrCityNotFound
	}
	city, err := s.store.GetCityByID(ctx, cityID)
	if err != nil || city == nil {
		return nil, ErrCityNotFound
	}
	return s.fetchByCity(ctx, *city)
}

func (s *Service) fetchByCity(ctx context.Context, city model.CityRecord) ([]byte, error) {
	now := s.now().UTC()
	var stalePayload []byte
	if cached, err := s.store.GetWeatherCache(ctx, city.ID); err == nil && cached != nil && len(cached.Payload) > 0 {
		if now.Sub(cached.UpdatedAt) < s.cacheTTL {
			return cached.Payload, nil
		}
		stalePayload = cached.Payload
	}

	// Primary: Fetch Open-Meteo Forecast AND Open-Meteo Air Quality in parallel.
	var (
		wg       sync.WaitGroup
		forecast *openMeteoResponse
		fcErr    error
		aq       *model.WeatherPm25
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		forecast, fcErr = s.fetchOpenMeteoForecast(ctx, city)
	}()
	go func() {
		defer wg.Done()
		if res, err := s.fetchOpenMeteoAQ(ctx, city); err == nil {
			aq = res
		}
	}()
	wg.Wait()

	var result *model.WeatherV2
	if fcErr == nil && forecast != nil {
		result = buildOpenMeteoWeather(city, forecast, aq)
	} else if met, err := s.fetchMetNorway(ctx, city); err == nil && met != nil {
		// Fallback: MET Norway paired with parallel Open-Meteo AQ result if available.
		result = buildMetNorwayWeather(city, met, aq)
	}

	if result == nil {
		// Stale-cache fallback if TTL expired and both upstreams failed.
		if len(stalePayload) > 0 {
			return stalePayload, nil
		}
		return nil, ErrUpstreamUnavailable
	}

	payload, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}

	_ = s.store.PutWeatherCache(ctx, model.WeatherCacheEntry{
		CityID:    city.ID,
		Payload:   payload,
		UpdatedAt: now,
	})
	return payload, nil
}

type openMeteoResponse struct {
	Current struct {
		Time                string  `json:"time"`
		Temperature2m       float64 `json:"temperature_2m"`
		RelativeHumidity2m  float64 `json:"relative_humidity_2m"`
		ApparentTemperature float64 `json:"apparent_temperature"`
		WeatherCode         int     `json:"weather_code"`
		WindSpeed10m        float64 `json:"wind_speed_10m"`
		WindDirection10m    float64 `json:"wind_direction_10m"`
	} `json:"current"`
	Daily struct {
		Time                     []string   `json:"time"`
		WeatherCode              []int      `json:"weather_code"`
		Temperature2mMax         []float64  `json:"temperature_2m_max"`
		Temperature2mMin         []float64  `json:"temperature_2m_min"`
		Sunrise                  []string   `json:"sunrise"`
		Sunset                   []string   `json:"sunset"`
		WindDirection10mDominant []*float64 `json:"wind_direction_10m_dominant"`
		WindSpeed10mMax          []*float64 `json:"wind_speed_10m_max"`
	} `json:"daily"`
}

func (s *Service) fetchOpenMeteoForecast(ctx context.Context, city model.CityRecord) (*openMeteoResponse, error) {
	u, err := url.Parse(s.openMeteoURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("latitude", strconv.FormatFloat(city.Lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(city.Lon, 'f', 4, 64))
	q.Set("current", "temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m,wind_direction_10m")
	q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min,sunrise,sunset,wind_direction_10m_dominant,wind_speed_10m_max")
	q.Set("timezone", "Asia/Shanghai")
	q.Set("forecast_days", "7")
	u.RawQuery = q.Encode()

	body, err := s.doGet(ctx, u.String())
	if err != nil {
		return nil, err
	}

	var om openMeteoResponse
	if err := json.Unmarshal(body, &om); err != nil {
		return nil, err
	}
	n := len(om.Daily.Time)
	if n < 2 || len(om.Daily.WeatherCode) < n || len(om.Daily.Temperature2mMax) < n || len(om.Daily.Temperature2mMin) < n {
		return nil, errors.New("incomplete open-meteo payload")
	}
	return &om, nil
}

type openMeteoAQResponse struct {
	Current struct {
		Time            string   `json:"time"`
		USAQI           *float64 `json:"us_aqi"`
		PM25            *float64 `json:"pm2_5"`
		PM10            *float64 `json:"pm10"`
		CarbonMonoxide  *float64 `json:"carbon_monoxide"`
		NitrogenDioxide *float64 `json:"nitrogen_dioxide"`
		SulphurDioxide  *float64 `json:"sulphur_dioxide"`
		Ozone           *float64 `json:"ozone"`
	} `json:"current"`
}

func (s *Service) fetchOpenMeteoAQ(ctx context.Context, city model.CityRecord) (*model.WeatherPm25, error) {
	u, err := url.Parse(s.openMeteoAQURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("latitude", strconv.FormatFloat(city.Lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(city.Lon, 'f', 4, 64))
	q.Set("current", "us_aqi,pm2_5,pm10,carbon_monoxide,nitrogen_dioxide,sulphur_dioxide,ozone")
	q.Set("timezone", "Asia/Shanghai")
	u.RawQuery = q.Encode()

	body, err := s.doGet(ctx, u.String())
	if err != nil {
		return nil, err
	}

	var aq openMeteoAQResponse
	if err := json.Unmarshal(body, &aq); err != nil {
		return nil, err
	}
	if !isValidFloatPtr(aq.Current.USAQI) || *aq.Current.USAQI < 0 {
		return nil, errors.New("missing us_aqi in air-quality response")
	}

	aqiVal := int(math.Round(*aq.Current.USAQI))
	quality, level := aqiToChineseQuality(aqiVal)
	return &model.WeatherPm25{
		AQI:        strconv.Itoa(aqiVal),
		Quality:    quality,
		Level:      level,
		PM25:       formatMetricInt(aq.Current.PM25),
		PM10:       formatMetricInt(aq.Current.PM10),
		CO:         formatMetricInt(aq.Current.CarbonMonoxide),
		NO2:        formatMetricInt(aq.Current.NitrogenDioxide),
		SO2:        formatMetricInt(aq.Current.SulphurDioxide),
		O3:         formatMetricInt(aq.Current.Ozone),
		UpDateTime: normalizeDateTime(aq.Current.Time),
	}, nil
}

func buildOpenMeteoWeather(city model.CityRecord, om *openMeteoResponse, aq *model.WeatherPm25) *model.WeatherV2 {
	n := len(om.Daily.Time)
	curWindDir := windDirectionZh(om.Current.WindDirection10m)
	curWindLevel := windSpeedToLevel(om.Current.WindSpeed10m)

	weathers := make([]model.WeatherDaily, 0, n)
	for i := 0; i < n; i++ {
		dayC := int(math.Round(om.Daily.Temperature2mMax[i]))
		nightC := int(math.Round(om.Daily.Temperature2mMin[i]))
		dayF := float64(dayC)*9.0/5.0 + 32.0
		nightF := float64(nightC)*9.0/5.0 + 32.0

		sunRise := ""
		if i < len(om.Daily.Sunrise) {
			sunRise = extractHHMM(om.Daily.Sunrise[i])
		}
		sunDown := ""
		if i < len(om.Daily.Sunset) {
			sunDown = extractHHMM(om.Daily.Sunset[i])
		}

		dailyWD := curWindDir
		if i < len(om.Daily.WindDirection10mDominant) && isValidFloatPtr(om.Daily.WindDirection10mDominant[i]) {
			dailyWD = windDirectionZh(*om.Daily.WindDirection10mDominant[i])
		}
		dailyWS := curWindLevel
		if i < len(om.Daily.WindSpeed10mMax) && isValidFloatPtr(om.Daily.WindSpeed10mMax[i]) {
			dailyWS = windSpeedToLevel(*om.Daily.WindSpeed10mMax[i])
		}

		weathers = append(weathers, model.WeatherDaily{
			Date:        om.Daily.Time[i],
			Img:         strconv.Itoa(om.Daily.WeatherCode[i]),
			SunRiseTime: sunRise,
			SunDownTime: sunDown,
			TempDayC:    strconv.Itoa(dayC),
			TempDayF:    strconv.FormatFloat(dayF, 'f', 1, 64),
			TempNightC:  strconv.Itoa(nightC),
			TempNightF:  strconv.FormatFloat(nightF, 'f', 1, 64),
			WD:          dailyWD,
			Weather:     wmoCodeToZh(om.Daily.WeatherCode[i]),
			Week:        dateToChineseWeekday(om.Daily.Time[i]),
			WS:          dailyWS,
		})
	}

	curTime := normalizeDateTime(om.Current.Time)
	pm25 := resolvePm25(aq, curTime)

	return &model.WeatherV2{
		Status:       0,
		Alarms:       []model.WeatherAlarm{},
		City:         city.Name,
		CityID:       city.ID,
		Indexes:      []model.WeatherIndex{},
		ProvinceName: city.Province,
		Pm25:         pm25,
		Realtime: &model.WeatherRealtime{
			Img:          strconv.Itoa(om.Current.WeatherCode),
			SD:           strconv.Itoa(int(math.Round(om.Current.RelativeHumidity2m))),
			SendibleTemp: strconv.Itoa(int(math.Round(om.Current.ApparentTemperature))),
			Temp:         strconv.Itoa(int(math.Round(om.Current.Temperature2m))),
			Time:         curTime,
			WD:           curWindDir,
			WS:           curWindLevel,
			Weather:      wmoCodeToZh(om.Current.WeatherCode),
			Ziwaixian:    "N/A",
		},
		Weathers: weathers,
	}
}

type metNorwayResponse struct {
	Properties struct {
		Timeseries []metNorwayEntry `json:"timeseries"`
	} `json:"properties"`
}

type metNorwayEntry struct {
	Time string `json:"time"`
	Data struct {
		Instant struct {
			Details struct {
				AirTemperature    *float64 `json:"air_temperature"`
				RelativeHumidity  *float64 `json:"relative_humidity"`
				WindFromDirection *float64 `json:"wind_from_direction"`
				WindSpeed         *float64 `json:"wind_speed"`
			} `json:"details"`
		} `json:"instant"`
		Next1Hours  *metNorwayPeriod `json:"next_1_hours"`
		Next6Hours  *metNorwayPeriod `json:"next_6_hours"`
		Next12Hours *metNorwayPeriod `json:"next_12_hours"`
	} `json:"data"`
}

type metNorwayPeriod struct {
	Summary struct {
		SymbolCode string `json:"symbol_code"`
	} `json:"summary"`
}

func (s *Service) fetchMetNorway(ctx context.Context, city model.CityRecord) (*metNorwayResponse, error) {
	u, err := url.Parse(s.metNorwayURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("lat", strconv.FormatFloat(city.Lat, 'f', 4, 64))
	q.Set("lon", strconv.FormatFloat(city.Lon, 'f', 4, 64))
	u.RawQuery = q.Encode()

	body, err := s.doGet(ctx, u.String())
	if err != nil {
		return nil, err
	}

	var met metNorwayResponse
	if err := json.Unmarshal(body, &met); err != nil {
		return nil, err
	}
	if len(met.Properties.Timeseries) == 0 {
		return nil, errors.New("empty met norway timeseries")
	}
	return &met, nil
}

type metDayBucket struct {
	date         string
	hasTemp      bool
	minTemp      float64
	maxTemp      float64
	maxWindMS    float64
	maxWindDeg   float64
	hasWind      bool
	bestSymbol   string
	bestHourDiff int
}

func buildMetNorwayWeather(city model.CityRecord, met *metNorwayResponse, aq *model.WeatherPm25) *model.WeatherV2 {
	var realtime *model.WeatherRealtime
	var curTime string

	dayOrder := make([]string, 0, 10)
	dayMap := make(map[string]*metDayBucket, 10)

	for _, entry := range met.Properties.Timeseries {
		ts, err := time.Parse(time.RFC3339, entry.Time)
		if err != nil {
			continue
		}
		localT := ts.In(chinaLoc)
		details := entry.Data.Instant.Details

		if realtime == nil && isValidFloatPtr(details.AirTemperature) {
			curTime = localT.Format("2006-01-02 15:04:05")
			tempStr := strconv.Itoa(int(math.Round(*details.AirTemperature)))
			humStr := "0"
			if isValidFloatPtr(details.RelativeHumidity) {
				humStr = strconv.Itoa(int(math.Round(*details.RelativeHumidity)))
			}
			windDeg := 0.0
			if isValidFloatPtr(details.WindFromDirection) {
				windDeg = *details.WindFromDirection
			}
			windMS := 0.0
			if isValidFloatPtr(details.WindSpeed) {
				windMS = *details.WindSpeed
			}
			sym := metEntrySymbol(entry, false)
			realtime = &model.WeatherRealtime{
				Img:          metSymbolBase(sym),
				SD:           humStr,
				SendibleTemp: tempStr,
				Temp:         tempStr,
				Time:         curTime,
				WD:           windDirectionZh(windDeg),
				WS:           windSpeedToLevel(windMS * 3.6),
				Weather:      metSymbolToZh(sym),
				Ziwaixian:    "N/A",
			}
		}

		dateStr := localT.Format("2006-01-02")
		bucket, ok := dayMap[dateStr]
		if !ok {
			bucket = &metDayBucket{
				date:         dateStr,
				bestHourDiff: 99,
			}
			dayMap[dateStr] = bucket
			dayOrder = append(dayOrder, dateStr)
		}

		if isValidFloatPtr(details.AirTemperature) {
			t := *details.AirTemperature
			if !bucket.hasTemp {
				bucket.minTemp = t
				bucket.maxTemp = t
				bucket.hasTemp = true
			} else {
				if t < bucket.minTemp {
					bucket.minTemp = t
				}
				if t > bucket.maxTemp {
					bucket.maxTemp = t
				}
			}
		}

		if isValidFloatPtr(details.WindSpeed) {
			ws := *details.WindSpeed
			if !bucket.hasWind || ws >= bucket.maxWindMS {
				bucket.maxWindMS = ws
				if isValidFloatPtr(details.WindFromDirection) {
					bucket.maxWindDeg = *details.WindFromDirection
				}
				bucket.hasWind = true
			}
		}

		if sym := metEntrySymbol(entry, true); sym != "" {
			diff := localT.Hour() - 12
			if diff < 0 {
				diff = -diff
			}
			if diff < bucket.bestHourDiff {
				bucket.bestHourDiff = diff
				bucket.bestSymbol = sym
			}
		}
	}

	if realtime == nil {
		return nil
	}

	weathers := make([]model.WeatherDaily, 0, 7)
	for _, dateStr := range dayOrder {
		if len(weathers) >= 7 {
			break
		}
		b := dayMap[dateStr]
		if !b.hasTemp {
			continue
		}
		dayC := int(math.Round(b.maxTemp))
		nightC := int(math.Round(b.minTemp))
		dayF := float64(dayC)*9.0/5.0 + 32.0
		nightF := float64(nightC)*9.0/5.0 + 32.0

		wd := realtime.WD
		ws := realtime.WS
		if b.hasWind {
			wd = windDirectionZh(b.maxWindDeg)
			ws = windSpeedToLevel(b.maxWindMS * 3.6)
		}

		sym := b.bestSymbol
		weathers = append(weathers, model.WeatherDaily{
			Date:        dateStr,
			Img:         metSymbolBase(sym),
			SunRiseTime: "",
			SunDownTime: "",
			TempDayC:    strconv.Itoa(dayC),
			TempDayF:    strconv.FormatFloat(dayF, 'f', 1, 64),
			TempNightC:  strconv.Itoa(nightC),
			TempNightF:  strconv.FormatFloat(nightF, 'f', 1, 64),
			WD:          wd,
			Weather:     metSymbolToZh(sym),
			Week:        dateToChineseWeekday(dateStr),
			WS:          ws,
		})
	}

	if len(weathers) < 2 {
		return nil
	}

	return &model.WeatherV2{
		Status:       0,
		Alarms:       []model.WeatherAlarm{},
		City:         city.Name,
		CityID:       city.ID,
		Indexes:      []model.WeatherIndex{},
		ProvinceName: city.Province,
		Pm25:         resolvePm25(aq, curTime),
		Realtime:     realtime,
		Weathers:     weathers,
	}
}

func (s *Service) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func resolvePm25(aq *model.WeatherPm25, fallbackTime string) *model.WeatherPm25 {
	if aq != nil {
		out := *aq
		if out.UpDateTime == "" {
			out.UpDateTime = fallbackTime
		}
		return &out
	}
	return &model.WeatherPm25{
		AQI:        "--",
		Quality:    "",
		UpDateTime: fallbackTime,
	}
}

func aqiToChineseQuality(aqi int) (quality string, level string) {
	switch {
	case aqi <= 50:
		return "优", "1"
	case aqi <= 100:
		return "良", "2"
	case aqi <= 150:
		return "轻度污染", "3"
	case aqi <= 200:
		return "中度污染", "4"
	case aqi <= 300:
		return "重度污染", "5"
	default:
		return "严重污染", "6"
	}
}

func isValidFloatPtr(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0)
}

func formatMetricInt(v *float64) string {
	if !isValidFloatPtr(v) {
		return ""
	}
	return strconv.Itoa(int(math.Round(*v)))
}

func normalizeDateTime(raw string) string {
	s := strings.Replace(strings.TrimSpace(raw), "T", " ", 1)
	if len(s) == 16 {
		s += ":00"
	}
	return s
}

func metEntrySymbol(e metNorwayEntry, preferSixHour bool) string {
	if preferSixHour {
		if e.Data.Next6Hours != nil && e.Data.Next6Hours.Summary.SymbolCode != "" {
			return e.Data.Next6Hours.Summary.SymbolCode
		}
		if e.Data.Next1Hours != nil && e.Data.Next1Hours.Summary.SymbolCode != "" {
			return e.Data.Next1Hours.Summary.SymbolCode
		}
		if e.Data.Next12Hours != nil && e.Data.Next12Hours.Summary.SymbolCode != "" {
			return e.Data.Next12Hours.Summary.SymbolCode
		}
		return ""
	}
	if e.Data.Next1Hours != nil && e.Data.Next1Hours.Summary.SymbolCode != "" {
		return e.Data.Next1Hours.Summary.SymbolCode
	}
	if e.Data.Next6Hours != nil && e.Data.Next6Hours.Summary.SymbolCode != "" {
		return e.Data.Next6Hours.Summary.SymbolCode
	}
	if e.Data.Next12Hours != nil && e.Data.Next12Hours.Summary.SymbolCode != "" {
		return e.Data.Next12Hours.Summary.SymbolCode
	}
	return ""
}

func metSymbolBase(code string) string {
	base := strings.ToLower(strings.TrimSpace(code))
	for _, suffix := range []string{"_day", "_night", "_polartwilight"} {
		base = strings.TrimSuffix(base, suffix)
	}
	return base
}

// metSymbolToZh maps MET Norway Locationforecast symbol codes to Chinese
// weather labels compatible with SearchLite's WeatherHelperV2.
func metSymbolToZh(code string) string {
	base := metSymbolBase(code)
	if base == "" {
		return "多云"
	}
	if strings.Contains(base, "thunder") {
		return "雷阵雨"
	}
	switch base {
	case "clearsky":
		return "晴"
	case "fair", "partlycloudy":
		return "多云"
	case "cloudy":
		return "阴"
	case "fog":
		return "雾"
	}
	if strings.Contains(base, "snow") || strings.Contains(base, "sleet") {
		if strings.Contains(base, "heavy") {
			return "大雪"
		}
		if strings.Contains(base, "light") {
			return "小雪"
		}
		return "中雪"
	}
	if strings.Contains(base, "rain") {
		if strings.Contains(base, "heavy") {
			return "大雨"
		}
		if strings.Contains(base, "light") {
			return "小雨"
		}
		return "中雨"
	}
	return "多云"
}

// wmoCodeToZh maps WMO weather codes to Chinese labels compatible with
// WeatherHelperV2.getWeatherIconId (晴/阴/云/风/雷/雨/雪/霾/雾).
func wmoCodeToZh(code int) string {
	switch code {
	case 0:
		return "晴"
	case 1, 2:
		return "多云"
	case 3:
		return "阴"
	case 45, 48:
		return "雾"
	case 51, 53, 55, 56, 57:
		return "小雨"
	case 61, 80:
		return "小雨"
	case 63, 81:
		return "中雨"
	case 65, 66, 67, 82:
		return "大雨"
	case 71, 77, 85:
		return "小雪"
	case 73:
		return "中雪"
	case 75, 86:
		return "大雪"
	case 95, 96, 99:
		return "雷阵雨"
	default:
		return "多云"
	}
}

func windDirectionZh(deg float64) string {
	dirs := []string{"北风", "东北风", "东风", "东南风", "南风", "西南风", "西风", "西北风"}
	idx := int(math.Round(math.Mod(deg, 360)/45.0)) % 8
	if idx < 0 {
		idx += 8
	}
	return dirs[idx]
}

func windSpeedToLevel(kmh float64) string {
	switch {
	case kmh < 1:
		return "0级"
	case kmh < 6:
		return "1级"
	case kmh < 12:
		return "2级"
	case kmh < 20:
		return "3级"
	case kmh < 29:
		return "4级"
	case kmh < 39:
		return "5级"
	case kmh < 50:
		return "6级"
	case kmh < 62:
		return "7级"
	default:
		return "8级"
	}
}

func dateToChineseWeekday(dateStr string) string {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return ""
	}
	weekdays := []string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return weekdays[int(t.Weekday())]
}

func extractHHMM(iso string) string {
	if idx := strings.IndexByte(iso, 'T'); idx >= 0 && len(iso) >= idx+6 {
		return iso[idx+1 : idx+6]
	}
	return ""
}

func stripCNPrefix(s string) string {
	upper := strings.ToUpper(strings.TrimSpace(s))
	if strings.HasPrefix(upper, "CN") {
		return upper[2:]
	}
	return strings.TrimSpace(s)
}

func isNineDigitID(s string) bool {
	if len(s) != 9 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
