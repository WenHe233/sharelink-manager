package cloud

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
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

var rawURLPattern = regexp.MustCompile(`(?:https?|socks5h?)://[^\s"'<>]+`)

// URLHost extracts a sanitized host (or host:port for non-default ports) from raw,
// stripping credentials, paths, and query tokens so secrets never appear in error messages.
func URLHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if host == "" {
		return ""
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		return net.JoinHostPort(host, port)
	}
	return host
}

func scrubURLsToHost(s string) string {
	return rawURLPattern.ReplaceAllStringFunc(s, func(match string) string {
		if h := URLHost(match); h != "" {
			return h
		}
		return "<url>"
	})
}

func shortenDiagnostic(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// DescribeNetworkError turns a raw Go transport/HTTP error into a concise,
// sanitized Chinese diagnostic string including the target hostname (never
// leaking tokens, query strings, or proxy passwords) and failure cause.
func DescribeNetworkError(err error, fallbackHost string) string {
	if err == nil {
		return ""
	}
	host := strings.TrimSpace(fallbackHost)
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.URL != "" {
		if h := URLHost(urlErr.URL); h != "" {
			host = h
		}
	}
	raw := err.Error()
	lower := strings.ToLower(raw)

	var reason string
	var dnsErr *net.DNSError
	var x509Unknown x509.UnknownAuthorityError
	var x509Host x509.HostnameError
	var x509Invalid x509.CertificateInvalidError
	var timeoutErr interface{ Timeout() bool }

	switch {
	case strings.Contains(lower, "proxyconnect") || strings.Contains(lower, "socks connect") || strings.Contains(lower, "proxy authentication"):
		sub := "无法建立代理隧道"
		switch {
		case strings.Contains(lower, "407") || strings.Contains(lower, "authentication") || strings.Contains(lower, "auth"):
			sub = "代理需要身份验证或账号密码错误"
		case strings.Contains(lower, "refused") || strings.Contains(lower, "actively refused"):
			sub = "代理端口拒绝连接"
		case strings.Contains(lower, "timeout") || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeoutErr) && timeoutErr.Timeout()):
			sub = "连接代理超时"
		case strings.Contains(lower, "eof") || strings.Contains(lower, "reset") || strings.Contains(lower, "forcibly closed"):
			sub = "代理连接被中断"
		}
		reason = "代理连接失败（" + sub + "）"
	case errors.As(err, &dnsErr):
		name := dnsErr.Name
		if name == "" {
			name = host
		}
		if dnsErr.IsTimeout {
			reason = "域名解析超时（DNS timeout）"
		} else if dnsErr.IsNotFound {
			reason = "域名解析失败（找不到主机 " + name + "）"
		} else {
			reason = "域名解析失败（DNS 错误）"
		}
		if host == "" {
			host = name
		}
	case errors.As(err, &x509Unknown) || errors.As(err, &x509Host) || errors.As(err, &x509Invalid):
		reason = "TLS 证书校验失败（可能被代理或中间人拦截）"
	case strings.Contains(lower, "tls:") || strings.Contains(lower, "handshake"):
		reason = "TLS 握手失败，可能为远端节点故障或当前出口线路异常"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeoutErr) && timeoutErr.Timeout()) || strings.Contains(lower, "client.timeout") || strings.Contains(lower, "i/o timeout"):
		reason = "连接或读取超时（timeout），可能为远端节点无响应或线路拥堵"
	case strings.Contains(lower, "connection refused") || strings.Contains(lower, "actively refused"):
		reason = "目标端口拒绝连接（connection refused）"
	case strings.Contains(lower, "connection reset") || strings.Contains(lower, "forcibly closed") || strings.Contains(lower, "broken pipe") || strings.Contains(lower, "wsarecv") || strings.Contains(lower, "wsasend"):
		reason = "连接被对端强制重置（connection reset），可能为远端节点异常或线路波动"
	case strings.Contains(lower, "http2:") || strings.Contains(lower, "stream error"):
		reason = "HTTP/2 传输流被远端中断"
	case strings.Contains(lower, "no route to host") || strings.Contains(lower, "network is unreachable") || strings.Contains(lower, "host is unreachable"):
		reason = "目标网络不可达（no route to host）"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(lower, "unexpected eof") || strings.HasSuffix(lower, ": eof"):
		reason = "对端在 TLS 握手或传输期间主动关闭连接（EOF），可能为远端存储节点临时故障或当前出口线路异常"
	default:
		cleaned := scrubURLsToHost(raw)
		reason = shortenDiagnostic(cleaned, 96)
	}

	if host != "" && !strings.Contains(reason, host) {
		return fmt.Sprintf("节点 %s：%s", host, reason)
	}
	return reason
}

func appendDiagnostic(message, detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" || strings.Contains(message, detail) {
		return message
	}
	return fmt.Sprintf("%s（%s）", message, detail)
}

// DescribeLocalError turns an OS/filesystem error into a concise Chinese diagnostic
// while preserving the key underlying reason.
func DescribeLocalError(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "not enough space") || strings.Contains(lower, "no space left") || strings.Contains(lower, "disk full"):
		return "目标磁盘剩余空间不足（" + shortenDiagnostic(raw, 80) + "）"
	case errors.Is(err, os.ErrPermission) || strings.Contains(lower, "access is denied") || strings.Contains(lower, "permission denied"):
		return "没有写入或修改目标目录/文件的权限（" + shortenDiagnostic(raw, 80) + "）"
	case strings.Contains(lower, "being used by another process") || strings.Contains(lower, "sharing violation") || strings.Contains(lower, "text file busy"):
		return "目标文件正被其他程序占用，请关闭占用程序后重试"
	case strings.Contains(lower, "filename or extension is too long") || strings.Contains(lower, "file name too long") || strings.Contains(lower, "path too long"):
		return "本地文件路径过长，建议改用更短的下载目录"
	case strings.Contains(lower, "volume label syntax is incorrect") || strings.Contains(lower, "invalid argument") || strings.Contains(lower, "illegal byte sequence"):
		return "本地文件名或路径包含系统不支持的字符（" + shortenDiagnostic(raw, 80) + "）"
	case errors.Is(err, os.ErrNotExist) || strings.Contains(lower, "cannot find the path") || strings.Contains(lower, "no such file or directory"):
		return "本地目录或临时文件不存在（可能已被移动或清理）"
	default:
		return shortenDiagnostic(raw, 120)
	}
}

// LocalError creates a non-retryable local TransferError with structured diagnostics.
func LocalError(err error, message string) error {
	return &TransferError{
		Kind:    "local",
		Message: appendDiagnostic(message, DescribeLocalError(err)),
		Cause:   err,
	}
}

// HeaderTimeoutError builds a retryable timeout TransferError when waiting for HTTP response headers times out.
func HeaderTimeoutError(host string, wait time.Duration) error {
	dur := wait.Round(time.Second)
	if wait < time.Second {
		dur = wait.Round(time.Millisecond)
	}
	detail := fmt.Sprintf("超过 %v 未收到响应头", dur)
	if h := strings.TrimSpace(host); h != "" {
		detail = fmt.Sprintf("节点 %s：%s", h, detail)
	}
	return &TransferError{
		Kind:    "timeout",
		Message: appendDiagnostic("等待下载服务器响应超时，请稍后继续", detail),
		Cause:   context.DeadlineExceeded,
	}
}

// ShortDigest truncates long hashes/ETags for readable integrity or change diagnostics.
func ShortDigest(v string) string {
	v = strings.TrimSpace(v)
	if len(v) <= 12 {
		return v
	}
	return v[:12] + "…"
}

func NetworkError(ctx context.Context, err error, message string) error {
	return NetworkErrorWithHost(ctx, err, "", message)
}

func NetworkErrorWithHost(ctx context.Context, err error, host, message string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	kind := "network"
	var timeout interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		kind = "timeout"
	}
	detail := DescribeNetworkError(err, host)
	return &TransferError{Kind: kind, Message: appendDiagnostic(message, detail), Cause: err}
}

func httpStatusHint(status int) string {
	switch status {
	case 400:
		return "请求参数无效或协议不兼容"
	case 401:
		return "未授权或需要登录"
	case 403:
		return "拒绝访问、权限不足或触发风控"
	case 404:
		return "资源不存在或已失效"
	case 405:
		return "远端不支持该请求方式"
	case 408:
		return "服务端等待请求超时"
	case 410:
		return "资源已被删除"
	case 413:
		return "请求或文件体积超出服务端限制"
	case 416:
		return "分块范围无效，可能远端文件已变化"
	case 429:
		return "请求过于频繁，触发限流"
	case 451:
		return "资源因地区或合规策略受限"
	case 500:
		return "远端服务器内部错误"
	case 502:
		return "远端网关错误（Bad Gateway）"
	case 503:
		return "远端服务暂时不可用或维护中"
	case 504:
		return "远端网关响应超时"
	case 509:
		return "带宽或传输配额超限"
	default:
		return ""
	}
}

func HTTPError(status int, retryAfter string, message string) error {
	return HTTPErrorWithHost(status, retryAfter, "", message)
}

func HTTPErrorWithHost(status int, retryAfter, host, message string) error {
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
	notBefore := RetryAfter(retryAfter, time.Now())
	var parts []string
	if h := strings.TrimSpace(host); h != "" && !strings.Contains(message, h) {
		parts = append(parts, "节点 "+h)
	}
	if hint := httpStatusHint(status); hint != "" && !strings.Contains(message, hint) {
		parts = append(parts, hint)
	}
	if notBefore > 0 {
		waitSec := max(int64(1), notBefore-time.Now().Unix())
		parts = append(parts, fmt.Sprintf("服务端建议等待 %d 秒", waitSec))
	}
	if len(parts) > 0 {
		message = appendDiagnostic(message, strings.Join(parts, "，"))
	}
	return &TransferError{Kind: kind, Message: message, NotBefore: notBefore}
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
	Host        string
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
		dur := idle.Round(time.Second)
		if idle < time.Second {
			dur = idle.Round(time.Millisecond)
		}
		detail := fmt.Sprintf("超过 %v 无数据到达", dur)
		if h := strings.TrimSpace(r.Host); h != "" {
			detail = fmt.Sprintf("节点 %s：%s", h, detail)
		}
		return n, &TransferError{Kind: "timeout", Message: appendDiagnostic("下载连接长时间未返回数据，请稍后继续", detail), Cause: err}
	}
	if err != nil && err != io.EOF {
		return n, NetworkErrorWithHost(r.Context, err, r.Host, "下载传输中断，请稍后继续")
	}
	return n, err
}

func CopyPayload(ctx context.Context, body io.Reader, destination io.Writer, size int64, limiter *BandwidthLimiter, cancel context.CancelFunc, progress func(int64)) error {
	return CopyPayloadForHost(ctx, "", body, destination, size, limiter, cancel, progress)
}

func CopyPayloadForHost(ctx context.Context, host string, body io.Reader, destination io.Writer, size int64, limiter *BandwidthLimiter, cancel context.CancelFunc, progress func(int64)) error {
	r := &PayloadReader{Context: ctx, Body: body, Limiter: limiter, Cancel: cancel, Host: host}
	buf := make([]byte, BandwidthBurst)
	remaining := size
	var received int64
	for remaining > 0 {
		n, readErr := r.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			written, err := destination.Write(buf[:n])
			if written > 0 {
				remaining -= int64(written)
				received += int64(written)
				progress(int64(written))
			}
			if err != nil {
				return LocalError(err, "保存文件失败，请检查下载目录和磁盘空间")
			}
			if written != n {
				return &TransferError{Kind: "local", Message: fmt.Sprintf("写入文件不完整（预期写入 %d 字节，实际 %d 字节）", n, written), Cause: io.ErrShortWrite}
			}
		}
		if readErr != nil {
			if readErr == io.EOF && remaining == 0 {
				return nil
			}
			if readErr != io.EOF {
				return readErr
			}
			detail := fmt.Sprintf("当前分块预期 %d 字节，实际收到 %d 字节，对端提前断开", size, received)
			if h := strings.TrimSpace(host); h != "" {
				detail = fmt.Sprintf("节点 %s：%s", h, detail)
			}
			return &TransferError{Kind: "network", Message: appendDiagnostic("下载数据不完整，请稍后继续", detail), Cause: io.ErrUnexpectedEOF}
		}
		if n == 0 {
			detail := "连接返回空数据"
			if h := strings.TrimSpace(host); h != "" {
				detail = fmt.Sprintf("节点 %s：%s", h, detail)
			}
			return &TransferError{Kind: "network", Message: appendDiagnostic("下载连接未返回数据", detail), Cause: io.ErrNoProgress}
		}
	}
	var extra [1]byte
	n, err := r.Read(extra[:])
	if n != 0 {
		detail := fmt.Sprintf("响应超出分块预期长度（%d 字节）", size)
		if h := strings.TrimSpace(host); h != "" {
			detail = fmt.Sprintf("节点 %s：%s", h, detail)
		}
		return &TransferError{Kind: "protocol", Message: appendDiagnostic("下载响应长度与文件大小不匹配，建议重新扫描来源", detail)}
	}
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return &TransferError{Kind: "network", Message: "下载连接未返回结束标记", Cause: io.ErrNoProgress}
}
