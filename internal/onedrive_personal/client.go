// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultBadgerEndpoint  = "https://api-badgerp.svc.ms/v1.0/token"
	defaultPersonalAPIBase = "https://my.microsoftpersonalcontent.com/_api/v2.0"
	defaultLegacyAPIBase   = "https://api.onedrive.com/v1.0"
	defaultBadgerAppID     = "5cbed6ac-a083-4e14-b191-b4ba07653de2"
	userAgent              = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	maxJSON                = 32 << 20
)

type Client struct {
	HTTP            *http.Client
	Link            cloud.Link
	BadgerEndpoint  string
	PersonalAPIBase string
	LegacyAPIBase   string
	BadgerAppID     string

	mu            sync.Mutex
	badgerToken   string
	badgerExpiry  time.Time
	resolved      bool
	resolvedURL   string
	cid           string
	resid         string
	authKey       string
	activeBackend string // "badger", "legacy", or "cid"
	activeToken   string
}

func NewClient(link cloud.Link, proxy string) (*Client, error) {
	return NewClientWithPool(link, proxy, cloud.DefaultHTTPPool)
}

func NewClientWithPool(link cloud.Link, proxy string, pool *cloud.HTTPClientPool) (*Client, error) {
	h, err := pool.Client(proxy, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &Client{
		HTTP:            h,
		Link:            link,
		BadgerEndpoint:  defaultBadgerEndpoint,
		PersonalAPIBase: defaultPersonalAPIBase,
		LegacyAPIBase:   defaultLegacyAPIBase,
		BadgerAppID:     defaultBadgerAppID,
	}, nil
}

func (c *Client) badgerEndpoint() string {
	if c.BadgerEndpoint != "" {
		return c.BadgerEndpoint
	}
	return defaultBadgerEndpoint
}

func (c *Client) personalAPIBase() string {
	if c.PersonalAPIBase != "" {
		return strings.TrimRight(c.PersonalAPIBase, "/")
	}
	return defaultPersonalAPIBase
}

func (c *Client) legacyAPIBase() string {
	if c.LegacyAPIBase != "" {
		return strings.TrimRight(c.LegacyAPIBase, "/")
	}
	return defaultLegacyAPIBase
}

func (c *Client) badgerAppID() string {
	if c.BadgerAppID != "" {
		return c.BadgerAppID
	}
	return defaultBadgerAppID
}

func (c *Client) resolveLink(ctx context.Context) (resolvedURL, cid, resid, authKey string, err error) {
	c.mu.Lock()
	if c.resolved {
		r, ci, re, ak := c.resolvedURL, c.cid, c.resid, c.authKey
		c.mu.Unlock()
		return r, ci, re, ak, nil
	}
	c.mu.Unlock()

	target := c.Link.URL
	u, parseErr := url.Parse(target)
	if parseErr != nil {
		return "", "", "", "", errors.New("OneDrive 个人版分享链接格式无效")
	}

	finalURL := target
	// Resolve 1drv.ms short links (or any test redirect endpoint).
	if isShortHost(strings.ToLower(u.Hostname())) || strings.HasPrefix(u.Path, "/f/") || strings.HasPrefix(u.Path, "/u/") {
		h := *c.HTTP
		h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("分享链接重定向次数过多")
			}
			if req.URL.Scheme != "https" || req.URL.User != nil {
				return errors.New("分享链接重定向到不安全的地址")
			}
			return nil
		}
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if reqErr == nil {
			req.Header.Set("User-Agent", userAgent)
			resp, doErr := h.Do(req)
			if doErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				if resp.Request != nil && resp.Request.URL != nil {
					finalURL = resp.Request.URL.String()
				}
			} else if ctx.Err() != nil {
				return "", "", "", "", ctx.Err()
			}
		}
	}

	cid, resid, authKey = extractConsumerParams(finalURL)
	c.mu.Lock()
	c.resolved = true
	c.resolvedURL = finalURL
	c.cid = cid
	c.resid = resid
	c.authKey = authKey
	c.mu.Unlock()
	return finalURL, cid, resid, authKey, nil
}

func extractConsumerParams(raw string) (cid, resid, authKey string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", ""
	}
	q := u.Query()
	cid = strings.TrimSpace(q.Get("cid"))
	resid = strings.TrimSpace(q.Get("resid"))
	if resid == "" {
		resid = strings.TrimSpace(q.Get("id"))
	}
	authKey = strings.TrimSpace(q.Get("authkey"))
	if cid == "" && strings.Contains(resid, "!") {
		cid = strings.SplitN(resid, "!", 2)[0]
	}
	return cid, resid, authKey
}

func (c *Client) getBadgerToken(ctx context.Context, forceRefresh bool) (string, error) {
	c.mu.Lock()
	if !forceRefresh && c.badgerToken != "" && time.Now().Before(c.badgerExpiry) {
		tok := c.badgerToken
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	payload, _ := json.Marshal(map[string]string{"appId": c.badgerAppID()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.badgerEndpoint(), bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("无法构造 OneDrive 个人版认证请求")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(c.badgerEndpoint()), "无法连接 OneDrive 个人版认证服务，请检查网络或代理")
	}
	defer resp.Body.Close()

	badgerHost := cloud.URLHost(c.badgerEndpoint())
	if resp.StatusCode != http.StatusOK {
		return "", statusToErrorWithHost(resp.StatusCode, resp.Header.Get("Retry-After"), badgerHost)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", cloud.NetworkErrorWithHost(ctx, err, badgerHost, "读取 OneDrive 个人版认证响应中断")
	}
	var out struct {
		Token         string `json:"token"`
		ExpiryTimeUTC string `json:"expiryTimeUtc"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Token == "" {
		return "", errors.New("OneDrive 个人版认证服务未返回有效令牌")
	}
	expiry := time.Now().Add(20 * time.Minute)
	if out.ExpiryTimeUTC != "" {
		if parsed, err := time.Parse(time.RFC3339, out.ExpiryTimeUTC); err == nil {
			if adj := parsed.Add(-2 * time.Minute); adj.After(time.Now()) {
				expiry = adj
			}
		}
	}
	c.mu.Lock()
	c.badgerToken = out.Token
	c.badgerExpiry = expiry
	c.mu.Unlock()
	return out.Token, nil
}

func statusToError(status int, retryAfter string) error {
	return statusToErrorWithHost(status, retryAfter, "")
}

func statusToErrorWithHost(status int, retryAfter, host string) error {
	switch status {
	case 401, 403:
		if host != "" {
			return &cloud.TransferError{Kind: "auth", Message: fmt.Sprintf("OneDrive 个人版分享需要登录权限或已取消公开访问（节点 %s，HTTP %d）", host, status)}
		}
		return &cloud.TransferError{Kind: "auth", Message: fmt.Sprintf("OneDrive 个人版分享需要登录权限或已取消公开访问（HTTP %d）", status)}
	case 404, 410:
		if host != "" {
			return &cloud.TransferError{Kind: "missing", Message: fmt.Sprintf("OneDrive 个人版分享链接已失效或文件已删除（节点 %s，HTTP %d）", host, status)}
		}
		return &cloud.TransferError{Kind: "missing", Message: fmt.Sprintf("OneDrive 个人版分享链接已失效或文件已删除（HTTP %d）", status)}
	case 429:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, "OneDrive 个人版请求过于频繁，请稍后重试")
	default:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, fmt.Sprintf("OneDrive 个人版返回 HTTP %d", status))
	}
}

func (c *Client) doJSON(ctx context.Context, targetURL string, useBadger bool, out any) error {
	refreshed := false
	skipBackoff := false
	for attempt := 0; attempt < 4; {
		if attempt > 0 && !skipBackoff {
			timer := time.NewTimer(time.Duration(1<<min(attempt, 4)) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		skipBackoff = false

		var token string
		if useBadger {
			var err error
			token, err = c.getBadgerToken(ctx, refreshed)
			if err != nil {
				return err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return errors.New("OneDrive 个人版接口地址无效")
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Prefer", "autoredeem")
		req.Header.Set("User-Agent", userAgent)
		if useBadger && token != "" {
			req.Header.Set("Authorization", "Badger "+token)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt < 3 {
				attempt++
				continue
			}
			return cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(targetURL), "无法连接 OneDrive 个人版接口，请检查网络或代理")
		}
		host := cloud.URLHost(targetURL)
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		if status == 401 && useBadger && !refreshed {
			resp.Body.Close()
			refreshed = true
			skipBackoff = true
			continue
		}
		if status == 429 || status == 502 || status == 503 || status == 504 {
			resp.Body.Close()
			waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
			if waitErr != nil {
				return waitErr
			}
			if waited && attempt < 3 {
				attempt++
				skipBackoff = true
				continue
			}
			if notBefore > 0 || attempt >= 3 {
				return statusToErrorWithHost(status, retryAfter, host)
			}
			attempt++
			continue
		}
		if status < 200 || status >= 300 {
			resp.Body.Close()
			return statusToErrorWithHost(status, retryAfter, host)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
		resp.Body.Close()
		if readErr != nil {
			return cloud.NetworkErrorWithHost(ctx, readErr, host, "读取 OneDrive 个人版目录数据中断")
		}
		if len(data) > maxJSON {
			return errors.New("单页目录响应超过大小限制")
		}
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("无法解析 OneDrive 个人版返回的目录数据")
		}
		return nil
	}
	return errors.New("OneDrive 个人版请求重试次数已用尽")
}
