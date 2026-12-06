// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const userAgent = "sharelink-manager/1.2"

type Client struct {
	HTTP          *http.Client
	BaseURL       string
	Username      string
	Password      string
	CustomAuthErr func(status int) error
}

func NewClient(cfg cloud.ClientConfig) (*Client, error) {
	return NewClientWithAuth(cfg.Link.URL, cfg.Username, cfg.Password, cfg.ProxyURL, cfg.Pool())
}

// NewClientWithAuth builds a WebDAV client backed by the shared HTTPClientPool.
// If username is empty and password has the form "user:pass", Basic Auth splits it automatically.
func NewClientWithAuth(baseURL, username, password, proxy string, pool *cloud.HTTPClientPool) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("WebDAV 服务地址无效")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	h, err := pool.Client(proxy, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &Client{
		HTTP:     h,
		BaseURL:  u.String(),
		Username: username,
		Password: password,
	}, nil
}

func (c *Client) applyAuth(req *http.Request) {
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
		return
	}
	if c.Password != "" {
		if idx := strings.IndexByte(c.Password, ':'); idx >= 0 {
			req.SetBasicAuth(c.Password[:idx], c.Password[idx+1:])
		} else {
			req.SetBasicAuth("", c.Password)
		}
	}
}

func (c *Client) authError(status int) error {
	if c.CustomAuthErr != nil {
		if err := c.CustomAuthErr(status); err != nil {
			return err
		}
	}
	if status == http.StatusUnauthorized {
		if c.Username == "" && c.Password == "" {
			return &cloud.TransferError{Kind: "auth", Message: "此 WebDAV 目录需要身份验证，请填写账号密码（格式：用户名:密码）或分享密码"}
		}
		return &cloud.TransferError{Kind: "auth", Message: "WebDAV 账号或密码不正确，请重新填写"}
	}
	return &cloud.TransferError{Kind: "auth", Message: "没有权限访问此 WebDAV 目录或文件"}
}

func (c *Client) statusError(status int, retryAfter string) error {
	return c.statusErrorWithHost(status, retryAfter, "")
}

func (c *Client) statusErrorWithHost(status int, retryAfter, host string) error {
	hostPart := ""
	if host != "" {
		hostPart = "（节点 " + host + "）"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return c.authError(status)
	case http.StatusNotFound, http.StatusGone:
		return &cloud.TransferError{Kind: "missing", Message: "WebDAV 目录或文件不存在" + hostPart}
	case http.StatusPreconditionFailed:
		return &cloud.TransferError{Kind: "changed", Message: "远端文件内容已变化，请更新索引后重新加入下载" + hostPart}
	case http.StatusTooManyRequests:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, "WebDAV 请求过于频繁，请稍后重试")
	default:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, fmt.Sprintf("WebDAV 服务器返回 HTTP %d", status))
	}
}

// buildURL joins a slash-separated unescaped relPath onto BaseURL with proper
// segment-level percent-encoding so spaces, '#', '%' and Unicode work reliably.
func (c *Client) buildURL(relPath string, trailingSlash bool) (string, error) {
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		return "", errors.New("WebDAV 基础地址无效")
	}
	basePath := strings.TrimRight(base.EscapedPath(), "/")
	rel := strings.Trim(relPath, "/")
	if rel != "" {
		segs := strings.Split(rel, "/")
		escaped := make([]string, 0, len(segs))
		for _, seg := range segs {
			if seg == "" || seg == "." || seg == ".." {
				return "", errors.New("WebDAV 路径包含非法目录段")
			}
			escaped = append(escaped, url.PathEscape(seg))
		}
		basePath += "/" + strings.Join(escaped, "/")
	}
	if basePath == "" {
		basePath = "/"
	}
	if trailingSlash && !strings.HasSuffix(basePath, "/") {
		basePath += "/"
	}
	cp := *base
	cp.Path = ""
	cp.RawPath = ""
	cp.RawQuery = base.RawQuery
	cp.Fragment = ""
	// Construct directly with escaped path to avoid double-encoding.
	origin := cp.Scheme + "://" + cp.Host
	out := origin + basePath
	if cp.RawQuery != "" {
		out += "?" + cp.RawQuery
	}
	return out, nil
}

func (c *Client) doPropfind(ctx context.Context, targetURL string, body []byte) ([]byte, error) {
	skipBackoff := false
	for attempt := 0; attempt < 4; {
		if attempt > 0 && !skipBackoff {
			timer := time.NewTimer(time.Duration(1<<min(attempt, 4)) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		skipBackoff = false

		req, err := http.NewRequestWithContext(ctx, "PROPFIND", targetURL, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("WebDAV 请求地址无效")
		}
		req.Header.Set("Depth", "1")
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
		req.Header.Set("Accept", "application/xml, text/xml")
		req.Header.Set("User-Agent", userAgent)
		c.applyAuth(req)

		resp, err := c.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt < 3 {
				attempt++
				continue
			}
			return nil, cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(targetURL), "无法连接 WebDAV 服务器，请检查网络、代理或地址")
		}
		host := cloud.URLHost(targetURL)
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		if status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
			resp.Body.Close()
			waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
			if waitErr != nil {
				return nil, waitErr
			}
			if waited && attempt < 3 {
				attempt++
				skipBackoff = true
				continue
			}
			if notBefore > 0 || attempt >= 3 {
				return nil, c.statusErrorWithHost(status, retryAfter, host)
			}
			attempt++
			continue
		}
		if status != http.StatusMultiStatus && (status < 200 || status >= 300) {
			resp.Body.Close()
			return nil, c.statusErrorWithHost(status, retryAfter, host)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
		resp.Body.Close()
		if readErr != nil {
			return nil, cloud.NetworkErrorWithHost(ctx, readErr, host, "读取 WebDAV 目录响应中断")
		}
		if len(data) > 32<<20 {
			return nil, errors.New("WebDAV 目录响应超过大小限制")
		}
		return data, nil
	}
	return nil, errors.New("WebDAV 请求重试次数已用尽")
}
