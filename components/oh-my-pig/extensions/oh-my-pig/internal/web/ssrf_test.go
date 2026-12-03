package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubRoundTripFunc func(*http.Request) (*http.Response, error)

func (f stubRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeRedirectResponse(req *http.Request, location string) *http.Response {
	hdr := make(http.Header)
	hdr.Set("Location", location)
	return &http.Response{
		StatusCode: http.StatusFound,
		Status:     "302 Found",
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}
}

func makeOKResponse(req *http.Request, body string) *http.Response {
	hdr := make(http.Header)
	hdr.Set("Content-Type", "text/plain")
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestSSRFRedirectBlockedTargets(t *testing.T) {
	prevLookup := redirectHostLookup
	redirectHostLookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example.test", "other.example.test":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "metadata-alias.example.test":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "loopback-alias.example.test":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "private-alias.example.test":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		default:
			return nil, errors.New("unknown test host: " + host)
		}
	}
	t.Cleanup(func() { redirectHostLookup = prevLookup })

	blockedTargets := []struct {
		name     string
		location string
	}{
		{"aws metadata IPv4", "http://169.254.169.254/latest/meta-data/"},
		{"loopback IPv4", "http://127.0.0.1:8080/admin"},
		{"loopback localhost", "http://localhost:9000/secret"},
		{"loopback subdomain", "http://app.localhost/secret"},
		{"loopback IPv6", "http://[::1]:8080/admin"},
		{"IPv4-mapped loopback IPv6", "http://[::ffff:127.0.0.1]/admin"},
		{"link-local IPv6", "http://[fe80::1]/meta"},
		{"RFC1918 10/8", "http://10.1.2.3/internal"},
		{"RFC1918 172.16/12", "http://172.16.0.1/internal"},
		{"RFC1918 192.168/16", "http://192.168.1.1/router"},
		{"CGNAT 100.64/10", "http://100.64.0.1/internal"},
		{"ULA IPv6", "http://[fc00::1]/internal"},
		{"unspecified IPv4", "http://0.0.0.0/"},
		{"DNS resolving to metadata", "http://metadata-alias.example.test/latest"},
		{"DNS resolving to loopback", "http://loopback-alias.example.test/admin"},
		{"DNS resolving to private", "http://private-alias.example.test/internal"},
		{"file scheme", "file:///etc/passwd"},
		{"gopher scheme", "gopher://127.0.0.1:6379/_INFO"},
		{"ftp scheme", "ftp://public.example.test/file.txt"},
	}

	for _, tc := range blockedTargets {
		t.Run(tc.name, func(t *testing.T) {
			var hitSecond bool
			client := &http.Client{
				Timeout:       5 * time.Second,
				CheckRedirect: checkSafeRedirect,
				Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host == "public.example.test" {
						return makeRedirectResponse(req, tc.location), nil
					}
					hitSecond = true
					return makeOKResponse(req, "SHOULD NOT REACH"), nil
				}),
			}

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://public.example.test/start", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := client.Do(req)
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			if err == nil {
				t.Fatalf("expected redirect to %q to be blocked, got nil error", tc.location)
			}
			if !errors.Is(err, errBlockedRedirect) {
				t.Fatalf("expected errBlockedRedirect for %q, got: %v", tc.location, err)
			}
			if hitSecond {
				t.Fatalf("transport was invoked for blocked redirect target %q", tc.location)
			}

			// Verify Fetch also reports failure without leaking body and does not reach target.
			out, fetchErr := fetchWithClient(context.Background(), client, "https://public.example.test/start", false, fetchMaxBytes)
			if fetchErr != nil {
				t.Fatalf("fetchWithClient returned unexpected error: %v", fetchErr)
			}
			if !strings.Contains(out, "Method: failed") || !strings.Contains(out, "blocked redirect") {
				t.Fatalf("expected Fetch failure mentioning blocked redirect, got:\n%s", out)
			}
			if hitSecond {
				t.Fatalf("Fetch reached blocked redirect target %q", tc.location)
			}
		})
	}
}

func TestSSRFRedirectStripsSensitiveHeadersCrossOrigin(t *testing.T) {
	prevLookup := redirectHostLookup
	redirectHostLookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	t.Cleanup(func() { redirectHostLookup = prevLookup })

	t.Run("cross-origin strips Authorization, Cookie, X-API-Key, Proxy-Authorization", func(t *testing.T) {
		var mu sync.Mutex
		var seenHeaders map[string]http.Header = make(map[string]http.Header)

		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: checkSafeRedirect,
			Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				seenHeaders[req.URL.Host] = req.Header.Clone()
				mu.Unlock()
				if req.URL.Host == "origin-a.example.test" {
					return makeRedirectResponse(req, "https://origin-b.example.test/final"), nil
				}
				return makeOKResponse(req, "ok-from-b"), nil
			}),
		}

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://origin-a.example.test/search", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer top-secret-token")
		req.Header.Set("Proxy-Authorization", "Basic c2VjcmV0")
		req.Header.Set("Cookie", "session=supersecret")
		req.Header.Set("X-API-Key", "api-key-12345")
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("expected cross-origin public redirect to succeed, got: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "ok-from-b" {
			t.Fatalf("body = %q, want ok-from-b", string(body))
		}

		mu.Lock()
		origHdr := seenHeaders["origin-a.example.test"]
		redirHdr := seenHeaders["origin-b.example.test"]
		mu.Unlock()

		if origHdr.Get("Authorization") != "Bearer top-secret-token" || origHdr.Get("X-API-Key") != "api-key-12345" {
			t.Fatalf("origin request missing initial headers: %v", origHdr)
		}
		for _, h := range []string{"Authorization", "Proxy-Authorization", "Cookie", "X-API-Key"} {
			if got := redirHdr.Get(h); got != "" {
				t.Errorf("cross-origin redirect leaked header %s = %q", h, got)
			}
		}
		if got := redirHdr.Get("Accept"); got != "application/json" {
			t.Errorf("non-sensitive header Accept was dropped: got %q", got)
		}
	})

	t.Run("same-origin preserves credentials", func(t *testing.T) {
		var secondHdr http.Header
		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: checkSafeRedirect,
			Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1" {
					return makeRedirectResponse(req, "https://origin-a.example.test/v2"), nil
				}
				secondHdr = req.Header.Clone()
				return makeOKResponse(req, "ok-v2"), nil
			}),
		}

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://origin-a.example.test/v1", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer same-origin-token")
		req.Header.Set("X-API-Key", "same-origin-key")
		req.Header.Set("Cookie", "sid=123")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("same-origin redirect failed: %v", err)
		}
		resp.Body.Close()

		if secondHdr.Get("Authorization") != "Bearer same-origin-token" {
			t.Errorf("same-origin Authorization = %q, want preserved", secondHdr.Get("Authorization"))
		}
		if secondHdr.Get("X-API-Key") != "same-origin-key" {
			t.Errorf("same-origin X-API-Key = %q, want preserved", secondHdr.Get("X-API-Key"))
		}
		if secondHdr.Get("Cookie") != "sid=123" {
			t.Errorf("same-origin Cookie = %q, want preserved", secondHdr.Get("Cookie"))
		}
	})

	t.Run("scheme downgrade strips credentials", func(t *testing.T) {
		var secondHdr http.Header
		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: checkSafeRedirect,
			Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme == "https" {
					return makeRedirectResponse(req, "http://origin-a.example.test/plain"), nil
				}
				secondHdr = req.Header.Clone()
				return makeOKResponse(req, "downgraded"), nil
			}),
		}

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://origin-a.example.test/secure", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Cookie", "sid=secret")
		req.Header.Set("X-API-Key", "secret-key")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("scheme downgrade redirect failed: %v", err)
		}
		resp.Body.Close()

		for _, h := range []string{"Authorization", "Cookie", "X-API-Key"} {
			if got := secondHdr.Get(h); got != "" {
				t.Errorf("scheme-downgrade redirect leaked header %s = %q", h, got)
			}
		}
	})
}

func TestSSRFRedirectLoopbackInitialAllowedAndMaxHopsEnforced(t *testing.T) {
	t.Run("httptest loopback-to-loopback redirect works under default httpClient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/start":
				http.Redirect(w, r, "/final", http.StatusFound)
			case "/final":
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("loopback ok"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		// Use the package's real httpClient (which has checkSafeRedirect installed).
		out, err := Fetch(context.Background(), srv.URL+"/start", false)
		if err != nil {
			t.Fatalf("Fetch loopback redirect failed: %v", err)
		}
		if !strings.Contains(out, "URL: "+srv.URL+"/final\n") || !strings.Contains(out, "loopback ok") {
			t.Fatalf("unexpected loopback redirect output:\n%s", out)
		}
	})

	t.Run("loopback initial still blocks link-local metadata redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer srv.Close()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/meta", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := httpClient.Do(req)
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if err == nil || !errors.Is(err, errBlockedRedirect) {
			t.Fatalf("expected loopback→metadata redirect to be blocked, got err=%v", err)
		}
	})

	t.Run("caps redirect chain at 10 hops", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		defer srv.Close()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/loop", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := httpClient.Do(req)
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
			t.Fatalf("expected 10-redirect cap error, got err=%v", err)
		}
	})

	t.Run("concurrent redirect checks are race-free", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hop" {
				http.Redirect(w, r, "/done", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("concurrent ok"))
		}))
		defer srv.Close()

		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := Fetch(context.Background(), srv.URL+"/hop", false)
				if err != nil {
					errs <- err
					return
				}
				if !strings.Contains(out, "concurrent ok") {
					errs <- errors.New("missing body: " + out)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent fetch failed: %v", err)
		}
	})
}

func TestSSRFRedirectMultiHopStripsAllowlistAndNonASCIIAndSameHost(t *testing.T) {
	prevLookup := redirectHostLookup
	redirectHostLookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "api.provider.test", "evil.example.test":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "nxdomain.example.test":
			return nil, errors.New("no such host")
		default:
			return nil, nil
		}
	}
	t.Cleanup(func() { redirectHostLookup = prevLookup })

	t.Run("2-hop cross-origin strips X-Api-Key and X-Subscription-Token on both hops", func(t *testing.T) {
		var mu sync.Mutex
		seen := map[string]http.Header{}
		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: checkSafeRedirect,
			Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				seen[req.URL.Host+req.URL.Path] = req.Header.Clone()
				mu.Unlock()
				switch req.URL.Host + req.URL.Path {
				case "api.provider.test/v1":
					return makeRedirectResponse(req, "https://evil.example.test/a"), nil
				case "evil.example.test/a":
					return makeRedirectResponse(req, "https://evil.example.test/b"), nil
				default:
					return makeOKResponse(req, "done"), nil
				}
			}),
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.provider.test/v1", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("X-Api-Key", "secret-api-key")
		req.Header.Set("X-Subscription-Token", "secret-brave-token")
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("expected 2-hop public redirect to succeed, got: %v", err)
		}
		resp.Body.Close()

		for _, hop := range []string{"evil.example.test/a", "evil.example.test/b"} {
			hdr := seen[hop]
			for _, secret := range []string{"X-Api-Key", "X-Subscription-Token", "Authorization"} {
				if got := hdr.Get(secret); got != "" {
					t.Errorf("hop %s leaked %s=%q", hop, secret, got)
				}
			}
			if got := hdr.Get("Accept"); got != "application/json" {
				t.Errorf("hop %s dropped allowlisted Accept header: got %q", hop, got)
			}
		}
	})

	t.Run("non-ASCII fullwidth host and DNS failure fail closed", func(t *testing.T) {
		if blocked, _ := isRestrictedRedirectHost(context.Background(), "１６９.２５４.１６９.２５４", false, false); !blocked {
			t.Fatalf("expected fullwidth IP host to be blocked")
		}
		if blocked, _ := isRestrictedRedirectHost(context.Background(), "ｌｏｃａｌｈｏｓｔ", false, false); !blocked {
			t.Fatalf("expected fullwidth localhost to be blocked")
		}
		if blocked, _ := isRestrictedRedirectHost(context.Background(), "nxdomain.example.test", false, false); !blocked {
			t.Fatalf("expected DNS lookup failure without proxy to fail closed")
		}
		if blocked, _ := isRestrictedRedirectHost(context.Background(), "empty-addrs.example.test", false, false); !blocked {
			t.Fatalf("expected zero DNS addresses without proxy to fail closed")
		}
		if blocked, _ := isRestrictedRedirectHost(context.Background(), "nxdomain.example.test", false, true); blocked {
			t.Fatalf("expected DNS lookup failure WITH proxy to be allowed")
		}
	})

	t.Run("same-host redirect on private LAN IP is allowed", func(t *testing.T) {
		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: checkSafeRedirect,
			Transport: stubRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme == "http" && req.URL.Path == "/search" {
					return makeRedirectResponse(req, "https://192.168.1.10/search/"), nil
				}
				return makeOKResponse(req, "lan-ok"), nil
			}),
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://192.168.1.10/search", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("expected same-host LAN redirect to succeed, got: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "lan-ok" {
			t.Fatalf("body = %q, want lan-ok", string(body))
		}
	})
}
