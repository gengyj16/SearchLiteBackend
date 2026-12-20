package discover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"searchlite-backend/internal/model"
)

const (
	maxHTMLBytes           = 256 * 1024
	maxXMLBytes            = 64 * 1024
	maxRedirects           = 3
	maxCandidateSites      = 2
	placeholderSentinel    = "SEARCHLITE_PLACEHOLDER_TOKEN"
	defaultWikidataAPIURL  = "https://www.wikidata.org/w/api.php"
	defaultDiscoverUA      = "Mozilla/5.0 (compatible; SearchLiteBackend/1.1; +https://github.com/gengyj16/SearchLiteBackend)"
	defaultCacheTTL        = 24 * time.Hour
	defaultNegativeTTL     = 10 * time.Minute
	defaultUpstreamTimeout = 3 * time.Second
)

var (
	domainLikeRe = regexp.MustCompile(`(?i)^(?:https?://)?([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+)(?::\d{1,5})?(?:/[^\s]*)?$`)
	asciiBrandRe = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`)
	tldRe        = regexp.MustCompile(`^(?:[a-z]{2,24}|xn--[a-z0-9-]{2,})$`)
	spaceRe      = regexp.MustCompile(`\s+`)
	titleSepRe   = regexp.MustCompile(`\s+(?:[-–—|·•»:]|::)\s+`)

	attrRe       = regexp.MustCompile(`([a-zA-Z_:][a-zA-Z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	metaTagRe    = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	titleTagRe   = regexp.MustCompile(`(?is)<title\b[^>]*>([\s\S]*?)</title>`)
	linkTagRe    = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	osDescRe     = regexp.MustCompile(`(?i)<OpenSearchDescription\b`)
	shortNameRe  = regexp.MustCompile(`(?is)<ShortName\b[^>]*>([\s\S]*?)</ShortName>`)
	longNameRe   = regexp.MustCompile(`(?is)<LongName\b[^>]*>([\s\S]*?)</LongName>`)
	osURLSelfRe  = regexp.MustCompile(`(?is)<Url\b([^>]*?)(?:/>|>([\s\S]*?)</Url>)`)
	osParamRe    = regexp.MustCompile(`(?is)<Param\b[^>]*>`)
	jsonLdRe     = regexp.MustCompile(`(?is)<script\b[^>]*type\s*=\s*["']?application/ld\+json["']?[^>]*>([\s\S]*?)</script>`)
	formRe       = regexp.MustCompile(`(?is)<form\b([^>]*)>([\s\S]*?)</form>`)
	inputRe      = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	queryNameRe  = regexp.MustCompile(`(?i)\bname\s*=\s*([a-zA-Z0-9_-]+)`)
	searchHintRe = regexp.MustCompile(`(?i)(?:^|[^a-z])(search|find|query|lookup)(?:$|[^a-z])`)
	inputHintRe  = regexp.MustCompile(`(?i)(search|搜索|查找|检索|找|query|find)`)

	osSearchTermsRe     = regexp.MustCompile(`(?i)\{(?:[a-z0-9_.-]+:)?searchTerms\??\}`)
	schemaPlaceholderRe = regexp.MustCompile(`(?i)\{(?:search_term_string|search_term|searchTerm|query|q|keyword|keywords|term|terms|input)\??\}`)
	optQueryParamRe     = regexp.MustCompile(`([?&])[^=&#?]+=\{[^}]+\?\}`)
	optPlaceholderRe    = regexp.MustCompile(`\{[^}]+\?\}`)
	anyPlaceholderRe    = regexp.MustCompile(`\{[^}]+\}`)
	qAmpRunRe           = regexp.MustCompile(`\?&+`)
	ampRunRe            = regexp.MustCompile(`&&+`)
	trailingQAmpRe      = regexp.MustCompile(`[?&]+$`)
	wikidataIDRe        = regexp.MustCompile(`^Q\d+$`)

	blockedTLDs = map[string]struct{}{
		"local": {}, "localhost": {}, "internal": {}, "onion": {},
		"lan": {}, "home": {}, "arpa": {}, "invalid": {}, "test": {},
	}
	searchParamNames = map[string]struct{}{
		"q": {}, "s": {}, "wd": {}, "word": {}, "query": {},
		"keyword": {}, "keywords": {}, "search": {}, "search_query": {},
		"searchword": {}, "search_text": {}, "k": {}, "key": {},
		"term": {}, "text": {}, "kw": {}, "wd0": {},
	}
	skipHiddenNames = map[string]struct{}{
		"csrf": {}, "csrf_token": {}, "csrftoken": {}, "_csrf": {},
		"_token": {}, "token": {}, "authenticity_token": {},
		"nonce": {}, "__requestverificationtoken": {},
	}
)

// Options configures a site-search discovery Service.
type Options struct {
	HTTPClient        *http.Client
	Timeout           time.Duration
	CacheTTL          time.Duration
	NegativeCacheTTL  time.Duration
	UserAgent         string
	WikidataAPIURL    string
	AllowPrivateHosts bool
	Now               func() time.Time
}

type cacheEntry struct {
	providers []model.DiscoveredSearchProvider
	updatedAt time.Time
}

// Service discovers native site-search URL templates from domains or keywords.
type Service struct {
	client            *http.Client
	timeout           time.Duration
	cacheTTL          time.Duration
	negativeCacheTTL  time.Duration
	userAgent         string
	wikidataAPIURL    string
	allowPrivateHosts bool
	now               func() time.Time

	mu    sync.RWMutex
	cache map[string]cacheEntry
}

// NewService constructs a discovery Service with safe defaults and SSRF guards.
func NewService(opts Options) *Service {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultUpstreamTimeout
	}
	cacheTTL := opts.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultCacheTTL
	}
	negTTL := opts.NegativeCacheTTL
	if negTTL <= 0 {
		negTTL = defaultNegativeTTL
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = defaultDiscoverUA
	}
	wikidataURL := strings.TrimSpace(opts.WikidataAPIURL)
	if wikidataURL == "" && opts.HTTPClient == nil {
		wikidataURL = defaultWikidataAPIURL
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	s := &Service{
		timeout:           timeout,
		cacheTTL:          cacheTTL,
		negativeCacheTTL:  negTTL,
		userAgent:         ua,
		wikidataAPIURL:    wikidataURL,
		allowPrivateHosts: opts.AllowPrivateHosts,
		now:               nowFn,
		cache:             make(map[string]cacheEntry),
	}

	if opts.HTTPClient != nil {
		s.client = opts.HTTPClient
	} else {
		dialer := &net.Dialer{Timeout: timeout, KeepAlive: 15 * time.Second}
		transport := &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			MaxIdleConns:        16,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: timeout,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if s.allowPrivateHosts {
					return dialer.DialContext(ctx, network, addr)
				}
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("dns lookup failed for %q", host)
				}
				for _, ip := range ips {
					if IsPrivateOrReservedIP(ip) {
						return nil, fmt.Errorf("blocked private or reserved IP %s", ip)
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
		}
		s.client = &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	return s
}

// IsPrivateOrReservedIP reports whether ip is non-public (loopback, RFC1918, CGNAT, link-local, etc.).
func IsPrivateOrReservedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if ip.Is4() {
		b := ip.As4()
		// 0.0.0.0/8, 100.64.0.0/10 (CGNAT), 192.0.0.0/24, 192.0.2.0/24, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/4+
		if b[0] == 0 {
			return true
		}
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return true
		}
		if b[0] == 192 && b[1] == 0 && (b[2] == 0 || b[2] == 2) {
			return true
		}
		if b[0] == 198 && (b[1] == 18 || b[1] == 19) {
			return true
		}
		if b[0] == 198 && b[1] == 51 && b[2] == 100 {
			return true
		}
		if b[0] == 203 && b[1] == 0 && b[2] == 113 {
			return true
		}
		if b[0] >= 224 {
			return true
		}
		return false
	}
	// IPv6 documentation 2001:db8::/32
	b := ip.As16()
	if b[0] == 0x20 && b[1] == 0x01 && b[2] == 0x0d && b[3] == 0xb8 {
		return true
	}
	return false
}

// IsSafePublicURL checks whether rawURL is a safe public HTTP(S) URL.
func IsSafePublicURL(rawURL string, allowPrivateHosts bool) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return false
	}
	if allowPrivateHosts {
		return true
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return !IsPrivateOrReservedIP(addr)
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	tld := labels[len(labels)-1]
	if !tldRe.MatchString(tld) {
		return false
	}
	if _, blocked := blockedTLDs[tld]; blocked {
		return false
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return false
	}
	return true
}

// ExtractDomainCandidate extracts a normalized host & URL if rawQuery looks like a domain or URL.
func ExtractDomainCandidate(rawQuery string) (host, normalizedURL string, ok bool) {
	q := strings.TrimSpace(rawQuery)
	if q == "" || strings.ContainsAny(q, " \t\r\n") {
		return "", "", false
	}
	if !domainLikeRe.MatchString(q) {
		return "", "", false
	}
	candidate := q
	lower := strings.ToLower(q)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		candidate = "https://" + q
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return "", "", false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return "", "", false
	}
	tld := labels[len(labels)-1]
	if !tldRe.MatchString(tld) {
		return "", "", false
	}
	if _, blocked := blockedTLDs[tld]; blocked {
		return "", "", false
	}
	return h, u.String(), true
}

// Discover resolves a domain, URL, or website keyword into native site-search providers.
func (s *Service) Discover(ctx context.Context, rawQuery string) model.DiscoverResponse {
	q := strings.TrimSpace(rawQuery)
	runeCount := utf8.RuneCountInString(q)
	if q == "" || runeCount < 2 || runeCount > 128 {
		return model.DiscoverResponse{Query: q, Cached: false, Providers: []model.DiscoveredSearchProvider{}}
	}

	cacheKey := strings.ToLower(q)
	if cached, hit := s.getCache(cacheKey); hit {
		return model.DiscoverResponse{Query: q, Cached: true, Providers: cached}
	}

	type siteCandidate struct {
		url  string
		name string
	}
	var candidates []siteCandidate

	if _, siteURL, ok := ExtractDomainCandidate(q); ok {
		candidates = append(candidates, siteCandidate{url: siteURL})
	} else {
		wdSites := s.resolveSitesViaWikidata(ctx, q)
		for _, ws := range wdSites {
			candidates = append(candidates, siteCandidate{url: ws.url, name: ws.name})
		}
		if len(candidates) < maxCandidateSites && asciiBrandRe.MatchString(q) {
			guessHost := strings.ToLower(q) + ".com"
			guessURL := "https://" + guessHost
			dup := false
			for _, c := range candidates {
				if u, err := url.Parse(c.url); err == nil {
					if strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") == guessHost {
						dup = true
						break
					}
				}
			}
			if !dup {
				candidates = append(candidates, siteCandidate{url: guessURL})
			}
		}
	}

	if len(candidates) > maxCandidateSites {
		candidates = candidates[:maxCandidateSites]
	}

	results := make([]*model.DiscoveredSearchProvider, len(candidates))
	var wg sync.WaitGroup
	for i, c := range candidates {
		wg.Add(1)
		go func(idx int, cand siteCandidate) {
			defer wg.Done()
			results[idx] = s.ProbeSite(ctx, cand.url, cand.name)
		}(i, c)
	}
	wg.Wait()

	providers := make([]model.DiscoveredSearchProvider, 0, len(results))
	seenURLs := make(map[string]struct{}, len(results))
	for _, r := range results {
		if r == nil || r.URL == "" {
			continue
		}
		k := strings.ToLower(r.URL)
		if _, dup := seenURLs[k]; dup {
			continue
		}
		seenURLs[k] = struct{}{}
		providers = append(providers, *r)
	}

	s.putCache(cacheKey, providers)
	return model.DiscoverResponse{Query: q, Cached: false, Providers: providers}
}

// ProbeSite inspects a single site URL via OpenSearch, JSON-LD SearchAction, HTML form, and /opensearch.xml.
func (s *Service) ProbeSite(ctx context.Context, siteURL, hintName string) *model.DiscoveredSearchProvider {
	pageText, finalURL, err := s.safeFetchText(ctx, siteURL, "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1", maxHTMLBytes)
	if err == nil && pageText != "" {
		if finalURL == "" {
			finalURL = siteURL
		}
		fallbackHost := ""
		if u, err := url.Parse(finalURL); err == nil {
			fallbackHost = u.Hostname()
		}
		pageSiteName := extractHTMLSiteName(pageText, fallbackHost)
		if pageSiteName == "" {
			pageSiteName = hintName
		}

		// Layer 1: OpenSearch <link rel="search" ...>
		osLinks := ExtractOpenSearchLinks(pageText, finalURL)
		for i, link := range osLinks {
			if i >= 2 {
				break
			}
			xmlText, xmlFinalURL, err := s.safeFetchText(
				ctx,
				link.href,
				"application/opensearchdescription+xml, application/xml, text/xml, */*;q=0.1",
				maxXMLBytes,
			)
			if err != nil {
				continue
			}
			base := xmlFinalURL
			if base == "" {
				base = link.href
			}
			fallback := link.title
			if fallback == "" {
				fallback = pageSiteName
			}
			if parsed := ParseOpenSearchXML(xmlText, base, fallback); parsed != nil {
				parsed.SiteURL = finalURL
				return parsed
			}
		}

		// Layer 2: JSON-LD schema.org SearchAction
		if parsed := ExtractJSONLDSearchProvider(pageText, finalURL, pageSiteName); parsed != nil {
			parsed.SiteURL = finalURL
			return parsed
		}

		// Layer 3: HTML <form> search input
		if parsed := ExtractHTMLFormSearchProvider(pageText, finalURL, pageSiteName); parsed != nil {
			parsed.SiteURL = finalURL
			return parsed
		}
	}

	// Layer 4: Well-known /opensearch.xml
	if u, err := url.Parse(siteURL); err == nil && u.Scheme != "" && u.Host != "" {
		origin := u.Scheme + "://" + u.Host
		osURL := origin + "/opensearch.xml"
		xmlText, xmlFinalURL, err := s.safeFetchText(
			ctx,
			osURL,
			"application/opensearchdescription+xml, application/xml, text/xml, */*;q=0.1",
			maxXMLBytes,
		)
		if err == nil {
			base := xmlFinalURL
			if base == "" {
				base = osURL
			}
			if parsed := ParseOpenSearchXML(xmlText, base, hintName); parsed != nil {
				parsed.SiteURL = origin
				return parsed
			}
		}
	}

	return nil
}

type wikidataCandidate struct {
	url  string
	name string
}

func (s *Service) resolveSitesViaWikidata(ctx context.Context, keyword string) []wikidataCandidate {
	if s.wikidataAPIURL == "" {
		return nil
	}
	lang := "en"
	if containsCJK(keyword) {
		lang = "zh"
	}
	searchURL := fmt.Sprintf(
		"%s?action=wbsearchentities&search=%s&language=%s&uselang=%s&type=item&limit=4&format=json",
		s.wikidataAPIURL, url.QueryEscape(keyword), lang, lang,
	)

	searchBody, _, err := s.safeFetchText(ctx, searchURL, "application/json", maxXMLBytes)
	if err != nil {
		return nil
	}
	var searchResp struct {
		Search []struct {
			ID string `json:"id"`
		} `json:"search"`
	}
	if err := json.Unmarshal([]byte(searchBody), &searchResp); err != nil {
		return nil
	}
	ids := make([]string, 0, len(searchResp.Search))
	for _, item := range searchResp.Search {
		if wikidataIDRe.MatchString(item.ID) {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	entitiesURL := fmt.Sprintf(
		"%s?action=wbgetentities&ids=%s&props=claims|labels&languages=zh|en&format=json",
		s.wikidataAPIURL, url.QueryEscape(strings.Join(ids, "|")),
	)
	entitiesBody, _, err := s.safeFetchText(ctx, entitiesURL, "application/json", maxHTMLBytes)
	if err != nil {
		return nil
	}
	var entitiesResp struct {
		Entities map[string]struct {
			Labels map[string]struct {
				Value string `json:"value"`
			} `json:"labels"`
			Claims map[string][]struct {
				MainSnak struct {
					DataValue struct {
						Value any `json:"value"`
					} `json:"datavalue"`
				} `json:"mainsnak"`
			} `json:"claims"`
		} `json:"entities"`
	}
	if err := json.Unmarshal([]byte(entitiesBody), &entitiesResp); err != nil {
		return nil
	}

	seenHosts := make(map[string]struct{})
	out := make([]wikidataCandidate, 0, maxCandidateSites)
	for _, id := range ids {
		ent, ok := entitiesResp.Entities[id]
		if !ok {
			continue
		}
		label := ent.Labels[lang].Value
		if label == "" {
			label = ent.Labels["zh"].Value
		}
		if label == "" {
			label = ent.Labels["en"].Value
		}
		if label == "" {
			label = keyword
		}
		for _, claim := range ent.Claims["P856"] {
			raw, ok := claim.MainSnak.DataValue.Value.(string)
			if !ok || raw == "" {
				continue
			}
			if !IsSafePublicURL(raw, s.allowPrivateHosts) {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil {
				continue
			}
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if _, dup := seenHosts[host]; dup {
				continue
			}
			seenHosts[host] = struct{}{}
			out = append(out, wikidataCandidate{url: raw, name: label})
			break
		}
		if len(out) >= maxCandidateSites {
			break
		}
	}
	return out
}

func (s *Service) safeFetchText(ctx context.Context, rawURL, accept string, maxBytes int64) (string, string, error) {
	currentURL := rawURL
	for hop := 0; hop <= maxRedirects; hop++ {
		if !IsSafePublicURL(currentURL, s.allowPrivateHosts) {
			return "", "", errors.New("blocked unsafe host")
		}
		reqCtx, cancel := context.WithTimeout(ctx, s.timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, currentURL, nil)
		if err != nil {
			cancel()
			return "", "", err
		}
		req.Header.Set("User-Agent", s.userAgent)
		req.Header.Set("Accept", accept)

		resp, err := s.client.Do(req)
		if err != nil {
			cancel()
			return "", "", err
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			cancel()
			if loc == "" {
				return "", "", errors.New("redirect without location")
			}
			base, err := url.Parse(currentURL)
			if err != nil {
				return "", "", err
			}
			ref, err := url.Parse(loc)
			if err != nil {
				return "", "", err
			}
			currentURL = base.ResolveReference(ref).String()
			continue
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			cancel()
			return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			return "", "", readErr
		}
		finalURL := currentURL
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		return string(body), finalURL, nil
	}
	return "", "", errors.New("too many redirects")
}

func (s *Service) getCache(key string) ([]model.DiscoveredSearchProvider, bool) {
	s.mu.RLock()
	entry, ok := s.cache[key]
	s.mu.RUnlock()
	if !ok {
		return nil, false
	}
	ttl := s.negativeCacheTTL
	if len(entry.providers) > 0 {
		ttl = s.cacheTTL
	}
	if s.now().Sub(entry.updatedAt) >= ttl {
		s.mu.Lock()
		delete(s.cache, key)
		s.mu.Unlock()
		return nil, false
	}
	out := make([]model.DiscoveredSearchProvider, len(entry.providers))
	copy(out, entry.providers)
	return out, true
}

func (s *Service) putCache(key string, providers []model.DiscoveredSearchProvider) {
	copied := make([]model.DiscoveredSearchProvider, len(providers))
	copy(copied, providers)
	s.mu.Lock()
	if len(s.cache) >= 512 {
		for k := range s.cache {
			delete(s.cache, k)
			break
		}
	}
	s.cache[key] = cacheEntry{providers: copied, updatedAt: s.now()}
	s.mu.Unlock()
}

type openSearchLink struct {
	href  string
	title string
}

// ExtractOpenSearchLinks finds <link rel="search" type="application/opensearchdescription+xml"> entries.
func ExtractOpenSearchLinks(htmlStr, baseURL string) []openSearchLink {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	matches := linkTagRe.FindAllString(htmlStr, -1)
	var out []openSearchLink
	for _, tag := range matches {
		attrs := parseAttributes(tag)
		href := attrs["href"]
		if href == "" {
			continue
		}
		typ := strings.ToLower(attrs["type"])
		relTokens := strings.Fields(strings.ToLower(attrs["rel"]))
		hasSearchRel := false
		for _, tok := range relTokens {
			if tok == "search" {
				hasSearchRel = true
				break
			}
		}
		if strings.Contains(typ, "application/opensearchdescription+xml") ||
			(hasSearchRel && strings.Contains(typ, "opensearch")) {
			ref, err := url.Parse(href)
			if err != nil {
				continue
			}
			out = append(out, openSearchLink{
				href:  base.ResolveReference(ref).String(),
				title: attrs["title"],
			})
		}
	}
	return out
}

type kvParam struct {
	name  string
	value string
}

// NormalizeTemplateToSearchLiteURL converts an OpenSearch or Schema.org URL template to a SearchLite %s URL.
func NormalizeTemplateToSearchLiteURL(rawTemplate, baseURL string, extraParams []kvParam) string {
	tpl := strings.TrimSpace(html.UnescapeString(rawTemplate))
	if tpl == "" {
		return ""
	}
	replaced := false
	if osSearchTermsRe.MatchString(tpl) {
		tpl = osSearchTermsRe.ReplaceAllString(tpl, placeholderSentinel)
		replaced = true
	}
	if !replaced && schemaPlaceholderRe.MatchString(tpl) {
		tpl = schemaPlaceholderRe.ReplaceAllString(tpl, placeholderSentinel)
		replaced = true
	}

	extraApplied := false
	parsedParams := make([]kvParam, 0, len(extraParams))
	for _, p := range extraParams {
		if p.name == "" {
			continue
		}
		val := p.value
		if osSearchTermsRe.MatchString(val) {
			val = osSearchTermsRe.ReplaceAllString(val, placeholderSentinel)
			replaced = true
			extraApplied = true
		} else if optPlaceholderRe.MatchString(strings.TrimSpace(val)) && strings.HasPrefix(strings.TrimSpace(val), "{") && strings.HasSuffix(strings.TrimSpace(val), "?}") {
			continue
		}
		parsedParams = append(parsedParams, kvParam{name: p.name, value: val})
	}

	if !replaced {
		return ""
	}

	tpl = optQueryParamRe.ReplaceAllString(tpl, "$1")
	tpl = qAmpRunRe.ReplaceAllString(tpl, "?")
	tpl = ampRunRe.ReplaceAllString(tpl, "&")
	tpl = trailingQAmpRe.ReplaceAllString(tpl, "")
	tpl = optPlaceholderRe.ReplaceAllString(tpl, "")
	if anyPlaceholderRe.MatchString(tpl) {
		return ""
	}

	base, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(tpl)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	scheme := strings.ToLower(resolved.Scheme)
	if (scheme != "http" && scheme != "https") || resolved.Host == "" {
		return ""
	}

	if extraApplied && len(parsedParams) > 0 {
		q := resolved.Query()
		for _, p := range parsedParams {
			q.Set(p.name, p.value)
		}
		resolved.RawQuery = q.Encode()
	}

	finalURL := strings.ReplaceAll(resolved.String(), placeholderSentinel, "%s")
	if !strings.Contains(finalURL, "%s") || len(finalURL) > 1024 {
		return ""
	}
	return finalURL
}

// ParseOpenSearchXML extracts the primary text/html GET search template from an OpenSearch XML document.
func ParseOpenSearchXML(xmlStr, baseURL, fallbackName string) *model.DiscoveredSearchProvider {
	if !osDescRe.MatchString(xmlStr) {
		return nil
	}
	rawName := fallbackName
	if m := shortNameRe.FindStringSubmatch(xmlStr); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
		rawName = m[1]
	} else if m := longNameRe.FindStringSubmatch(xmlStr); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
		rawName = m[1]
	}

	type scoredURL struct {
		url   string
		score int
	}
	var candidates []scoredURL

	matches := osURLSelfRe.FindAllStringSubmatch(xmlStr, -1)
	for _, m := range matches {
		attrs := parseAttributes("<Url " + m[1] + ">")
		inner := ""
		if len(m) > 2 {
			inner = m[2]
		}
		typ := strings.ToLower(strings.TrimSpace(strings.Split(attrs["type"], ";")[0]))
		if typ == "" {
			typ = "text/html"
		}
		method := strings.ToLower(attrs["method"])
		if method == "" {
			method = "get"
		}
		rel := strings.ToLower(attrs["rel"])
		if method != "get" || rel == "suggestions" {
			continue
		}
		if typ != "text/html" && typ != "application/xhtml+xml" {
			continue
		}
		tpl := attrs["template"]
		if tpl == "" {
			continue
		}

		var params []kvParam
		if inner != "" {
			for _, pt := range osParamRe.FindAllString(inner, -1) {
				pa := parseAttributes(pt)
				if pa["name"] != "" {
					params = append(params, kvParam{name: pa["name"], value: pa["value"]})
				}
			}
		}

		normalized := NormalizeTemplateToSearchLiteURL(tpl, baseURL, params)
		if normalized != "" {
			sc := 1
			if typ == "text/html" {
				sc = 2
			}
			candidates = append(candidates, scoredURL{url: normalized, score: sc})
		}
	}

	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	host := ""
	if u, err := url.Parse(strings.ReplaceAll(candidates[0].url, "%s", "q")); err == nil {
		host = u.Hostname()
	}
	return &model.DiscoveredSearchProvider{
		Name:   cleanSiteName(rawName, host),
		URL:    candidates[0].url,
		IsSafe: 1,
		Source: "opensearch",
	}
}

// ExtractJSONLDSearchProvider extracts schema.org WebSite/SearchAction URL templates from JSON-LD scripts.
func ExtractJSONLDSearchProvider(htmlStr, baseURL, fallbackName string) *model.DiscoveredSearchProvider {
	matches := jsonLdRe.FindAllStringSubmatch(htmlStr, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		var parsed any
		if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &parsed); err != nil {
			continue
		}

		siteName := extractJSONLDWebSiteName(parsed)
		var actions []map[string]any
		collectSearchActions(parsed, &actions)
		for _, action := range actions {
			queryInputName := ""
			switch qi := action["query-input"].(type) {
			case string:
				if nm := queryNameRe.FindStringSubmatch(qi); len(nm) > 1 {
					queryInputName = nm[1]
				}
			case map[string]any:
				if vn, ok := qi["valueName"].(string); ok {
					queryInputName = strings.TrimSpace(vn)
				}
			}

			var targets []any
			if arr, ok := action["target"].([]any); ok {
				targets = arr
			} else if action["target"] != nil {
				targets = []any{action["target"]}
			}

			for _, t := range targets {
				tpl := ""
				switch tv := t.(type) {
				case string:
					tpl = tv
				case map[string]any:
					if s, ok := tv["urlTemplate"].(string); ok && s != "" {
						tpl = s
					} else if s, ok := tv["url"].(string); ok && s != "" {
						tpl = s
					}
				}
				if tpl == "" {
					continue
				}
				if queryInputName != "" {
					tpl = strings.ReplaceAll(tpl, "{"+queryInputName+"}", "{searchTerms}")
				}
				if normalized := NormalizeTemplateToSearchLiteURL(tpl, baseURL, nil); normalized != "" {
					host := ""
					if u, err := url.Parse(strings.ReplaceAll(normalized, "%s", "q")); err == nil {
						host = u.Hostname()
					}
					name := siteName
					if name == "" {
						name = fallbackName
					}
					return &model.DiscoveredSearchProvider{
						Name:   cleanSiteName(name, host),
						URL:    normalized,
						IsSafe: 1,
						Source: "jsonld",
					}
				}
			}
		}
	}
	return nil
}

func extractJSONLDWebSiteName(node any) string {
	var top []any
	switch v := node.(type) {
	case []any:
		top = v
	case map[string]any:
		if g, ok := v["@graph"].([]any); ok {
			top = g
		} else {
			top = []any{v}
		}
	}
	for _, item := range top {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if strings.TrimSpace(name) == "" {
			continue
		}
		if hasType(m["@type"], "website") {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

func hasType(raw any, expected string) bool {
	switch v := raw.(type) {
	case string:
		return strings.EqualFold(v, expected)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.EqualFold(s, expected) {
				return true
			}
		}
	}
	return false
}

func collectSearchActions(node any, out *[]map[string]any) {
	switch v := node.(type) {
	case []any:
		for _, item := range v {
			collectSearchActions(item, out)
		}
	case map[string]any:
		if hasType(v["@type"], "searchaction") {
			*out = append(*out, v)
		}
		if pa, ok := v["potentialAction"]; ok {
			collectSearchActions(pa, out)
		}
		if g, ok := v["@graph"]; ok {
			collectSearchActions(g, out)
		}
	}
}

// ExtractHTMLFormSearchProvider inspects GET <form> elements to infer a native site-search URL.
func ExtractHTMLFormSearchProvider(htmlStr, baseURL, fallbackName string) *model.DiscoveredSearchProvider {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	matches := formRe.FindAllStringSubmatch(htmlStr, -1)
	var best *model.DiscoveredSearchProvider
	bestScore := 0

	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		fa := parseAttributes("<form " + m[1] + ">")
		method := strings.ToLower(fa["method"])
		if method == "" {
			method = "get"
		}
		if method != "get" {
			continue
		}
		actionRaw := strings.TrimSpace(fa["action"])
		if strings.HasPrefix(strings.ToLower(actionRaw), "javascript:") {
			continue
		}

		formHint := strings.ToLower(fa["role"] + " " + fa["id"] + " " + fa["class"] + " " + actionRaw)
		isSearchFormHint := strings.EqualFold(fa["role"], "search") || searchHintRe.MatchString(formHint)

		var hiddenInputs []kvParam
		chosenInput := ""
		chosenScore := 0

		for _, inpTag := range inputRe.FindAllString(m[2], -1) {
			ia := parseAttributes(inpTag)
			name := strings.TrimSpace(ia["name"])
			if name == "" {
				continue
			}
			typ := strings.ToLower(ia["type"])
			if typ == "" {
				typ = "text"
			}
			lowerName := strings.ToLower(name)

			if typ == "hidden" {
				if _, skip := skipHiddenNames[lowerName]; !skip {
					hiddenInputs = append(hiddenInputs, kvParam{name: name, value: ia["value"]})
				}
				continue
			}
			if typ != "search" && typ != "text" {
				continue
			}

			_, isSearchParam := searchParamNames[lowerName]
			score := 0
			if typ == "search" {
				score = 100
			} else if isSearchFormHint && isSearchParam {
				score = 90
			} else if isSearchFormHint {
				score = 70
			} else if isSearchParam {
				inputHint := strings.ToLower(ia["id"] + " " + ia["class"] + " " + ia["placeholder"] + " " + ia["aria-label"])
				if inputHintRe.MatchString(inputHint) || strings.Contains(strings.ToLower(actionRaw), "search") {
					score = 80
				}
			}

			if score > chosenScore {
				chosenScore = score
				chosenInput = name
			}
		}

		if chosenInput == "" || chosenScore <= 0 {
			continue
		}

		refURL := base
		if actionRaw != "" {
			parsedRef, err := url.Parse(actionRaw)
			if err != nil {
				continue
			}
			refURL = base.ResolveReference(parsedRef)
		} else {
			uCopy := *base
			refURL = &uCopy
		}
		scheme := strings.ToLower(refURL.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}

		q := refURL.Query()
		for _, h := range hiddenInputs {
			if h.name != chosenInput && !q.Has(h.name) {
				q.Set(h.name, h.value)
			}
		}
		q.Set(chosenInput, placeholderSentinel)
		refURL.RawQuery = q.Encode()

		finalURL := strings.ReplaceAll(refURL.String(), placeholderSentinel, "%s")
		if !strings.Contains(finalURL, "%s") || len(finalURL) > 1024 {
			continue
		}

		totalScore := chosenScore
		if refURL.Path != "" && refURL.Path != "/" {
			totalScore += 10
		}
		if best == nil || totalScore > bestScore {
			bestScore = totalScore
			best = &model.DiscoveredSearchProvider{
				Name:   cleanSiteName(fallbackName, refURL.Hostname()),
				URL:    finalURL,
				IsSafe: 1,
				Source: "form",
			}
		}
	}

	return best
}

func parseAttributes(tag string) map[string]string {
	attrs := make(map[string]string)
	idx := strings.IndexAny(tag, " \t\r\n")
	if idx == -1 {
		return attrs
	}
	body := tag[idx:]
	matches := attrRe.FindAllStringSubmatch(body, -1)
	for _, m := range matches {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" && m[3] != "" {
			val = m[3]
		}
		if val == "" && m[4] != "" {
			val = m[4]
		}
		attrs[key] = strings.TrimSpace(html.UnescapeString(val))
	}
	return attrs
}

func cleanSiteName(raw, fallbackHost string) string {
	name := strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(raw), " "))
	if name != "" {
		parts := titleSepRe.Split(name, -1)
		if len(parts) > 1 {
			first := strings.TrimSpace(parts[0])
			if utf8.RuneCountInString(name) > 24 && utf8.RuneCountInString(first) >= 2 {
				name = first
			}
		}
		runes := []rune(name)
		if len(runes) > 48 {
			name = strings.TrimSpace(string(runes[:48]))
		}
	}
	if name != "" {
		return name
	}
	return strings.TrimPrefix(strings.TrimSpace(fallbackHost), "www.")
}

func extractHTMLSiteName(htmlStr, fallbackHost string) string {
	ogSiteName := ""
	appName := ""
	for _, tag := range metaTagRe.FindAllString(htmlStr, -1) {
		attrs := parseAttributes(tag)
		prop := strings.ToLower(attrs["property"])
		if prop == "" {
			prop = strings.ToLower(attrs["name"])
		}
		content := attrs["content"]
		if content == "" {
			continue
		}
		if prop == "og:site_name" && ogSiteName == "" {
			ogSiteName = content
		}
		if prop == "application-name" && appName == "" {
			appName = content
		}
	}
	if ogSiteName != "" {
		return cleanSiteName(ogSiteName, fallbackHost)
	}
	if appName != "" {
		return cleanSiteName(appName, fallbackHost)
	}
	if m := titleTagRe.FindStringSubmatch(htmlStr); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
		return cleanSiteName(m[1], fallbackHost)
	}
	return cleanSiteName("", fallbackHost)
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
