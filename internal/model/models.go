package model

import "time"

// HealthResponse is returned by GET /healthz.
type HealthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
	Version string `json:"version"`
}

// CustomerSearchProvider matches com.orekie.search.model.CustomerSearchProvider in SearchLite Android.
type CustomerSearchProvider struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	IsSafe int    `json:"isSafe"`
}

// SearchProviderRecord is the full persisted search engine record used by storage & admin APIs.
type SearchProviderRecord struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Aliases   string    `json:"aliases"`
	IsSafe    int       `json:"isSafe"`
	Approved  bool      `json:"approved"`
	CreatedAt time.Time `json:"createdAt"`
}

// ToPublic converts a persisted record into the exact Android client JSON object.
func (r SearchProviderRecord) ToPublic() CustomerSearchProvider {
	return CustomerSearchProvider{
		Name:   r.Name,
		URL:    r.URL,
		IsSafe: r.IsSafe,
	}
}

// DiscoveredSearchProvider represents an auto-discovered native site-search template.
type DiscoveredSearchProvider struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	IsSafe  int    `json:"isSafe"`
	Source  string `json:"source"`
	SiteURL string `json:"siteUrl,omitempty"`
}

// ToPublic converts a discovered provider into the exact Android client JSON object.
func (d DiscoveredSearchProvider) ToPublic() CustomerSearchProvider {
	return CustomerSearchProvider{
		Name:   d.Name,
		URL:    d.URL,
		IsSafe: d.IsSafe,
	}
}

// DiscoverResponse is returned by GET /api/v1/search-providers/discover.
type DiscoverResponse struct {
	Query     string                     `json:"query"`
	Cached    bool                       `json:"cached"`
	Providers []DiscoveredSearchProvider `json:"providers"`
}

// CityV2 matches com.orekie.search.model.CityV2 in SearchLite Android.
// Note: EditCityDialog calls value.getId().replace("CN", "") to obtain the 9-digit weather ID.
type CityV2 struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CityRecord represents a seeded Chinese city with weather ID, pinyin, and coordinates.
type CityRecord struct {
	ID       string  `json:"id"`                // 9-digit China Weather ID, e.g. "101010100"
	Name     string  `json:"name"`              // Chinese name, e.g. "北京"
	Province string  `json:"province"`          // Province or municipality, e.g. "北京"
	Pinyin   string  `json:"pinyin"`            // Full lowercase pinyin, e.g. "beijing"
	Initials string  `json:"initials"`          // Pinyin initials, e.g. "bj"
	Aliases  string  `json:"aliases,omitempty"` // Optional extra search names (e.g. autonomous prefecture names, English)
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

// ToCityV2 converts CityRecord into the Android CityV2 payload with "CN" prefix.
func (c CityRecord) ToCityV2() CityV2 {
	return CityV2{
		ID:   "CN" + c.ID,
		Name: c.Name,
	}
}

// WeatherErrorResponse matches WeatherHelperV2's failure check (weatherV2.getStatus() == -1).
type WeatherErrorResponse struct {
	Status int `json:"status"`
}

// WeatherV2 matches com.orekie.search.model.WeatherV2 in SearchLite Android.
// Field names match Gson's default reflection mapping 1:1.
type WeatherV2 struct {
	Status             int                 `json:"status"`
	Alarms             []WeatherAlarm      `json:"alarms"`
	City               string              `json:"city"`
	CityID             string              `json:"cityid"`
	Indexes            []WeatherIndex      `json:"indexes"`
	Pm25               *WeatherPm25        `json:"pm25"`
	ProvinceName       string              `json:"provinceName"`
	Realtime           *WeatherRealtime    `json:"realtime"`
	WeatherDetailsInfo *WeatherDetailsInfo `json:"weatherDetailsInfo,omitempty"`
	Weathers           []WeatherDaily      `json:"weathers"`
}

type WeatherDaily struct {
	Date        string `json:"date"`
	Img         string `json:"img"`
	SunDownTime string `json:"sun_down_time"`
	SunRiseTime string `json:"sun_rise_time"`
	TempDayC    string `json:"temp_day_c"`
	TempDayF    string `json:"temp_day_f"`
	TempNightC  string `json:"temp_night_c"`
	TempNightF  string `json:"temp_night_f"`
	WD          string `json:"wd"`
	Weather     string `json:"weather"`
	Week        string `json:"week"`
	WS          string `json:"ws"`
}

type WeatherIndex struct {
	Abbreviation string `json:"abbreviation"`
	Alias        string `json:"alias"`
	Content      string `json:"content"`
	Level        string `json:"level"`
	Name         string `json:"name"`
}

type WeatherAlarm struct {
	AlarmContent     string `json:"alarmContent"`
	AlarmDesc        string `json:"alarmDesc"`
	AlarmID          string `json:"alarmId"`
	AlarmLevelNo     string `json:"alarmLevelNo"`
	AlarmLevelNoDesc string `json:"alarmLevelNoDesc"`
	AlarmType        string `json:"alarmType"`
	AlarmTypeDesc    string `json:"alarmTypeDesc"`
	Precaution       string `json:"precaution"`
	PublishTime      string `json:"publishTime"`
}

type WeatherDetailsInfo struct {
	PublishTime                string          `json:"publishTime"`
	Weather24HoursDetailsInfos []WeatherHourly `json:"weather24HoursDetailsInfos"`
}

type WeatherHourly struct {
	EndTime             string `json:"endTime"`
	HighestTemperature  string `json:"highestTemperature"`
	Img                 string `json:"img"`
	IsRainFall          string `json:"isRainFall"`
	LowerestTemperature string `json:"lowerestTemperature"`
	Precipitation       string `json:"precipitation"`
	StartTime           string `json:"startTime"`
	WD                  string `json:"wd"`
	Weather             string `json:"weather"`
	WS                  string `json:"ws"`
}

type WeatherPm25 struct {
	Advice     string `json:"advice"`
	AQI        string `json:"aqi"`
	CityCount  int    `json:"citycount"`
	CityRank   int    `json:"cityrank"`
	CO         string `json:"co"`
	Color      string `json:"color"`
	Level      string `json:"level"`
	NO2        string `json:"no2"`
	O3         string `json:"o3"`
	PM10       string `json:"pm10"`
	PM25       string `json:"pm25"`
	Quality    string `json:"quality"`
	SO2        string `json:"so2"`
	Timestamp  string `json:"timestamp"`
	UpDateTime string `json:"upDateTime"`
}

type WeatherRealtime struct {
	Img          string `json:"img"`
	SD           string `json:"sD"`
	SendibleTemp string `json:"sendibleTemp"`
	Temp         string `json:"temp"`
	Time         string `json:"time"`
	WD           string `json:"wD"`
	WS           string `json:"wS"`
	Weather      string `json:"weather"`
	Ziwaixian    string `json:"ziwaixian"`
}

// WeatherCacheEntry represents a cached weather JSON payload.
type WeatherCacheEntry struct {
	CityID    string
	Payload   []byte
	UpdatedAt time.Time
}
