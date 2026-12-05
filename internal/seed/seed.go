package seed

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"searchlite-backend/internal/model"
)

//go:embed providers.json
var providersJSON []byte

//go:embed cities.json
var citiesJSON []byte

// ProviderSeed represents one built-in search provider entry.
type ProviderSeed struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Aliases string `json:"aliases"`
	IsSafe  int    `json:"isSafe"`
}

// LoadProviders decodes the embedded curated search provider catalog.
func LoadProviders() ([]ProviderSeed, error) {
	var items []ProviderSeed
	if err := json.Unmarshal(providersJSON, &items); err != nil {
		return nil, fmt.Errorf("decode embedded providers.json: %w", err)
	}
	return items, nil
}

// LoadCities decodes the embedded China city catalog.
func LoadCities() ([]model.CityRecord, error) {
	var items []model.CityRecord
	if err := json.Unmarshal(citiesJSON, &items); err != nil {
		return nil, fmt.Errorf("decode embedded cities.json: %w", err)
	}
	return items, nil
}
