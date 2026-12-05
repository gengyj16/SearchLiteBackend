package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"searchlite-backend/internal/model"
	"searchlite-backend/internal/seed"
)

// SQLiteStore implements Store using pure-Go SQLite (modernc.org/sqlite).
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLite opens (or creates) the SQLite database, applies migrations, and seeds initial datasets.
func NewSQLite(dbPath string) (*SQLiteStore, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db directory %q: %w", dir, err)
			}
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}
	// SQLite handles writes serially; a single pooled connection avoids SQLITE_BUSY under concurrency.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &SQLiteStore{db: db}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLiteStore) init() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pragmas := []string{
		`PRAGMA busy_timeout = 5000;`,
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA foreign_keys = ON;`,
	}
	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("exec pragma %q: %w", p, err)
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS search_providers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL,
    url        TEXT NOT NULL,
    aliases    TEXT NOT NULL DEFAULT '',
    is_safe    INTEGER NOT NULL DEFAULT 1,
    approved   INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    UNIQUE(name, url)
);
CREATE INDEX IF NOT EXISTS idx_search_providers_approved ON search_providers(approved);

CREATE TABLE IF NOT EXISTS cities (
    id       TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    province TEXT NOT NULL,
    pinyin   TEXT NOT NULL,
    initials TEXT NOT NULL,
    aliases  TEXT NOT NULL DEFAULT '',
    lat      REAL NOT NULL,
    lon      REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cities_name ON cities(name);
CREATE INDEX IF NOT EXISTS idx_cities_pinyin ON cities(pinyin);

CREATE TABLE IF NOT EXISTS weather_cache (
    city_id    TEXT PRIMARY KEY,
    payload    BLOB NOT NULL,
    updated_at INTEGER NOT NULL
);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}

	if err := s.seedProviders(ctx); err != nil {
		return err
	}
	if err := s.seedCities(ctx); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteStore) seedProviders(ctx context.Context) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_providers`).Scan(&count); err != nil {
		return fmt.Errorf("count search_providers: %w", err)
	}
	if count > 0 {
		return nil
	}

	providers, err := seed.LoadProviders()
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
INSERT OR IGNORE INTO search_providers (name, url, aliases, is_safe, approved, created_at)
VALUES (?, ?, ?, ?, 1, ?)
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().UTC().Unix()
	for _, p := range providers {
		if _, err := stmt.ExecContext(ctx, p.Name, p.URL, p.Aliases, p.IsSafe, now); err != nil {
			return fmt.Errorf("seed provider %q: %w", p.Name, err)
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) seedCities(ctx context.Context) error {
	cities, err := seed.LoadCities()
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO cities (id, name, province, pinyin, initials, aliases, lat, lon)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    province = excluded.province,
    pinyin = excluded.pinyin,
    initials = excluded.initials,
    aliases = excluded.aliases,
    lat = excluded.lat,
    lon = excluded.lon
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, c := range cities {
		if _, err := stmt.ExecContext(ctx, c.ID, c.Name, c.Province, c.Pinyin, c.Initials, c.Aliases, c.Lat, c.Lon); err != nil {
			return fmt.Errorf("seed city %q: %w", c.ID, err)
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

func (s *SQLiteStore) SearchProviders(ctx context.Context, query string, limit int) ([]model.SearchProviderRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	q := strings.ToLower(strings.TrimSpace(query))

	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, url, aliases, is_safe, approved, created_at
FROM search_providers
WHERE approved = 1
ORDER BY id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type scored struct {
		rec   model.SearchProviderRecord
		score int
	}

	var matched []scored
	for rows.Next() {
		rec, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		if q == "" {
			matched = append(matched, scored{rec: rec, score: 1})
			continue
		}
		if sc := scoreProvider(rec, q); sc > 0 {
			matched = append(matched, scored{rec: rec, score: sc})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		return matched[i].rec.ID < matched[j].rec.ID
	})

	if len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]model.SearchProviderRecord, len(matched))
	for i, m := range matched {
		out[i] = m.rec
	}
	return out, nil
}

func scoreProvider(rec model.SearchProviderRecord, q string) int {
	name := strings.ToLower(rec.Name)
	aliases := strings.ToLower(rec.Aliases)
	urlStr := strings.ToLower(rec.URL)

	if name == q {
		return 100
	}
	aliasTokens := strings.Fields(aliases)
	for _, tok := range aliasTokens {
		if tok == q {
			return 90
		}
	}
	if strings.HasPrefix(name, q) {
		return 80
	}
	for _, tok := range aliasTokens {
		if strings.HasPrefix(tok, q) {
			return 70
		}
	}
	if strings.Contains(name, q) {
		return 60
	}
	if strings.Contains(aliases, q) {
		return 50
	}
	if strings.Contains(urlStr, q) {
		return 30
	}
	return 0
}

func (s *SQLiteStore) ListAllProviders(ctx context.Context, status string) ([]model.SearchProviderRecord, error) {
	var where string
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "approved":
		where = "WHERE approved = 1"
	case "pending":
		where = "WHERE approved = 0"
	default:
		where = ""
	}

	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
SELECT id, name, url, aliases, is_safe, approved, created_at
FROM search_providers
%s
ORDER BY id DESC
`, where))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.SearchProviderRecord, 0)
	for rows.Next() {
		rec, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CreateProvider(ctx context.Context, rec model.SearchProviderRecord) (model.SearchProviderRecord, error) {
	now := time.Now().UTC()
	approvedInt := 0
	if rec.Approved {
		approvedInt = 1
	}

	res, err := s.db.ExecContext(ctx, `
INSERT INTO search_providers (name, url, aliases, is_safe, approved, created_at)
VALUES (?, ?, ?, ?, ?, ?)
`, rec.Name, rec.URL, rec.Aliases, rec.IsSafe, approvedInt, now.Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return model.SearchProviderRecord{}, ErrDuplicate
		}
		return model.SearchProviderRecord{}, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return model.SearchProviderRecord{}, err
	}
	rec.ID = id
	rec.CreatedAt = time.Unix(now.Unix(), 0).UTC()
	return rec, nil
}

func (s *SQLiteStore) ApproveProvider(ctx context.Context, id int64, isSafe *int) (model.SearchProviderRecord, error) {
	var (
		res sql.Result
		err error
	)
	if isSafe != nil {
		res, err = s.db.ExecContext(ctx, `UPDATE search_providers SET approved = 1, is_safe = ? WHERE id = ?`, *isSafe, id)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE search_providers SET approved = 1 WHERE id = ?`, id)
	}
	if err != nil {
		return model.SearchProviderRecord{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return model.SearchProviderRecord{}, err
	}
	if affected == 0 {
		return model.SearchProviderRecord{}, ErrNotFound
	}

	row := s.db.QueryRowContext(ctx, `
SELECT id, name, url, aliases, is_safe, approved, created_at
FROM search_providers WHERE id = ?
`, id)
	return scanProviderRow(row)
}

func (s *SQLiteStore) DeleteProvider(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM search_providers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) SearchCities(ctx context.Context, query string, limit int) ([]model.CityRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	raw := strings.TrimSpace(query)
	if raw == "" {
		return []model.CityRecord{}, nil
	}

	qNorm := normalizeCityQuery(raw)
	if qNorm == "" {
		return []model.CityRecord{}, nil
	}
	qID := stripCNPrefix(raw)

	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, province, pinyin, initials, aliases, lat, lon
FROM cities
ORDER BY id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type scored struct {
		city  model.CityRecord
		score int
	}

	var matched []scored
	for rows.Next() {
		var c model.CityRecord
		if err := rows.Scan(&c.ID, &c.Name, &c.Province, &c.Pinyin, &c.Initials, &c.Aliases, &c.Lat, &c.Lon); err != nil {
			return nil, err
		}
		if sc := scoreCity(c, raw, qNorm, qID); sc > 0 {
			matched = append(matched, scored{city: c, score: sc})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		if len([]rune(matched[i].city.Name)) != len([]rune(matched[j].city.Name)) {
			return len([]rune(matched[i].city.Name)) < len([]rune(matched[j].city.Name))
		}
		return matched[i].city.ID < matched[j].city.ID
	})

	if len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]model.CityRecord, len(matched))
	for i, m := range matched {
		out[i] = m.city
	}
	return out, nil
}

func (s *SQLiteStore) FindCityByKey(ctx context.Context, key string) (*model.CityRecord, error) {
	raw := strings.TrimSpace(key)
	if raw == "" {
		return nil, ErrNotFound
	}
	if c, err := s.GetCityByID(ctx, stripCNPrefix(raw)); err == nil {
		return c, nil
	}
	matches, err := s.SearchCities(ctx, raw, 1)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, ErrNotFound
	}
	return &matches[0], nil
}

func (s *SQLiteStore) GetCityByID(ctx context.Context, id string) (*model.CityRecord, error) {
	cleanID := stripCNPrefix(strings.TrimSpace(id))
	var c model.CityRecord
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, province, pinyin, initials, aliases, lat, lon
FROM cities WHERE id = ?
`, cleanID).Scan(&c.ID, &c.Name, &c.Province, &c.Pinyin, &c.Initials, &c.Aliases, &c.Lat, &c.Lon)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *SQLiteStore) GetWeatherCache(ctx context.Context, cityID string) (*model.WeatherCacheEntry, error) {
	var (
		payload   []byte
		updatedAt int64
	)
	err := s.db.QueryRowContext(ctx, `
SELECT payload, updated_at FROM weather_cache WHERE city_id = ?
`, cityID).Scan(&payload, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &model.WeatherCacheEntry{
		CityID:    cityID,
		Payload:   payload,
		UpdatedAt: time.Unix(updatedAt, 0).UTC(),
	}, nil
}

func (s *SQLiteStore) PutWeatherCache(ctx context.Context, entry model.WeatherCacheEntry) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO weather_cache (city_id, payload, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(city_id) DO UPDATE SET
    payload = excluded.payload,
    updated_at = excluded.updated_at
`, entry.CityID, entry.Payload, entry.UpdatedAt.UTC().Unix())
	return err
}

func stripCNPrefix(s string) string {
	upper := strings.ToUpper(strings.TrimSpace(s))
	if strings.HasPrefix(upper, "CN") {
		return upper[2:]
	}
	return strings.TrimSpace(s)
}

func normalizeCityQuery(raw string) string {
	q := strings.ToLower(strings.TrimSpace(raw))
	for _, suffix := range []string{"特别行政区", "自治州", "地区", "市", "区", "县", "盟"} {
		if strings.HasSuffix(q, suffix) && len([]rune(q)) > len([]rune(suffix)) {
			q = strings.TrimSuffix(q, suffix)
			break
		}
	}
	return strings.TrimSpace(q)
}

func scoreCity(c model.CityRecord, raw, qNorm, qID string) int {
	if qID != "" && c.ID == qID {
		return 120
	}
	nameLower := strings.ToLower(c.Name)
	rawLower := strings.ToLower(raw)
	if nameLower == rawLower || nameLower == qNorm {
		return 110
	}
	if c.Pinyin == qNorm {
		return 100
	}
	aliasTokens := strings.Fields(strings.ToLower(c.Aliases))
	for _, tok := range aliasTokens {
		if tok == rawLower || tok == qNorm {
			return 95
		}
	}
	if c.Initials == qNorm {
		return 90
	}
	if strings.HasPrefix(nameLower, qNorm) {
		return 80
	}
	if strings.HasPrefix(c.Pinyin, qNorm) {
		return 75
	}
	for _, tok := range aliasTokens {
		if strings.HasPrefix(tok, qNorm) {
			return 70
		}
	}
	if strings.HasPrefix(c.Initials, qNorm) {
		return 65
	}
	if strings.Contains(nameLower, qNorm) {
		return 60
	}
	if strings.Contains(c.Pinyin, qNorm) {
		return 50
	}
	if strings.Contains(strings.ToLower(c.Aliases), qNorm) {
		return 45
	}
	if strings.EqualFold(c.Province, qNorm) {
		// Give provincial capitals (ending in 0101 or 0100) slightly higher rank when querying by province.
		if strings.HasSuffix(c.ID, "0101") || strings.HasSuffix(c.ID, "0100") {
			return 40
		}
		return 25
	}
	return 0
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProvider(rows *sql.Rows) (model.SearchProviderRecord, error) {
	return scanProviderRow(rows)
}

func scanProviderRow(row rowScanner) (model.SearchProviderRecord, error) {
	var (
		rec         model.SearchProviderRecord
		approvedInt int
		createdUnix int64
	)
	if err := row.Scan(&rec.ID, &rec.Name, &rec.URL, &rec.Aliases, &rec.IsSafe, &approvedInt, &createdUnix); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.SearchProviderRecord{}, ErrNotFound
		}
		return model.SearchProviderRecord{}, err
	}
	rec.Approved = approvedInt == 1
	rec.CreatedAt = time.Unix(createdUnix, 0).UTC()
	return rec, nil
}
