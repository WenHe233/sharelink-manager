// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestHTTPClientPoolCachesByProxy(t *testing.T) {
	pool := NewHTTPClientPool()
	t1, err := pool.Transport("")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := pool.Transport("  ")
	if err != nil {
		t.Fatal(err)
	}
	if t1 != t2 {
		t.Fatal("expected direct transport reuse")
	}

	p1, err := pool.Transport("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := pool.Transport("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 || p1 == t1 {
		t.Fatal("expected per-proxy transport caching distinct from direct")
	}

	s1, err := pool.Transport("socks5h://127.0.0.1:1080")
	if err != nil {
		t.Fatal(err)
	}
	if s1 == p1 {
		t.Fatal("socks5h should use distinct transport")
	}

	c1, err := pool.Client("http://127.0.0.1:7890", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if c1.Transport != p1 || c1.Timeout != 30*time.Second {
		t.Fatal("client did not reuse cached transport or timeout")
	}

	if _, err := pool.Transport("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("expected invalid proxy scheme to fail")
	}
	pool.CloseIdleConnections()
}

func TestBandwidthLimiterUnlimitedRefundShortCircuits(t *testing.T) {
	l := NewBandwidthLimiter(0)
	chBefore := l.changed
	for range 1000 {
		l.refund(1024)
	}
	if l.changed != chBefore {
		t.Fatal("unlimited refund should not churn changed channel")
	}
	if l.readSize(BandwidthBurst) != BandwidthBurst {
		t.Fatal("unlimited readSize should return max")
	}
}

func TestBandwidthLimiterLimitedRefundWakesWaiterWithoutClosingChanged(t *testing.T) {
	l := NewBandwidthLimiter(1024)
	now := time.Unix(2000, 0)
	l.last, l.now = now, func() time.Time { return now }
	if err := l.WaitN(context.Background(), BandwidthBurst); err != nil {
		t.Fatal(err)
	}
	chBefore := l.changed
	done := make(chan error, 1)
	go func() { done <- l.WaitN(context.Background(), 512) }()

	// Wait until goroutine enters wait state.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		w := l.waiters
		l.mu.Unlock()
		if w > 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	l.refund(512)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("refund did not wake waiter")
	}
	if l.changed != chBefore {
		t.Fatal("refund should wake via wake chan rather than broadcasting changed")
	}
}

func TestWaitRetryAfterInlineBudget(t *testing.T) {
	now := time.Now()
	// Without budget (Download behavior): immediately returns notBefore.
	waited, notBefore, err := WaitRetryAfter(context.Background(), "2", now)
	if err != nil || waited || notBefore <= now.Unix() {
		t.Fatalf("expected immediate notBefore without budget: waited=%v notBefore=%d err=%v", waited, notBefore, err)
	}

	// Exceeding budget: immediately returns notBefore.
	ctxShort := WithInlineRetryBudget(context.Background(), 500*time.Millisecond)
	waited, notBefore, err = WaitRetryAfter(ctxShort, "5", now)
	if err != nil || waited || notBefore <= now.Unix() {
		t.Fatalf("expected immediate notBefore when wait exceeds budget: waited=%v notBefore=%d err=%v", waited, notBefore, err)
	}

	// EnsureInlineRetryBudget respects explicit 0.
	ctxZero := EnsureInlineRetryBudget(WithInlineRetryBudget(context.Background(), 0), 60*time.Second)
	if InlineRetryBudget(ctxZero) != 0 {
		t.Fatal("EnsureInlineRetryBudget overwrote explicit 0")
	}
	// EnsureInlineRetryBudget sets default when unset.
	ctxDefault := EnsureInlineRetryBudget(context.Background(), 60*time.Second)
	if InlineRetryBudget(ctxDefault) != 60*time.Second {
		t.Fatal("EnsureInlineRetryBudget did not set default")
	}

	// Within budget using HTTP-date ~1s ahead (fast cancellation test + actual short wait).
	cancelCtx, cancel := context.WithCancel(WithInlineRetryBudget(context.Background(), 10*time.Second))
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	waited, _, err = WaitRetryAfter(cancelCtx, "5", time.Now())
	if waited || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during inline wait: waited=%v err=%v", waited, err)
	}

	// Actual short inline wait succeeds when deadline is ~1s away within budget.
	nearNow := time.Now()
	// RetryAfter("1", nearNow) is ~1s..2s ahead depending on nanoseconds; use exact HTTP time 1s ahead.
	httpDate := nearNow.UTC().Add(1 * time.Second).Format("Mon, 02 Jan 2006 15:04:05 GMT")
	// Note: RFC1123 truncates sub-second, so add 2s if truncated would be in past.
	target := nearNow.UTC().Truncate(time.Second).Add(1 * time.Second)
	if !target.After(nearNow) {
		target = target.Add(time.Second)
	}
	httpDate = target.Format("Mon, 02 Jan 2006 15:04:05 GMT")
	waited, notBefore, err = WaitRetryAfter(WithInlineRetryBudget(context.Background(), 5*time.Second), httpDate, nearNow)
	if err != nil || !waited || notBefore != 0 {
		t.Fatalf("expected inline wait to succeed: waited=%v notBefore=%d err=%v", waited, notBefore, err)
	}
}

func TestDownloadVerifyProgressHelper(t *testing.T) {
	if DownloadVerifyProgress(nil) != nil {
		t.Fatal("expected nil callback")
	}
	var gotDone, gotTotal int64
	cb := DownloadVerifyProgress([]DownloadOptions{{VerifyProgress: func(done, total int64) { gotDone, gotTotal = done, total }}})
	cb(50, 100)
	if gotDone != 50 || gotTotal != 100 {
		t.Fatalf("unexpected callback values: %d/%d", gotDone, gotTotal)
	}
}

type stubProvider struct{}

func (stubProvider) Scan(context.Context) (Folder, error) { return Folder{}, nil }
func (stubProvider) Download(context.Context, Node, *os.Root, string, Progress, ...DownloadOptions) (string, error) {
	return "", nil
}

func TestRegistryOperations(t *testing.T) {
	reg := NewRegistry()
	reg.Register(ProviderSpec{
		ID:                 ProviderOneDrive,
		Aliases:            []string{"onedrive"},
		DisplayName:        "OneDrive Business",
		SupportsPassword:   true,
		AutoDetectPriority: 20,
		ScanTimeout:        30 * time.Minute,
		ParseLink: func(raw string) (ParsedLink, error) {
			if raw == "https://contoso.sharepoint.com/:f:/g/abc" {
				return ParsedLink{ID: "od_1", URL: raw, Provider: ProviderOneDrive}, nil
			}
			return ParsedLink{}, errors.New("not onedrive")
		},
		CanonicalKey:        func(raw string) string { return "canon:" + raw },
		ValidateExternalURL: func(raw string) bool { return raw == "https://contoso.sharepoint.com/:f:/g/abc" },
		NodeURL:             func(sourceURL string, node Node) string { return sourceURL + "#" + node.ID },
		NewClient:           func(cfg ClientConfig) (Provider, error) { return stubProvider{}, nil },
	})
	reg.Register(ProviderSpec{
		ID:                 ProviderWebDAV,
		DisplayName:        "WebDAV",
		SupportsPassword:   true,
		AutoDetectPriority: 70,
		ParseLink: func(raw string) (ParsedLink, error) {
			return ParsedLink{}, errors.New("requires webdav scheme")
		},
		ParseExplicitLink: func(raw string) (ParsedLink, error) {
			return ParsedLink{ID: "dav_1", URL: raw, Provider: ProviderWebDAV}, nil
		},
		NewClient: func(cfg ClientConfig) (Provider, error) { return stubProvider{}, nil },
	})

	// Alias lookup
	spec, ok := reg.Spec("onedrive")
	if !ok || spec.ID != ProviderOneDrive {
		t.Fatalf("alias lookup failed: %+v %v", spec, ok)
	}
	// Auto-detect
	parsed, err := reg.ParseLink("https://contoso.sharepoint.com/:f:/g/abc")
	if err != nil || parsed.ID != "od_1" || parsed.CanonicalKey != "canon:https://contoso.sharepoint.com/:f:/g/abc" {
		t.Fatalf("ParseLink failed: %+v %v", parsed, err)
	}
	// Explicit provider parse
	explicit, err := reg.ParseLinkFor(ProviderWebDAV, "https://dav.example.com/public")
	if err != nil || explicit.ID != "dav_1" || explicit.Provider != ProviderWebDAV {
		t.Fatalf("ParseLinkFor failed: %+v %v", explicit, err)
	}
	// NodeURL prefers node.URL when set, otherwise delegates to spec.NodeURL
	if got := reg.NodeURL("onedrive", "https://contoso.sharepoint.com/:f:/g/abc", Node{ID: "n1"}); got != "https://contoso.sharepoint.com/:f:/g/abc#n1" {
		t.Fatalf("NodeURL fallback mismatch: %s", got)
	}
	if got := reg.NodeURL("onedrive", "https://contoso.sharepoint.com/:f:/g/abc", Node{ID: "n1", URL: "https://direct"}); got != "https://direct" {
		t.Fatalf("NodeURL direct mismatch: %s", got)
	}
	if !reg.ValidateExternalURL("https://contoso.sharepoint.com/:f:/g/abc") || reg.ValidateExternalURL("javascript:alert(1)") {
		t.Fatal("ValidateExternalURL mismatch")
	}
	if _, err := reg.NewClient(ClientConfig{Link: Link{Provider: "onedrive"}}); err != nil {
		t.Fatal(err)
	}
}
