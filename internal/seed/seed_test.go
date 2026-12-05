package seed

import (
	"strings"
	"testing"
)

func TestLoadProviders(t *testing.T) {
	providers, err := LoadProviders()
	if err != nil {
		t.Fatalf("LoadProviders failed: %v", err)
	}
	if len(providers) != 51 {
		t.Fatalf("expected 51 curated seeded providers, got %d", len(providers))
	}
	seen := make(map[string]struct{}, len(providers))
	for _, p := range providers {
		if strings.TrimSpace(p.Name) == "" {
			t.Fatalf("provider has empty name: %+v", p)
		}
		if !strings.HasPrefix(p.URL, "https://") {
			t.Fatalf("provider %q must use https:// URL, got %q", p.Name, p.URL)
		}
		if !strings.Contains(p.URL, "%s") {
			t.Fatalf("provider %q URL %q missing %%s placeholder", p.Name, p.URL)
		}
		if p.IsSafe != 1 {
			t.Fatalf("provider %q must have isSafe=1, got %d", p.Name, p.IsSafe)
		}
		key := p.Name + "|" + p.URL
		if _, dup := seen[key]; dup {
			t.Fatalf("duplicate provider seed: %s", key)
		}
		seen[key] = struct{}{}
	}
}

func TestLoadCities(t *testing.T) {
	cities, err := LoadCities()
	if err != nil {
		t.Fatalf("LoadCities failed: %v", err)
	}
	if len(cities) < 300 {
		t.Fatalf("expected at least 300 seeded cities, got %d", len(cities))
	}
	seen := make(map[string]struct{}, len(cities))
	for _, c := range cities {
		if len(c.ID) != 9 {
			t.Fatalf("city %q has non-9-digit ID %q", c.Name, c.ID)
		}
		for i := 0; i < len(c.ID); i++ {
			if c.ID[i] < '0' || c.ID[i] > '9' {
				t.Fatalf("city %q ID %q is not numeric", c.Name, c.ID)
			}
		}
		if _, dup := seen[c.ID]; dup {
			t.Fatalf("duplicate city ID %q (%q)", c.ID, c.Name)
		}
		seen[c.ID] = struct{}{}
		if c.Name == "" || c.Province == "" || c.Pinyin == "" || c.Initials == "" {
			t.Fatalf("city %q missing required metadata: %+v", c.ID, c)
		}
		if c.Lat < 15 || c.Lat > 55 || c.Lon < 70 || c.Lon > 136 {
			t.Fatalf("city %q (%s) has out-of-range China coordinates: (%f, %f)", c.Name, c.ID, c.Lat, c.Lon)
		}
	}
}
