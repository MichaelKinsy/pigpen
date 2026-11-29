package sandbox

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// NetAttempt records one intercepted outbound HTTP or CONNECT request.
type NetAttempt struct {
	Method string    `json:"method"`
	Host   string    `json:"host"`
	URL    string    `json:"url"`
	Time   time.Time `json:"time"`
}

// RefusingProxy is a loopback HTTP/HTTPS proxy that records every incoming
// HTTP and CONNECT request and immediately rejects it with 502 Bad Gateway.
type RefusingProxy struct {
	mu       sync.Mutex
	attempts []NetAttempt
	ln       net.Listener
	srv      *http.Server
	url      string
	closed   bool
}

// StartRefusingProxy starts a RefusingProxy listening on 127.0.0.1:0.
func StartRefusingProxy() (*RefusingProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen refusing proxy: %w", err)
	}
	p := &RefusingProxy{
		ln:  ln,
		url: "http://" + ln.Addr().String(),
	}
	p.srv = &http.Server{
		Handler:           http.HandlerFunc(p.handle),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

func (p *RefusingProxy) handle(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if host == "" && r.URL != nil {
		host = r.URL.Host
	}
	reqURL := r.RequestURI
	if reqURL == "" && r.URL != nil {
		reqURL = r.URL.String()
	}

	p.mu.Lock()
	p.attempts = append(p.attempts, NetAttempt{
		Method: r.Method,
		Host:   host,
		URL:    reqURL,
		Time:   time.Now().UTC(),
	})
	p.mu.Unlock()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusBadGateway)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte("blocked by pig-porter refusing proxy (offline run)\n"))
	}
}

// URL returns the proxy's http://127.0.0.1:<port> address.
func (p *RefusingProxy) URL() string {
	if p == nil {
		return ""
	}
	return p.url
}

// Attempts returns a copy of all intercepted network attempts.
func (p *RefusingProxy) Attempts() []NetAttempt {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]NetAttempt, len(p.attempts))
	copy(out, p.attempts)
	return out
}

// Reset clears the recorded network attempts.
func (p *RefusingProxy) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.attempts = p.attempts[:0]
	p.mu.Unlock()
}

// Close shuts down the refusing proxy listener and server.
func (p *RefusingProxy) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	srv := p.srv
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return srv.Close()
	}
	return nil
}
