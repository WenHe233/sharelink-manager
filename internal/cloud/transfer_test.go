package cloud

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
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
