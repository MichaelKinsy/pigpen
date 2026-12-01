package web

// Unified web_search tool execution, provider chain dispatch, and SDK registration.
// upstream: packages/coding-agent/src/web/search/index.ts

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/intent"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/schemaorder"
)

//go:embed web-search.md
var webSearchDescription string

//go:embed web-search-system.md
var webSearchSystemPrompt string

// Setting reads an omp setting by key for the active session (e.g.
// "models.offline", "providers.webKeyless", "providers.webSearchTimeoutSeconds",
// "exa.enabled", "searxng.endpoint", "searxng.token", "searxng.basicUsername",
// "searxng.basicPassword", "searxng.categories", "searxng.engines",
// "searxng.language", "searxng.safesearch").
// Nil falls back to omp's defaults. Assigned by the integrator to settings.Any.
var Setting func(ctx sdk.Context, key string) any

// maxHTTPRedirects caps redirect chains identically to net/http's default (10 hops).
const maxHTTPRedirects = 10

// errBlockedRedirect is returned when a redirect violates the SSRF redirect policy.
var errBlockedRedirect = errors.New("blocked redirect")

// safeRedirectHeaders is the tight allowlist of headers preserved on
// cross-origin redirects. Every other header (Authorization, Proxy-Authorization,
// Cookie, X-Api-Key, X-Subscription-Token, etc.) is stripped.
var safeRedirectHeaders = map[string]struct{}{
	"User-Agent":      {},
	"Accept":          {},
	"Accept-Language": {},
	"Accept-Encoding": {},
	"Content-Type":    {},
	"Referer":         {},
}

// redirectHostLookup resolves redirect target hostnames to IP addresses.
// Overridable in tests so SSRF checks can be verified deterministically without
// real DNS queries.
var redirectHostLookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return addrs, nil
}

// isLoopbackHost reports whether host (already stripped of port) is a loopback
// literal or localhost hostname.
func isLoopbackHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if addr, err := parseIPHost(h); err == nil {
		return addr.IsLoopback()
	}
	return false
}

// parseIPHost parses an IPv4/IPv6 host string (stripping any IPv6 zone ID and
// unmapping IPv4-mapped IPv6 addresses like ::ffff:127.0.0.1).
func parseIPHost(host string) (netip.Addr, error) {
	h := strings.TrimSpace(host)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return netip.Addr{}, err
	}
	return addr.Unmap(), nil
}

// isRestrictedRedirectAddr reports whether addr targets a non-public destination
// (loopback, RFC1918/ULA private, link-local / cloud metadata 169.254.0.0/16 & fe80::/10,
// CGNAT 100.64.0.0/10, unspecified, or multicast).
func isRestrictedRedirectAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	// Carrier-grade NAT (RFC 6598): 100.64.0.0/10
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return true
		}
		// 0.0.0.0/8 ("this network") and 240.0.0.0/4 (reserved/broadcast)
		if b[0] == 0 || b[0] >= 240 {
			return true
		}
	}
	return false
}

// isRestrictedRedirectHost reports whether host targets a private, loopback,
// link-local, or otherwise non-public address. When allowLoopback is true,
// loopback targets are permitted (used when the initial request itself targeted
// loopback, e.g. httptest.NewServer).
func isRestrictedRedirectHost(ctx context.Context, host string, allowLoopback bool, hasProxy bool) (bool, string) {
	for i := range len(host) {
		if host[i] >= 0x80 {
			return true, fmt.Sprintf("non-ASCII host %q", host)
		}
	}
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return true, "empty host"
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		if allowLoopback {
			return false, ""
		}
		return true, fmt.Sprintf("loopback host %q", host)
	}
	if addr, err := parseIPHost(h); err == nil {
		if addr.IsLoopback() {
			if allowLoopback {
				return false, ""
			}
			return true, fmt.Sprintf("loopback address %s", addr)
		}
		if isRestrictedRedirectAddr(addr) {
			return true, fmt.Sprintf("non-public address %s", addr)
		}
		return false, ""
	}
	if redirectHostLookup != nil {
		addrs, err := redirectHostLookup(ctx, h)
		if err != nil || len(addrs) == 0 {
			if hasProxy {
				return false, ""
			}
			if err != nil {
				return true, fmt.Sprintf("DNS lookup failed for %q: %v", host, err)
			}
			return true, fmt.Sprintf("DNS lookup returned no addresses for %q", host)
		}
		for _, raw := range addrs {
			addr := raw.Unmap()
			if addr.IsLoopback() {
				if allowLoopback {
					continue
				}
				return true, fmt.Sprintf("host %q resolves to loopback address %s", host, addr)
			}
			if isRestrictedRedirectAddr(addr) {
				return true, fmt.Sprintf("host %q resolves to non-public address %s", host, addr)
			}
		}
	}
	return false, ""
}

// sameOrigin reports whether two URLs share the same scheme, host (case-insensitive),
// and effective port.
func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	schemeA := strings.ToLower(a.Scheme)
	schemeB := strings.ToLower(b.Scheme)
	if schemeA != schemeB {
		return false
	}
	hostA := strings.ToLower(a.Hostname())
	hostB := strings.ToLower(b.Hostname())
	if hostA != hostB {
		return false
	}
	return effectivePort(schemeA, a.Port()) == effectivePort(schemeB, b.Port())
}

func effectivePort(scheme, port string) string {
	if port != "" {
		return port
	}
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

// stripSensitiveHeaders removes every header outside safeRedirectHeaders on
// cross-origin redirects.
func stripSensitiveHeaders(req *http.Request) {
	if req == nil || req.Header == nil {
		return
	}
	for k := range req.Header {
		if _, ok := safeRedirectHeaders[http.CanonicalHeaderKey(k)]; !ok {
			delete(req.Header, k)
		}
	}
}

type redirectedCrossHostKey struct{}

// checkSafeRedirect enforces SSRF and credential-leakage protections on HTTP redirects:
//   - Caps redirect chains at 10 hops.
//   - Blocks non-http(s) schemes (e.g. file://, gopher://, ftp://).
//   - Exempts same-hostname redirects back to the initial host (so LAN/intranet
//     servers doing trailing-slash or http->https redirects work normally).
//   - Blocks redirects from public/non-loopback hosts to private, loopback, or
//     link-local/metadata addresses (e.g. 169.254.169.254, 127.0.0.1, ::1, fe80::),
//     non-ASCII hosts, and unresolvable hosts (unless a proxy is configured).
//   - Allows loopback→loopback redirects when the initial request itself targeted
//     loopback (so local servers and httptest tests continue working cleanly).
//   - Strips all headers outside safeRedirectHeaders whenever ANY prior hop in
//     via is cross-origin to req.URL.
func checkSafeRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxHTTPRedirects {
		return fmt.Errorf("stopped after %d redirects", maxHTTPRedirects)
	}
	if req == nil || req.URL == nil {
		return fmt.Errorf("%w: missing redirect URL", errBlockedRedirect)
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported redirect scheme %q", errBlockedRedirect, req.URL.Scheme)
	}

	sameInitialHost := len(via) > 0 && via[0] != nil && via[0].URL != nil &&
		strings.EqualFold(via[0].URL.Hostname(), req.URL.Hostname())
	initialLoopback := len(via) > 0 && via[0] != nil && via[0].URL != nil && isLoopbackHost(via[0].URL.Hostname())
	if !sameInitialHost {
		proxyURL, proxyErr := http.ProxyFromEnvironment(req)
		hasProxy := proxyErr == nil && proxyURL != nil
		if blocked, reason := isRestrictedRedirectHost(req.Context(), req.URL.Hostname(), initialLoopback, hasProxy); blocked {
			return fmt.Errorf("%w: target %q (%s)", errBlockedRedirect, req.URL.Redacted(), reason)
		}
		if !initialLoopback && !hasProxy {
			*req = *req.WithContext(context.WithValue(req.Context(), redirectedCrossHostKey{}, true))
		}
	}

	for _, p := range via {
		if p == nil || !sameOrigin(p.URL, req.URL) {
			stripSensitiveHeaders(req)
			break
		}
	}
	return nil
}

func newSafeHTTPTransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if ctx != nil && ctx.Value(redirectedCrossHostKey{}) == true {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid redirect dial target %q: %v", errBlockedRedirect, addr, err)
			}
			if blocked, reason := isRestrictedRedirectHost(ctx, host, false, false); blocked {
				return nil, fmt.Errorf("%w: dial target %q (%s)", errBlockedRedirect, addr, reason)
			}
			if ip, err := parseIPHost(host); err == nil {
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			addrs, err := redirectHostLookup(ctx, host)
			if err != nil || len(addrs) == 0 {
				return nil, fmt.Errorf("%w: dial DNS lookup failed for %q", errBlockedRedirect, host)
			}
			var lastErr error
			for _, raw := range addrs {
				ip := raw.Unmap()
				if isRestrictedRedirectAddr(ip) {
					return nil, fmt.Errorf("%w: dial target %q resolved to non-public %s", errBlockedRedirect, host, ip)
				}
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		}
		return dialer.DialContext(ctx, network, addr)
	}
	return tr
}

// httpClient is the single HTTP client used by all search providers and Fetch.
// Tests replace it (or its Transport) to route against httptest servers.
var httpClient = &http.Client{
	Timeout:       DefaultWebSearchTimeoutSeconds * time.Second,
	Transport:     newSafeHTTPTransport(),
	CheckRedirect: checkSafeRedirect,
}

// KeylessProvider is an optional interface for providers that may run without
// a user-configured credential (e.g., Hacker News Algolia API, Keenable public).
// upstream: packages/coding-agent/src/web/search/providers/base.ts:111-125
type KeylessProvider interface {
	IsKeyless() bool
}

const (
	// maxFallbackReasonChars caps each provider failure reason in fallback notes and Details.
	// upstream: packages/coding-agent/src/web/search/index.ts:124
	maxFallbackReasonChars = 240
	// rateLimitCooldown is how long an engine that answered HTTP 429 is skipped by the automatic chain.
	// upstream: packages/coding-agent/src/web/search/index.ts:150
	rateLimitCooldown = 5 * time.Minute
)

var (
	rateLimitedMu    sync.Mutex
	rateLimitedUntil = map[string]time.Time{}
	wsCollapseRe     = regexp.MustCompile(`\s+`)
)

// resetRateLimitCooldowns clears the 429 cooldown map (for tests).
func resetRateLimitCooldowns() {
	rateLimitedMu.Lock()
	clear(rateLimitedUntil)
	rateLimitedMu.Unlock()
}

// sdkContextKey carries the active sdk.Context through a Go context.Context so
// settings lookups inside ExecuteSearch and provider methods see the session's
// settings store without changing the public ExecuteSearch signature.
type sdkContextKey struct{}

func withSDKContext(ctx context.Context, sctx sdk.Context) context.Context {
	return context.WithValue(ctx, sdkContextKey{}, sctx)
}

func sdkContextFrom(ctx context.Context) sdk.Context {
	if ctx == nil {
		return sdk.Context{}
	}
	sctx, _ := ctx.Value(sdkContextKey{}).(sdk.Context)
	return sctx
}

// readSetting queries the integrator-assigned Setting hook.
func readSetting(ctx context.Context, key string) (any, bool) {
	if Setting == nil {
		return nil, false
	}
	v := Setting(sdkContextFrom(ctx), key)
	if v == nil {
		return nil, false
	}
	return v, true
}

func settingBool(ctx context.Context, key string, def bool) bool {
	v, ok := readSetting(ctx, key)
	if !ok {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func settingFloat(ctx context.Context, key string) (float64, bool) {
	v, ok := readSetting(ctx, key)
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func settingString(ctx context.Context, key string) (string, bool) {
	v, ok := readSetting(ctx, key)
	if !ok {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", false
}

// truthyEnvFlag mirrors PiG's coding/cli/main.go:1891-1896 (and upstream main.ts):
// "1", "true", or "yes", case-insensitively.
func truthyEnvFlag(v string) bool {
	lower := strings.ToLower(v)
	return v == "1" || lower == "true" || lower == "yes"
}

// isOffline reports whether offline mode is active via PiG's process env
// (PI_OFFLINE / PIG_OFFLINE; PiG sets PI_OFFLINE=1 in coding/cli/main.go:1875)
// or omp's `models.offline` setting.
// upstream: packages/coding-agent/src/web/search/index.ts:330-341,510
func isOffline(ctx context.Context) bool {
	if truthyEnvFlag(os.Getenv("PI_OFFLINE")) || truthyEnvFlag(strings.TrimSpace(os.Getenv("PIG_OFFLINE"))) {
		return true
	}
	return settingBool(ctx, "models.offline", false)
}

// webKeylessEnabled returns whether keyless third-party web services are allowed.
// Mirrors omp's `providers.webKeyless` setting (default true; no env var in omp).
// upstream: packages/coding-agent/src/session/settings.ts:1522-1533
func webKeylessEnabled(ctx context.Context) bool {
	return settingBool(ctx, "providers.webKeyless", true)
}

// configuredSearchTimeout returns the timeout from `providers.webSearchTimeoutSeconds`,
// clamped to MaxWebSearchTimeoutSeconds, or the default 60s when unset/invalid.
// upstream: packages/coding-agent/src/web/search/index.ts:307-315
func configuredSearchTimeout(ctx context.Context) time.Duration {
	if secs, ok := settingFloat(ctx, "providers.webSearchTimeoutSeconds"); ok && secs > 0 {
		if secs > MaxWebSearchTimeoutSeconds {
			secs = MaxWebSearchTimeoutSeconds
		}
		return time.Duration(math.Ceil(secs*1000)) * time.Millisecond
	}
	return DefaultWebSearchTimeoutSeconds * time.Second
}

func isProviderKeyless(p SearchProvider) bool {
	if kp, ok := p.(KeylessProvider); ok {
		return kp.IsKeyless()
	}
	return false
}

func isRateLimited(id string) bool {
	rateLimitedMu.Lock()
	until, ok := rateLimitedUntil[id]
	if ok && !nowFunc().Before(until) {
		delete(rateLimitedUntil, id)
		ok = false
	}
	rateLimitedMu.Unlock()
	return ok
}

func markRateLimited(id string) {
	rateLimitedMu.Lock()
	rateLimitedUntil[id] = nowFunc().Add(rateLimitCooldown)
	rateLimitedMu.Unlock()
}

// targetsHackerNews reports whether every site: in a query is exactly news.ycombinator.com.
// upstream: packages/coding-agent/src/web/search/index.ts:295-296
func targetsHackerNews(q StructuredQuery) bool {
	if len(q.Sites) == 0 {
		return false
	}
	for _, s := range q.Sites {
		host := s
		if idx := strings.IndexByte(s, '/'); idx >= 0 {
			host = s[:idx]
		}
		if host != "news.ycombinator.com" {
			return false
		}
	}
	return true
}

// buildFailureDetails converts provider failures into SearchFailureDetail records.
// upstream: packages/coding-agent/src/web/search/index.ts:127-137
func buildFailureDetails(failures []providerFailure) []SearchFailureDetail {
	if len(failures) == 0 {
		return nil
	}
	out := make([]SearchFailureDetail, 0, len(failures))
	for _, f := range failures {
		reason := formatSearchProviderFailure(f.err, f.id, f.label)
		reason = strings.TrimSuffix(strings.TrimSpace(wsCollapseRe.ReplaceAllString(reason, " ")), ".")
		detail := SearchFailureDetail{
			Provider: f.id,
			Label:    f.label,
			Reason:   truncateText(reason, maxFallbackReasonChars),
		}
		var spe *SearchProviderError
		if errors.As(f.err, &spe) && spe.Status != 0 {
			detail.Status = spe.Status
		}
		out = append(out, detail)
	}
	return out
}

// fallbackNotes builds the note naming candidates that failed before servedLabel answered.
// upstream: packages/coding-agent/src/web/search/index.ts:144-147
func fallbackNotes(failed []SearchFailureDetail, servedLabel string) []string {
	if len(failed) == 0 {
		return nil
	}
	parts := make([]string, len(failed))
	for i, f := range failed {
		parts[i] = fmt.Sprintf("%s failed (%s)", f.Label, f.Reason)
	}
	return []string{fmt.Sprintf("answered by %s after %s", servedLabel, strings.Join(parts, " and "))}
}

// ExecuteSearch runs the web search pipeline over the configured provider chain.
// upstream: packages/coding-agent/src/web/search/index.ts:266-538
func ExecuteSearch(ctx context.Context, params SearchParams) (string, SearchResultDetails) {
	return executeSearchWithProviders(ctx, httpClient, defaultProviders, params)
}

func executeSearchWithProviders(
	ctx context.Context,
	client *http.Client,
	providers []SearchProvider,
	params SearchParams,
) (string, SearchResultDetails) {
	parsed := ParseSearchQuery(params.Query)
	params.ParsedQuery = &parsed
	if params.SystemPrompt == "" {
		params.SystemPrompt = strings.TrimSpace(webSearchSystemPrompt)
	}
	if params.Timeout <= 0 {
		params.Timeout = configuredSearchTimeout(ctx)
	} else if maxD := MaxWebSearchTimeoutSeconds * time.Second; params.Timeout > maxD {
		params.Timeout = maxD
	}

	// Route site:news.ycombinator.com queries to Hacker News first.
	// upstream: packages/coding-agent/src/web/search/providers/hackernews.ts:6-7
	ordered := providers
	if targetsHackerNews(parsed) {
		var hn, rest []SearchProvider
		for _, p := range providers {
			if p.ID() == "hackernews" {
				hn = append(hn, p)
			} else {
				rest = append(rest, p)
			}
		}
		if len(hn) == 0 {
			hn = []SearchProvider{hackerNewsProvider{}}
		}
		ordered = append(hn, rest...)
	}

	offline := isOffline(ctx)
	keylessAllowed := webKeylessEnabled(ctx)
	scope := ScopeConstraints(parsed)

	type scopeMiss struct {
		id    string
		label string
	}
	var scopeMisses []scopeMiss
	var failures []providerFailure
	availableCount := 0
	keylessSkipped := false
	var lastLabel string
	failedProvider := "none"

	for _, prov := range ordered {
		// All ported providers are external network search backends (modelKind === "search"
		// in omp, never the active session's model provider), so under offline every
		// candidate is skipped before touching the network.
		// upstream: packages/coding-agent/src/web/search/index.ts:330-341
		if offline {
			continue
		}
		if isRateLimited(prov.ID()) {
			minutes := int(rateLimitCooldown / time.Minute)
			failedProvider = prov.ID()
			failures = append(failures, providerFailure{
				id:    prov.ID(),
				label: prov.Label(),
				err:   fmt.Errorf("skipped: rate-limited (429) within the last %d minutes", minutes),
			})
			continue
		}
		if !keylessAllowed && isProviderKeyless(prov) {
			keylessSkipped = true
			continue
		}
		if prov.ID() == "exa" && !settingBool(ctx, "exa.enabled", true) {
			continue
		}
		if avail, ok := prov.(ctxAvailableProvider); ok {
			if !avail.IsAvailableCtx(ctx) {
				continue
			}
		} else if !prov.IsAvailable() {
			continue
		}
		availableCount++
		lastLabel = prov.Label()

		response, err := prov.Search(ctx, client, params)
		if err != nil {
			if ctx.Err() != nil {
				msg := ctx.Err().Error()
				return "Error: " + msg, SearchResultDetails{
					Response: SearchResponse{Provider: prov.ID(), Sources: []SearchSource{}},
					Error:    msg,
				}
			}
			failedProvider = prov.ID()
			failures = append(failures, providerFailure{id: prov.ID(), label: prov.Label(), err: err})
			var spe *SearchProviderError
			if errors.As(err, &spe) && spe.Status == http.StatusTooManyRequests {
				markRateLimited(prov.ID())
			}
			continue
		}

		// Central directive post-filter matching omp v19.1.1.
		// upstream: packages/coding-agent/src/web/search/index.ts:434-462
		finalResponse := response
		if finalResponse.Sources == nil {
			finalResponse.Sources = []SearchSource{}
		}
		var constraintNotes []string
		if parsed.HasConstraints && (len(response.Sources) > 0 || len(response.Citations) > 0) {
			filtered := ApplyQueryConstraints(response.Sources, parsed)
			if len(filtered.Sources) != len(response.Sources) {
				if filtered.Sources == nil {
					finalResponse.Sources = []SearchSource{}
				} else {
					finalResponse.Sources = filtered.Sources
				}
			}
			for _, label := range filtered.Dropped {
				constraintNotes = append(constraintNotes, fmt.Sprintf("no results matched `%s`; the constraint was relaxed", label))
			}

			var filteredCitations []SearchCitation
			if scope != nil && len(response.Citations) > 0 {
				for _, c := range response.Citations {
					if scope.Matches(SearchSource{Title: c.Title, URL: c.URL}) {
						filteredCitations = append(filteredCitations, c)
					}
				}
				finalResponse.Citations = filteredCitations
			} else {
				filteredCitations = response.Citations
			}
			if scope != nil {
				if len(filtered.Sources) == 0 && len(filteredCitations) == 0 {
					scopeMisses = append(scopeMisses, scopeMiss{id: prov.ID(), label: prov.Label()})
					continue
				}
				offScope := 0
				for _, src := range response.Sources {
					if !scope.Matches(src) {
						offScope++
					}
				}
				offScope += len(response.Citations) - len(filteredCitations)
				if strings.TrimSpace(response.Answer) != "" && offScope > 0 {
					constraintNotes = append(constraintNotes, fmt.Sprintf(
						"removed %s outside `%s`; the answer text is unfiltered and may draw on them",
						formatCount("source", offScope), scope.Label,
					))
				}
			}
		}

		if !hasRenderableSearchContent(finalResponse) {
			err := &SearchProviderError{
				Provider: prov.ID(),
				Message:  fmt.Sprintf("%s returned no renderable search content.", prov.Label()),
				Status:   204,
			}
			failedProvider = prov.ID()
			failures = append(failures, providerFailure{id: prov.ID(), label: prov.Label(), err: err})
			continue
		}

		failed := buildFailureDetails(failures)
		notes := append(fallbackNotes(failed, prov.Label()), constraintNotes...)
		text := formatForLLM(finalResponse, notes)
		details := SearchResultDetails{Response: finalResponse}
		if len(failed) > 0 {
			details.Failures = failed
		}
		return text, details
	}

	if scope != nil && len(scopeMisses) > 0 {
		labels := make([]string, len(scopeMisses))
		for i, m := range scopeMisses {
			labels[i] = m.label
		}
		searched := strings.Join(labels, ", ")
		notes := fallbackNotes(buildFailureDetails(failures), searched)
		lines := make([]string, 0, len(notes)+1)
		for _, note := range notes {
			lines = append(lines, "Note: "+note)
		}
		lines = append(lines, fmt.Sprintf("No results from %s matched `%s`.", searched, scope.Label))
		return strings.Join(lines, "\n"), SearchResultDetails{
			Response: SearchResponse{Provider: scopeMisses[0].id, Sources: []SearchSource{}},
		}
	}

	if availableCount == 0 && len(failures) == 0 {
		// upstream: packages/coding-agent/src/web/search/index.ts:509-521
		msg := "No web search model configured."
		if offline {
			msg = "No web search backend is available on the active model's provider under --offline."
		} else if keylessSkipped {
			msg = "No configured web search service is available, and providers.webKeyless is off. Configure a search credential or turn providers.webKeyless on."
		}
		return "Error: " + msg, SearchResultDetails{
			Response: SearchResponse{Provider: "none", Sources: []SearchSource{}},
			Error:    msg,
		}
	}

	var msg string
	if len(failures) > 1 {
		msg = "All web search providers failed: " + formatSearchProviderFailures(failures)
	} else if len(failures) == 1 {
		f := failures[0]
		msg = formatSearchProviderFailure(f.err, f.id, f.label)
	} else {
		if lastLabel == "" {
			lastLabel = "web search provider"
		}
		msg = "Unknown error from " + lastLabel
	}

	return "Error: " + msg, SearchResultDetails{
		Response: SearchResponse{Provider: failedProvider, Sources: []SearchSource{}},
		Error:    msg,
		Failures: buildFailureDetails(failures),
	}
}

// webSearchSchema mirrors omp's webSearchSchema verbatim.
// upstream: packages/coding-agent/src/web/search/index.ts:44-51
func webSearchSchema() sdk.Schema {
	return sdk.Schema{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{"type": "string"},
			"recency": map[string]any{
				"type": "string",
				"enum": []any{"day", "week", "month", "year"},
			},
			"limit":              map[string]any{"type": "number"},
			"max_tokens":         map[string]any{"type": "number"},
			"temperature":        map[string]any{"type": "number"},
			"num_search_results": map[string]any{"type": "number"},
		},
		"required":             []any{"query"},
		"additionalProperties": false,
	}
}

func readIntParam(params map[string]any, key string) int {
	v, ok := params[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func readFloatParam(params map[string]any, key string) *float64 {
	v, ok := params[key]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
		f := n
		return &f
	case int:
		f := float64(n)
		return &f
	}
	return nil
}

func webSearchToolDef() sdk.ToolDefinition {
	readOnly := true
	openWorld := true
	return sdk.ToolDefinition{
		Name:          "web_search",
		Label:         "Web Search",
		Description:   strings.TrimSpace(webSearchDescription),
		PromptSnippet: "Search the web for up-to-date information",
		Parameters:    webSearchSchema(),
		Annotations: &sdk.ToolAnnotations{
			ReadOnlyHint:  &readOnly,
			OpenWorldHint: &openWorld,
		},
		Execute: handleWebSearch,
	}
}

func handleWebSearch(ctx sdk.Context, params map[string]any) (any, error) {
	query, _ := params["query"].(string)
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query is required")
	}
	recency, _ := params["recency"].(string)
	switch recency {
	case "", "day", "week", "month", "year":
	default:
		return nil, fmt.Errorf("invalid recency %q: must be day, week, month, or year", recency)
	}

	goCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if done := ctx.Done(); done != nil {
		go func() {
			select {
			case <-done:
				cancel()
			case <-goCtx.Done():
			}
		}()
	}

	text, details := ExecuteSearch(withSDKContext(goCtx, ctx), SearchParams{
		Query:            query,
		Recency:          recency,
		Limit:            readIntParam(params, "limit"),
		MaxOutputTokens:  readIntParam(params, "max_tokens"),
		Temperature:      readFloatParam(params, "temperature"),
		NumSearchResults: readIntParam(params, "num_search_results"),
	})
	if goCtx.Err() != nil {
		return nil, goCtx.Err()
	}
	return sdk.ToolResult{
		Content: text,
		Details: details,
	}, nil
}

// Register installs the web_search tool on e without performing any I/O.
func Register(e *sdk.Extension) {
	def := schemaorder.Apply(webSearchToolDef())
	e.RegisterTool(intent.Tool(def))
	intent.RegisterSync(e, def)
}
