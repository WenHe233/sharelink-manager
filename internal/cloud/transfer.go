package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// DefaultScanInlineRetryBudget is the maximum server Retry-After delay that Scan
// operations wait out inline before aborting with a TransferError.
const DefaultScanInlineRetryBudget = 60 * time.Second

// ScanOptions configures optional scan execution policies.
type ScanOptions struct {
	InlineRetryBudget time.Duration
}

type inlineRetryBudgetKey struct{}

// WithInlineRetryBudget attaches an inline Retry-After wait budget to ctx.
// Scan operations use this to wait out brief rate-limit delays (e.g. <= 60s)
// without aborting the entire scan, while downloads leave the budget unset (0)
// so TransferError{NotBefore} is returned immediately to free download slots.
func WithInlineRetryBudget(ctx context.Context, maxWait time.Duration) context.Context {
	if maxWait < 0 {
		maxWait = 0
	}
	return context.WithValue(ctx, inlineRetryBudgetKey{}, maxWait)
}

// EnsureInlineRetryBudget sets maxWait on ctx only if the caller has not already
// explicitly configured an inline retry budget (including 0 to disable waiting).
func EnsureInlineRetryBudget(ctx context.Context, maxWait time.Duration) context.Context {
	if ctx == nil {
		return WithInlineRetryBudget(context.Background(), maxWait)
	}
	if _, ok := ctx.Value(inlineRetryBudgetKey{}).(time.Duration); ok {
		return ctx
	}
	return WithInlineRetryBudget(ctx, maxWait)
}

// InlineRetryBudget returns the inline Retry-After budget configured on ctx (0 if unset).
func InlineRetryBudget(ctx context.Context) time.Duration {
	if ctx == nil {
		return 0
	}
	if d, ok := ctx.Value(inlineRetryBudgetKey{}).(time.Duration); ok && d > 0 {
		return d
	}
	return 0
}

// WaitRetryAfter checks whether a Retry-After header specifies a future cooldown
// and waits inline if it fits within ctx's InlineRetryBudget.
//
// Return values:
//   - waited=true, notBefore=0, err=nil: caller waited out the cooldown and may retry immediately.
//   - waited=false, notBefore>0, err=nil: cooldown exceeds inline budget (or inline waiting disabled); caller should abort and return TransferError{NotBefore: notBefore}.
//   - waited=false, notBefore=0, err=nil: Retry-After is absent, invalid, or not in the future.
//   - err!=nil: ctx was canceled or expired while waiting.
func WaitRetryAfter(ctx context.Context, retryAfter string, now time.Time) (waited bool, notBefore int64, err error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	deadline := RetryAfter(retryAfter, now)
	if deadline <= now.Unix() {
		return false, 0, nil
	}
	budget := InlineRetryBudget(ctx)
	wait := time.Unix(deadline, 0).Sub(now)
	if wait < 0 {
		wait = 0
	}
	if budget <= 0 || wait > budget {
		return false, deadline, nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, deadline, ctx.Err()
	case <-timer.C:
		return true, 0, nil
	}
}

// TransferError keeps retry decisions independent of translated error messages.
type TransferError struct {
	Kind      string
	Message   string
	NotBefore int64
	Cause     error
}

func (e *TransferError) Error() string { return e.Message }
func (e *TransferError) Unwrap() error { return e.Cause }

func Failure(err error) (kind string, retryable bool, notBefore int64) {
	var failure *TransferError
	if !errors.As(err, &failure) {
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			return "local", false, 0
		}
		return "unknown", false, 0
	}
	switch failure.Kind {
	case "network", "timeout", "server", "throttled", "quota":
		retryable = true
	}
	return failure.Kind, retryable, failure.NotBefore
}

func NetworkError(ctx context.Context, err error, message string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	kind := "network"
	var timeout interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		kind = "timeout"
	}
	return &TransferError{Kind: kind, Message: message, Cause: err}
}

func HTTPError(status int, retryAfter string, message string) error {
	kind := "protocol"
	switch {
	case status == 429:
		kind = "throttled"
	case status == 408 || status == 504:
		kind = "timeout"
	case status >= 500 && status <= 599:
		kind = "server"
	case status == 401 || status == 403:
		kind = "auth"
	case status == 404 || status == 410:
		kind = "missing"
	}
	return &TransferError{Kind: kind, Message: message, NotBefore: RetryAfter(retryAfter, time.Now())}
}

func RetryAfter(value string, now time.Time) int64 {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 && seconds <= int64((1<<63-1)/time.Second) {
		deadline := now.Add(time.Duration(seconds) * time.Second)
		// Persist whole seconds without shortening a server-specified cooldown.
		if seconds > 0 && deadline.Nanosecond() != 0 {
			return deadline.Unix() + 1
		}
		return deadline.Unix()
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Unix()
	}
	return 0
}

type DownloadOptions struct {
	Limiter        *BandwidthLimiter
	VerifyProgress func(done, total int64)
}

func DownloadLimiter(options []DownloadOptions) *BandwidthLimiter {
	if len(options) > 0 {
		return options[0].Limiter
	}
	return nil
}

func DownloadVerifyProgress(options []DownloadOptions) func(done, total int64) {
	if len(options) > 0 && options[0].VerifyProgress != nil {
		return options[0].VerifyProgress
	}
	return nil
}

// PayloadReader waits before reading the network. The inactivity timer runs only
// during the network read, never during an intentional bandwidth wait.
type PayloadReader struct {
	Context     context.Context
	Body        io.Reader
	Limiter     *BandwidthLimiter
	Cancel      context.CancelFunc
	IdleTimeout time.Duration
}

func (r *PayloadReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	p = p[:r.Limiter.readSize(len(p))]
	if err := r.Limiter.WaitN(r.Context, len(p)); err != nil {
		return 0, err
	}
	idle := r.IdleTimeout
	if idle == 0 {
		idle = 2 * time.Minute
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(idle, func() { timedOut.Store(true); r.Cancel() })
	n, err := r.Body.Read(p)
	timer.Stop()
	r.Limiter.refund(len(p) - n)
	if r.Context.Err() != nil {
		return n, r.Context.Err()
	}
	if timedOut.Load() {
		return n, &TransferError{Kind: "timeout", Message: "下载连接长时间未返回数据，请稍后继续", Cause: err}
	}
	if err != nil && err != io.EOF {
		return n, NetworkError(r.Context, err, "下载连接中断，请稍后继续")
	}
	return n, err
}

func CopyPayload(ctx context.Context, body io.Reader, destination io.Writer, size int64, limiter *BandwidthLimiter, cancel context.CancelFunc, progress func(int64)) error {
	r := &PayloadReader{Context: ctx, Body: body, Limiter: limiter, Cancel: cancel}
	buf := make([]byte, BandwidthBurst)
	remaining := size
	for remaining > 0 {
		n, readErr := r.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			written, err := destination.Write(buf[:n])
			if written > 0 {
				remaining -= int64(written)
				progress(int64(written))
			}
			if err != nil {
				return &TransferError{Kind: "local", Message: fmt.Sprintf("保存文件失败，请检查下载目录和磁盘空间：%v", err), Cause: err}
			}
			if written != n {
				return &TransferError{Kind: "local", Message: "写入文件不完整", Cause: io.ErrShortWrite}
			}
		}
		if readErr != nil {
			if readErr == io.EOF && remaining == 0 {
				return nil
			}
			if readErr != io.EOF {
				return readErr
			}
			return &TransferError{Kind: "network", Message: "下载数据不完整，请稍后继续", Cause: io.ErrUnexpectedEOF}
		}
		if n == 0 {
			return &TransferError{Kind: "network", Message: "下载连接未返回数据", Cause: io.ErrNoProgress}
		}
	}
	var extra [1]byte
	n, err := r.Read(extra[:])
	if n != 0 {
		return &TransferError{Kind: "protocol", Message: "下载响应长度与文件大小不匹配"}
	}
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return &TransferError{Kind: "network", Message: "下载连接未返回结束标记", Cause: io.ErrNoProgress}
}
