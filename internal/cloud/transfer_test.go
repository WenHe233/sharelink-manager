package cloud

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSharedBandwidthBudget(t *testing.T) {
	l := NewBandwidthLimiter(1024)
	now := time.Unix(1000, 0)
	l.last, l.now = now, func() time.Time { return now }
	if err := l.WaitN(context.Background(), BandwidthBurst); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 4)
	for range 4 {
		go func() { done <- l.WaitN(context.Background(), 1024) }()
	}
	for range 4 {
		l.mu.Lock()
		now = now.Add(time.Second)
		close(l.changed)
		l.changed = make(chan struct{})
		l.mu.Unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("shared waiter did not resume")
		}
		select {
		case <-done:
			t.Fatal("parallel downloads exceeded the shared budget")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestBandwidthUpdatesAndCancellation(t *testing.T) {
	l := NewBandwidthLimiter(1)
	_ = l.WaitN(context.Background(), BandwidthBurst)
	done := make(chan error, 1)
	go func() { done <- l.WaitN(context.Background(), BandwidthBurst) }()
	l.Update(0)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("disabling limit did not wake the transfer")
	}
	l.Update(1)
	_ = l.WaitN(context.Background(), BandwidthBurst)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- l.WaitN(ctx, 100) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("limit wait ignored cancellation")
	}
	l.Update(1 << 20)
	go func() { done <- l.WaitN(context.Background(), 100) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("raising limit did not wake waiter")
	}
	l.Update(1)
	if err := l.WaitN(context.Background(), BandwidthBurst+1); err == nil {
		t.Fatal("oversize read accepted")
	}
}

type stalledReader struct{ ctx context.Context }

func (r stalledReader) Read([]byte) (int, error) { <-r.ctx.Done(); return 0, r.ctx.Err() }

func TestPayloadTimeoutExcludesLimiterWait(t *testing.T) {
	l := NewBandwidthLimiter(1)
	_ = l.WaitN(context.Background(), BandwidthBurst)
	request, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &PayloadReader{Context: context.Background(), Body: bytes.NewReader([]byte("ok")), Limiter: l, Cancel: cancel, IdleTimeout: 10 * time.Millisecond}
	done := make(chan error, 1)
	go func() { _, err := io.ReadFull(reader, make([]byte, 2)); done <- err }()
	select {
	case <-request.Done():
		t.Fatal("intentional wait triggered network timeout")
	case <-time.After(35 * time.Millisecond):
	}
	l.Update(0)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("read did not resume")
	}
	request, cancel = context.WithCancel(context.Background())
	defer cancel()
	reader = &PayloadReader{Context: context.Background(), Body: stalledReader{request}, Cancel: cancel, IdleTimeout: 10 * time.Millisecond}
	_, err := reader.Read(make([]byte, 1))
	kind, retryable, _ := Failure(err)
	if kind != "timeout" || !retryable {
		t.Fatal(kind, err)
	}
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestCopyPayloadDistinguishesNetworkProtocolAndDisk(t *testing.T) {
	for _, tc := range []struct {
		data   string
		size   int64
		writer io.Writer
		kind   string
		retry  bool
	}{
		{"abc", 3, io.Discard, "", false},
		{"abc", 4, io.Discard, "network", true},
		{"abcd", 3, io.Discard, "protocol", false},
		{"abc", 3, failedWriter{}, "local", false},
	} {
		err := CopyPayload(context.Background(), bytes.NewBufferString(tc.data), tc.writer, tc.size, nil, func() {}, func(int64) {})
		if tc.kind == "" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		kind, retry, _ := Failure(err)
		if kind != tc.kind || retry != tc.retry {
			t.Fatal(kind, retry, err)
		}
	}
}

func TestRetryAfterAndErrorClassification(t *testing.T) {
	if kind, retry, _ := Failure(NetworkError(context.Background(), context.DeadlineExceeded, "timeout")); kind != "timeout" || !retry {
		t.Fatal("network timeout classification", kind, retry)
	}
	if kind, retry, _ := Failure(&os.PathError{Op: "write", Path: "partial", Err: os.ErrPermission}); kind != "local" || retry {
		t.Fatal("local error classification", kind, retry)
	}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	if deadline := RetryAfter("30", now.Add(900*time.Millisecond)); deadline != now.Add(31*time.Second).Unix() {
		t.Fatal("persisted server cooldown was rounded down", deadline)
	}
	for _, tc := range []struct {
		input string
		want  int64
	}{
		{"120", now.Add(2 * time.Minute).Unix()}, {now.Add(time.Hour).Format(http.TimeFormat), now.Add(time.Hour).Unix()},
		{"-1", 0}, {"broken", 0}, {"99999999999999999999", 0},
	} {
		if got := RetryAfter(tc.input, now); got != tc.want {
			t.Fatal(tc.input, got, tc.want)
		}
	}
	for _, status := range []int{408, 429, 500, 502, 503, 504} {
		_, retry, _ := Failure(HTTPError(status, "", "test"))
		if !retry {
			t.Fatal(status)
		}
	}
	for _, status := range []int{400, 401, 403, 404, 410} {
		_, retry, _ := Failure(HTTPError(status, "", "test"))
		if retry {
			t.Fatal(status)
		}
	}
}

func TestParallelPayloadReadersUseOneBucket(t *testing.T) {
	l := NewBandwidthLimiter(256 * 1024)
	start := time.Now()
	var group sync.WaitGroup
	for range 4 {
		group.Add(1)
		go func() {
			defer group.Done()
			err := CopyPayload(context.Background(), bytes.NewReader(make([]byte, 32*1024)), io.Discard, 32*1024, l, func() {}, func(int64) {})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	if 128*1024 > float64(256*1024)*time.Since(start).Seconds()+BandwidthBurst+1024 {
		t.Fatal("aggregate rate exceeded token bucket allowance")
	}
}

func TestURLHostSanitization(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://user:supersecret@storage-node.example.com:443/dl/token123?auth=xyz", "storage-node.example.com"},
		{"http://storage-node.example.com:80/file", "storage-node.example.com"},
		{"https://storage-node.example.com:8443/dl/secret", "storage-node.example.com:8443"},
		{"http://127.0.0.1:5244/d/share/item?sign=abc", "127.0.0.1:5244"},
		{"socks5://alice:pwd@127.0.0.1:1080", "127.0.0.1:1080"},
		{"", ""},
		{"://bad", ""},
	}
	for _, tc := range cases {
		if got := URLHost(tc.raw); got != tc.want {
			t.Fatalf("URLHost(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestDescribeNetworkErrorAndSecretRedaction(t *testing.T) {
	urlEOF := &url.Error{
		Op:  "Get",
		URL: "https://storage-node.example.com/dl/secret-token-value?sig=private123",
		Err: io.EOF,
	}
	err := NetworkErrorWithHost(context.Background(), urlEOF, "", "下载文件失败")
	msg := err.Error()
	if !strings.Contains(msg, "storage-node.example.com") || !strings.Contains(msg, "EOF") {
		t.Fatalf("expected host and EOF diagnostic, got: %s", msg)
	}
	if strings.Contains(msg, "secret-token-value") || strings.Contains(msg, "private123") {
		t.Fatalf("error message leaked URL path or query secret: %s", msg)
	}

	proxyErr := &url.Error{
		Op:  "Get",
		URL: "https://api.example.com/v1?key=secret",
		Err: errors.New("proxyconnect tcp: dial tcp 127.0.0.1:7890: connectex: No connection could be made because the target machine actively refused it"),
	}
	proxyMsg := DescribeNetworkError(proxyErr, "")
	if !strings.Contains(proxyMsg, "代理端口拒绝连接") || !strings.Contains(proxyMsg, "api.example.com") {
		t.Fatalf("unexpected proxy diagnostic: %s", proxyMsg)
	}
	if strings.Contains(proxyMsg, "secret") {
		t.Fatalf("proxy diagnostic leaked query string: %s", proxyMsg)
	}

	dnsNotFound := &net.DNSError{Name: "missing.example.invalid", IsNotFound: true}
	if got := DescribeNetworkError(dnsNotFound, ""); !strings.Contains(got, "找不到主机 missing.example.invalid") {
		t.Fatalf("unexpected dns diagnostic: %s", got)
	}

	certErr := x509.UnknownAuthorityError{}
	if got := DescribeNetworkError(certErr, "storage-node.example.com"); !strings.Contains(got, "TLS 证书校验失败") || !strings.Contains(got, "storage-node.example.com") {
		t.Fatalf("unexpected cert diagnostic: %s", got)
	}

	resetErr := errors.New("read tcp 10.0.0.2:55555->198.51.100.10:443: wsarecv: An existing connection was forcibly closed by the remote host.")
	if got := DescribeNetworkError(resetErr, "storage-node.example.com"); !strings.Contains(got, "connection reset") || !strings.Contains(got, "storage-node.example.com") {
		t.Fatalf("unexpected reset diagnostic: %s", got)
	}

	rawSecret := errors.New("unexpected failure reaching socks5://alice:topsecret@proxy.example.local:1080 and https://cdn.example.com/private/path?token=999")
	fallback := DescribeNetworkError(rawSecret, "")
	if strings.Contains(fallback, "topsecret") || strings.Contains(fallback, "private/path") || strings.Contains(fallback, "token=999") {
		t.Fatalf("fallback diagnostic leaked credentials or path: %s", fallback)
	}
	if !strings.Contains(fallback, "proxy.example.local:1080") || !strings.Contains(fallback, "cdn.example.com") {
		t.Fatalf("fallback diagnostic should retain sanitized hostnames: %s", fallback)
	}
}

func TestHTTPErrorWithHostAndLocalErrorDiagnostics(t *testing.T) {
	err := HTTPErrorWithHost(503, "45", "storage-node.example.com", "下载失败（HTTP 503）")
	kind, retryable, notBefore := Failure(err)
	if kind != "server" || !retryable || notBefore == 0 {
		t.Fatalf("unexpected classification: kind=%s retry=%v notBefore=%d", kind, retryable, notBefore)
	}
	msg := err.Error()
	for _, want := range []string{"HTTP 503", "节点 storage-node.example.com", "远端服务暂时不可用或维护中", "服务端建议等待"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in %q", want, msg)
		}
	}

	localErr := LocalError(errors.New("write /tmp/a.part: there is not enough space on the disk"), "保存文件失败")
	lKind, lRetry, _ := Failure(localErr)
	if lKind != "local" || lRetry || !strings.Contains(localErr.Error(), "目标磁盘剩余空间不足") {
		t.Fatalf("unexpected local error: kind=%s retry=%v msg=%s", lKind, lRetry, localErr.Error())
	}
}

func TestCopyPayloadForHostDiagnostics(t *testing.T) {
	err := CopyPayloadForHost(context.Background(), "storage-node.example.com", bytes.NewBufferString("abc"), io.Discard, 10, nil, func() {}, func(int64) {})
	if err == nil || !strings.Contains(err.Error(), "节点 storage-node.example.com") || !strings.Contains(err.Error(), "预期 10 字节，实际收到 3 字节") {
		t.Fatalf("expected host and byte count in short-read error, got: %v", err)
	}

	request, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &PayloadReader{Context: context.Background(), Body: stalledReader{request}, Cancel: cancel, IdleTimeout: 10 * time.Millisecond, Host: "storage-node.example.com"}
	_, err = reader.Read(make([]byte, 1))
	if err == nil || !strings.Contains(err.Error(), "节点 storage-node.example.com") || !strings.Contains(err.Error(), "无数据到达") {
		t.Fatalf("expected host and idle duration in timeout error, got: %v", err)
	}
}
