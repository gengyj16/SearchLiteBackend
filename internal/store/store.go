package store

import (
	"context"
	"errors"

	"searchlite-backend/internal/model"
)

var (
	ErrNotFound  = errors.New("record not found")
	ErrDuplicate = errors.New("record already exists")
)

// Store defines the persistence interface for search providers, cities, and weather cache.
type Store interface {
	// SearchProviders searches approved search providers by name, aliases, or URL.
	SearchProviders(ctx context.Context, query string, limit int) ([]model.SearchProviderRecord, error)

	// ListAllProviders returns all search providers (optionally filtered by status: "all", "approved", "pending").
	ListAllProviders(ctx context.Context, status string) ([]model.SearchProviderRecord, error)

	// CreateProvider inserts a new search provider record.
	CreateProvider(ctx context.Context, rec model.SearchProviderRecord) (model.SearchProviderRecord, error)

	// ApproveProvider approves a search provider and optionally updates isSafe.
	ApproveProvider(ctx context.Context, id int64, isSafe *int) (model.SearchProviderRecord, error)

	// DeleteProvider deletes a search provider by ID.
	DeleteProvider(ctx context.Context, id int64) error

	// SearchCities searches cities by Chinese name, pinyin, initials, aliases, or ID.
	SearchCities(ctx context.Context, query string, limit int) ([]model.CityRecord, error)

	// FindCityByKey resolves a single best-matching city from a name, pinyin, or ID (with or without CN prefix).
	FindCityByKey(ctx context.Context, key string) (*model.CityRecord, error)

	// GetCityByID looks up a city by its 9-digit China Weather ID.
	GetCityByID(ctx context.Context, id string) (*model.CityRecord, error)

	// GetWeatherCache retrieves the cached weather JSON payload for a 9-digit city ID.
	GetWeatherCache(ctx context.Context, cityID string) (*model.WeatherCacheEntry, error)

	// PutWeatherCache stores or updates the cached weather JSON payload for a 9-digit city ID.
	PutWeatherCache(ctx context.Context, entry model.WeatherCacheEntry) error

	// Close releases underlying storage resources.
	Close() error
}
