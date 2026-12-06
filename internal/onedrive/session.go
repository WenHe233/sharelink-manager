// SPDX-License-Identifier: AGPL-3.0-only
// Adapted from OpenListTeam/OpenList drivers/onedrive_sharelink at
// 31ae0f5bc93e2a6d80a808ebc718a4235dfd24e2. See UPSTREAM.md.
package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
const maxJSON = 32 << 20

type accessError struct {
	code    string
	message string
}

func (e *accessError) Error() string    { return e.message }
func access(code, message string) error { return &accessError{code, message} }

func (e *accessError) Unwrap() error {
	kind := "auth"
	if e.code == "missing" {
		kind = "missing"
	}
	return &cloud.TransferError{Kind: kind, Message: e.message}
}

type session struct {
	http                   *http.Client
	page, site, root, list string
	created                time.Time
}
type Client struct {
	HTTP     *http.Client
	Link     cloud.Link
	password string
	mu       sync.Mutex
	current  *session
}

func NewClient(link cloud.Link, password, proxy string) (*Client, error) {
	return NewClientWithPool(link, password, proxy, cloud.DefaultHTTPPool)
}

func NewClientWithPool(link cloud.Link, password, proxy string, pool *cloud.HTTPClientPool) (*Client, error) {
	h, err := pool.Client(proxy, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &Client{HTTP: h, Link: link, password: password}, nil
}

func sameOrigin(a, b string) bool {
	x, ex := url.Parse(a)
	y, ey := url.Parse(b)
	if ex != nil || ey != nil || x.Scheme != "https" || y.Scheme != "https" || y.User != nil {
		return false
	}
	xp, yp := x.Port(), y.Port()
	if xp == "" {
		xp = "443"
	}
	if yp == "" {
		yp = "443"
	}
	return strings.EqualFold(x.Hostname(), y.Hostname()) && xp == yp
}

func safeRemote(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func (c *Client) getSession(ctx context.Context) (*session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil && time.Since(c.current.created) < 20*time.Minute {
		return c.current, nil
	}
	s, err := c.connect(ctx)
	if err == nil {
		c.current = s
	}
	return s, err
}

func (c *Client) expire(s *session) {
	c.mu.Lock()
	if c.current == s {
		c.current = nil
	}
	c.mu.Unlock()
}

func (c *Client) connect(ctx context.Context) (*session, error) {
	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	h := *c.HTTP
	h.Jar = jar
	h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return access("redirect", "分享链接重定向次数过多")
		}
		if !sameOrigin(c.Link.URL, req.URL.String()) {
			return access("login", "此分享需要微软账号登录，当前版本不支持")
		}
		return nil
	}
	readPage := func(method, raw string, payload string) (string, []byte, error) {
		for attempt := 0; attempt < 3; attempt++ {
			var body io.Reader
			if method == http.MethodPost {
				body = strings.NewReader(payload)
			}
			req, err := http.NewRequestWithContext(ctx, method, raw, body)
			if err != nil {
				return "", nil, errors.New("分享链接格式无效")
			}
			req.Header.Set("User-Agent", userAgent)
			if method == http.MethodPost {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			resp, err := h.Do(req)
			if err != nil {
				var ae *accessError
				if errors.As(err, &ae) {
					return "", nil, ae
				}
				if ctx.Err() != nil {
					return "", nil, ctx.Err()
				}
				return "", nil, cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(raw), "无法连接分享页面，请检查网络或代理")
			}
			host := cloud.URLHost(raw)
			if resp.Request != nil && resp.Request.URL != nil {
				if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
					host = rh
				}
			}
			if resp.StatusCode == 429 || resp.StatusCode == 503 {
				retryAfter := resp.Header.Get("Retry-After")
				resp.Body.Close()
				waited, _, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
				if waitErr != nil {
					return "", nil, waitErr
				}
				if waited && attempt < 2 {
					continue
				}
				return "", nil, responseErrorWithHost(resp.StatusCode, retryAfter, host)
			}
			if resp.StatusCode != 200 {
				retryAfter := resp.Header.Get("Retry-After")
				resp.Body.Close()
				return "", nil, responseErrorWithHost(resp.StatusCode, retryAfter, host)
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			if err != nil {
				return "", nil, cloud.NetworkErrorWithHost(ctx, err, host, "分享页面读取中断")
			}
			return resp.Request.URL.String(), data, nil
		}
		return "", nil, errors.New("分享页面请求重试次数已用尽")
	}
	final, data, err := readPage(http.MethodGet, c.Link.URL, "")
	if err != nil {
		return nil, err
	}
	action, values, protected := passwordForm(data)
	if protected {
		if c.password == "" {
			return nil, access("password_required", "此分享需要密码，请填写分享密码")
		}
		base, _ := url.Parse(final)
		target, err := base.Parse(action)
		if err != nil || !sameOrigin(c.Link.URL, target.String()) {
			return nil, errors.New("分享密码表单无效")
		}
		values.Set("txtPassword", c.password)
		final, data, err = readPage(http.MethodPost, target.String(), values.Encode())
		if err != nil {
			return nil, err
		}
		if _, _, still := passwordForm(data); still {
			return nil, access("password_invalid", "分享密码不正确，请重新填写")
		}
	}
	u, err := url.Parse(final)
	if err != nil {
		return nil, errors.New("分享页面地址无效")
	}
	root := u.Query().Get("id")
	layout := strings.Index(u.Path, "/_layouts/")
	if root == "" || layout < 0 {
		return nil, access("unsupported", "分享页面未返回文件夹位置，链接可能已失效或需要登录")
	}
	s := &session{http: &h, page: final, site: u.Scheme + "://" + u.Host + u.Path[:layout], root: root, created: time.Now()}
	re := regexp.MustCompile(`(?:var\s+)?_spPageContextInfo\s*=\s*`)
	if loc := re.FindIndex(data); loc != nil {
		var info struct {
			ListURL string `json:"listUrl"`
		}
		if json.NewDecoder(bytes.NewReader(data[loc[1]:])).Decode(&info) == nil {
			s.list = info.ListURL
		}
	}
	if s.list == "" {
		pos := strings.Index(root, "/Documents")
		if pos < 0 {
			pos = strings.Index(root, "/Shared Documents")
			if pos >= 0 {
				s.list = root[:pos] + "/Shared Documents"
			}
		} else {
			s.list = root[:pos] + "/Documents"
		}
		if s.list == "" {
			return nil, errors.New("无法识别分享的文档库位置")
		}
	}
	if !strings.HasPrefix(root, strings.TrimRight(s.list, "/")+"/") && root != s.list {
		return nil, errors.New("分享目录不在返回的文档库内")
	}
	return s, nil
}

func passwordForm(data []byte) (string, url.Values, bool) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", nil, false
	}
	values := url.Values{}
	action := ""
	protected := false
	attr := func(n *html.Node, key string) string {
		for _, a := range n.Attr {
			if a.Key == key {
				return a.Val
			}
		}
		return ""
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "form" && attr(n, "id") == "inputForm" {
			action = attr(n, "action")
		}
		if n.Type == html.ElementNode && n.Data == "input" {
			name := attr(n, "name")
			if name == "" {
				name = attr(n, "id")
			}
			if name == "txtPassword" {
				protected = true
			}
			if name != "" && attr(n, "type") == "hidden" {
				values.Set(name, attr(n, "value"))
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return action, values, protected
}

func responseError(status int, retryAfter string) error {
	return responseErrorWithHost(status, retryAfter, "")
}

func responseErrorWithHost(status int, retryAfter, host string) error {
	switch status {
	case 401, 403:
		if host != "" {
			return access("expired", fmt.Sprintf("分享授权已失效或没有访问权限（节点 %s，HTTP %d）", host, status))
		}
		return access("expired", fmt.Sprintf("分享授权已失效或没有访问权限（HTTP %d）", status))
	case 404, 410:
		if host != "" {
			return access("missing", fmt.Sprintf("分享链接已失效或项目已删除（节点 %s，HTTP %d）", host, status))
		}
		return access("missing", fmt.Sprintf("分享链接已失效或项目已删除（HTTP %d）", status))
	case 429:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, "OneDrive 请求过于频繁，请稍后重试")
	default:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, fmt.Sprintf("OneDrive 返回 HTTP %d", status))
	}
}

func waitRetry(ctx context.Context, value string, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	waited, deadline, err := cloud.WaitRetryAfter(ctx, value, now)
	if err != nil {
		return err
	}
	if waited {
		return nil
	}
	if deadline > 0 {
		return &cloud.TransferError{Kind: "throttled", Message: "OneDrive 要求等待后重试", NotBefore: deadline}
	}
	if value == "0" {
		return nil
	}
	if date, err := http.ParseTime(value); err == nil && !date.After(now) {
		return nil
	}
	timer := time.NewTimer(time.Duration(1<<min(max(attempt, 0), 6)) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// requestJSON rebuilds a request after session expiry. No cookies or URLs are logged.
func (c *Client) requestJSON(ctx context.Context, build func(*session) (string, any), out any) error {
	refreshed := false
	for attempt := 0; attempt < 4; attempt++ {
		s, err := c.getSession(ctx)
		if err != nil {
			return err
		}
		raw, body := build(s)
		if !sameOrigin(c.Link.URL, raw) {
			return errors.New("分享返回了无效的元数据地址")
		}
		method := http.MethodGet
		var data []byte
		if body != nil {
			method = http.MethodPost
			data, err = json.Marshal(body)
			if err != nil {
				return errors.New("无法构造 OneDrive 请求数据")
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(data))
		if err != nil {
			return errors.New("元数据请求地址无效")
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Referer", s.page)
		req.Header.Set("Accept", "application/json;odata.metadata=minimal")
		if body != nil {
			req.Header.Set("Content-Type", "application/json;odata=verbose")
		}
		resp, err := s.http.Do(req)
		if err != nil {
			var ae *accessError
			if errors.As(err, &ae) {
				if !refreshed {
					c.expire(s)
					refreshed = true
					continue
				}
				return ae
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt < 3 {
				if err = waitRetry(ctx, "", attempt); err != nil {
					return err
				}
				continue
			}
			return cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(raw), "元数据请求中断，请检查网络或代理")
		}
		host := cloud.URLHost(raw)
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		if status == 401 || status == 403 || (status >= 200 && status < 300 && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")) {
			resp.Body.Close()
			if !refreshed {
				c.expire(s)
				refreshed = true
				continue
			}
			return access("expired", fmt.Sprintf("分享授权已失效或返回了登录页面（节点 %s，HTTP %d）", host, status))
		}
		if status == 429 || status == 503 || status == 502 || status == 504 {
			retry := resp.Header.Get("Retry-After")
			resp.Body.Close()
			if attempt < 3 {
				if err = waitRetry(ctx, retry, attempt); err != nil {
					return err
				}
				continue
			}
			return responseErrorWithHost(status, retry, host)
		}
		if status < 200 || status >= 300 {
			resp.Body.Close()
			return responseErrorWithHost(status, resp.Header.Get("Retry-After"), host)
		}
		rawJSON, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
		resp.Body.Close()
		if readErr != nil {
			return cloud.NetworkErrorWithHost(ctx, readErr, host, "目录数据传输中断")
		}
		if len(rawJSON) > maxJSON {
			return errors.New("单页目录响应超过大小限制")
		}
		if err = json.Unmarshal(rawJSON, out); err != nil {
			return errors.New("OneDrive 返回的目录数据无法解析")
		}
		return nil
	}
	return errors.New("OneDrive 请求重试次数已用尽")
}
