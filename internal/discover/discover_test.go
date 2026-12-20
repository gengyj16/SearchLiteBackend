package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsPrivateOrReservedIPAndSafePublicURL(t *testing.T) {
	privateIPs := []string{
		"127.0.0.1", "10.0.0.1", "172.16.5.1", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1",
		"::1", "fc00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:169.254.169.254",
	}
	for _, raw := range privateIPs {
		addr := netip.MustParseAddr(raw)
		if !IsPrivateOrReservedIP(addr) {
			t.Fatalf("expected %s to be private/reserved", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		addr := netip.MustParseAddr(raw)
		if IsPrivateOrReservedIP(addr) {
			t.Fatalf("expected %s to be public", raw)
		}
	}

	blockedURLs := []string{
		"http://localhost/opensearch.xml",
		"http://127.0.0.1/search",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/",
		"https://foo.local/",
		"https://secret.internal/",
		"https://example.onion/",
		"https://user:pass@example.com/",
		"https://example.com:8443/",
		"file:///etc/passwd",
		"javascript:alert(1)",
	}
	for _, u := range blockedURLs {
		if IsSafePublicURL(u, false) {
			t.Fatalf("expected %q to be blocked", u)
		}
	}

	allowedURLs := []string{
		"https://archlinux.org",
		"https://pypi.org/search/",
		"http://example.com",
		"https://sub.example.co.uk:443/path",
	}
	for _, u := range allowedURLs {
		if !IsSafePublicURL(u, false) {
			t.Fatalf("expected %q to be allowed", u)
		}
	}
}

func TestExtractDomainCandidate(t *testing.T) {
	if host, u, ok := ExtractDomainCandidate("archlinux.org"); !ok || host != "archlinux.org" || u != "https://archlinux.org" {
		t.Fatalf("unexpected domain parse: host=%q url=%q ok=%v", host, u, ok)
	}
	if host, u, ok := ExtractDomainCandidate("https://crates.io/crates"); !ok || host != "crates.io" || u != "https://crates.io/crates" {
		t.Fatalf("unexpected url parse: host=%q url=%q ok=%v", host, u, ok)
	}
	for _, nonDomain := range []string{"知乎", "Arch Linux", "localhost", "foo.local", "127.0.0.1", "hello"} {
		if _, _, ok := ExtractDomainCandidate(nonDomain); ok {
			t.Fatalf("expected %q NOT to be parsed as public domain", nonDomain)
		}
	}
}

func TestParseOpenSearchXML(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  <ShortName>Arch Packages</ShortName>
  <Url type="application/x-suggestions+json" template="https://archlinux.org/suggest?q={searchTerms}"/>
  <Url type="text/html" method="get" template="https://archlinux.org/packages/?q={searchTerms}&amp;lang={language?}"/>
</OpenSearchDescription>`

	p := ParseOpenSearchXML(xml, "https://archlinux.org/opensearch.xml", "fallback")
	if p == nil {
		t.Fatalf("expected OpenSearch provider, got nil")
	}
	if p.Name != "Arch Packages" || p.URL != "https://archlinux.org/packages/?q=%s" || p.Source != "opensearch" {
		t.Fatalf("unexpected OpenSearch result: %+v", p)
	}
}

func TestExtractJSONLDSearchProvider(t *testing.T) {
	page := `<html><head><title>Example Docs</title>
<script type="application/ld+json">
{
  "@context": "https://schema.org",
  "@type": "WebSite",
  "name": "Example Docs",
  "potentialAction": {
    "@type": "SearchAction",
    "target": {
      "@type": "EntryPoint",
      "urlTemplate": "https://docs.example.org/search?q={search_term_string}"
    },
    "query-input": "required name=search_term_string"
  }
}
</script></head><body></body></html>`

	p := ExtractJSONLDSearchProvider(page, "https://docs.example.org/", "")
	if p == nil {
		t.Fatalf("expected JSON-LD provider, got nil")
	}
	if p.Name != "Example Docs" || p.URL != "https://docs.example.org/search?q=%s" || p.Source != "jsonld" {
		t.Fatalf("unexpected JSON-LD result: %+v", p)
	}
}

func TestExtractHTMLFormSearchProvider(t *testing.T) {
	page := `<html><head><meta property="og:site_name" content="Sample Forum"></head><body>
<form role="search" action="/search" method="get">
  <input type="hidden" name="cat" value="all">
  <input type="hidden" name="csrf_token" value="secret123">
  <input type="search" name="q" placeholder="Search">
</form></body></html>`

	p := ExtractHTMLFormSearchProvider(page, "https://forum.example.org/", "Sample Forum")
	if p == nil {
		t.Fatalf("expected HTML form provider, got nil")
	}
	if p.Name != "Sample Forum" || p.Source != "form" {
		t.Fatalf("unexpected form result: %+v", p)
	}
	if !strings.Contains(p.URL, "https://forum.example.org/search?") ||
		!strings.Contains(p.URL, "q=%s") ||
		!strings.Contains(p.URL, "cat=all") ||
		strings.Contains(p.URL, "csrf_token") {
		t.Fatalf("unexpected form URL: %q", p.URL)
	}
}

func TestProbeSiteAndWikidataKeywordDiscoveryAndCache(t *testing.T) {
	var siteHits atomic.Int32
	siteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		siteHits.Add(1)
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
				<title>TestWiki</title>
				<link rel="search" type="application/opensearchdescription+xml" title="TestWiki" href="/osd.xml">
			</head><body></body></html>`))
		case "/osd.xml":
			w.Header().Set("Content-Type", "application/opensearchdescription+xml")
			_, _ = w.Write([]byte(`<OpenSearchDescription>
				<ShortName>TestWiki</ShortName>
				<Url type="text/html" template="/wiki/search?q={searchTerms}"/>
			</OpenSearchDescription>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteSrv.Close()

	wikidataSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		action := r.URL.Query().Get("action")
		if action == "wbsearchentities" {
			_, _ = w.Write([]byte(`{"search":[{"id":"Q999"}]}`))
			return
		}
		if action == "wbgetentities" {
			_, _ = w.Write([]byte(`{"entities":{"Q999":{"labels":{"en":{"value":"TestWiki"}},"claims":{"P856":[{"mainsnak":{"datavalue":{"value":"` + siteSrv.URL + `"}}}]}}}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer wikidataSrv.Close()

	svc := NewService(Options{
		HTTPClient:        siteSrv.Client(),
		WikidataAPIURL:    wikidataSrv.URL,
		AllowPrivateHosts: true,
		CacheTTL:          time.Hour,
	})

	// 1. Keyword discovery via Wikidata P856 -> OpenSearch
	res := svc.Discover(context.Background(), "TestWiki")
	if res.Cached || len(res.Providers) != 1 {
		t.Fatalf("expected 1 uncached discovered provider, got %+v", res)
	}
	if res.Providers[0].Name != "TestWiki" || res.Providers[0].URL != siteSrv.URL+"/wiki/search?q=%s" || res.Providers[0].Source != "opensearch" {
		t.Fatalf("unexpected discovered provider: %+v", res.Providers[0])
	}

	hitsAfterFirst := siteHits.Load()

	// 2. Repeat query hits cache without fetching site again
	res2 := svc.Discover(context.Background(), "testwiki")
	if !res2.Cached || len(res2.Providers) != 1 {
		t.Fatalf("expected cached hit, got %+v", res2)
	}
	if siteHits.Load() != hitsAfterFirst {
		t.Fatalf("expected zero additional upstream hits on cache hit")
	}
}
