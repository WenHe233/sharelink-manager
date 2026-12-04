// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// HTTPClientPool caches *http.Transport instances per proxy URL so TLS sessions
// and keep-alive connections are reused across scans and downloads.
type HTTPClientPool struct {
	mu         sync.RWMutex
	transports map[string]*http.Transport
}

// DefaultHTTPPool is shared by NewHTTP and all built-in providers unless a custom
// HTTPClientPool is supplied in ClientConfig.
var DefaultHTTPPool = NewHTTPClientPool()

func NewHTTPClientPool() *HTTPClientPool {
	return &HTTPClientPool{
		transports: make(map[string]*http.Transport),
	}
}

// ValidateProxyURL validates an optional proxy URL (empty means direct connection).
func ValidateProxyURL(proxy string) (*url.URL, error) {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return nil, nil
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
		return nil, errors.New("代理地址必须以 http://、https:// 或 socks5:// 开头")
	}
	return u, nil
}

// Transport returns a shared *http.Transport configured for the given proxy URL.
func (p *HTTPClientPool) Transport(proxy string) (*http.Transport, error) {
	if p == nil {
		p = DefaultHTTPPool
	}
	key := strings.TrimSpace(proxy)
	u, err := ValidateProxyURL(key)
	if err != nil {
		return nil, err
	}

	p.mu.RLock()
	if t, ok := p.transports[key]; ok {
		p.mu.RUnlock()
		return t, nil
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.transports[key]; ok {
		return t, nil
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 45 * time.Second
	t.MaxIdleConns = 100
	t.MaxIdleConnsPerHost = 16
	t.IdleConnTimeout = 90 * time.Second
	if u != nil {
		t.Proxy = http.ProxyURL(u)
	}
	p.transports[key] = t
	return t, nil
}

// Client returns a new *http.Client backed by the cached *http.Transport for proxy.
// Callers may safely modify the returned client's Timeout, Jar, or CheckRedirect.
func (p *HTTPClientPool) Client(proxy string, timeout time.Duration) (*http.Client, error) {
	t, err := p.Transport(proxy)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: t, Timeout: timeout}, nil
}

// CloseIdleConnections closes idle keep-alive connections across all pooled transports.
func (p *HTTPClientPool) CloseIdleConnections() {
	if p == nil {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, t := range p.transports {
		t.CloseIdleConnections()
	}
}

func NewHTTP(proxy string) (*http.Client, error) {
	return DefaultHTTPPool.Client(proxy, 2*time.Minute)
}
