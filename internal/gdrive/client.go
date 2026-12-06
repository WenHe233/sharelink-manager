// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultAPIBase      = "https://www.googleapis.com"
	defaultWebBase      = "https://drive.google.com"
	defaultDownloadBase = "https://drive.usercontent.google.com"
	folderMimeType      = "application/vnd.google-apps.folder"
	userAgent           = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	maxResponseBytes    = 32 << 20
)

type Client struct {
	HTTP         *http.Client
	Link         ShareLink
	APIKey       string
	APIBase      string
	WebBase      string
	DownloadBase string
}

func NewClient(cfg cloud.ClientConfig) (*Client, error) {
	link, err := ParseShareLink(cfg.Link.URL)
	if err != nil {
		return nil, err
	}
	h, err := cfg.Pool().Client(cfg.ProxyURL, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &Client{
		HTTP:         h,
		Link:         link,
		APIKey:       strings.TrimSpace(cfg.APIKey),
		APIBase:      defaultAPIBase,
		WebBase:      defaultWebBase,
		DownloadBase: defaultDownloadBase,
	}, nil
}

func (c *Client) apiBase() string {
	if c.APIBase != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return defaultAPIBase
}

func (c *Client) webBase() string {
	if c.WebBase != "" {
		return strings.TrimRight(c.WebBase, "/")
	}
	return defaultWebBase
}

func (c *Client) downloadBase() string {
	if c.DownloadBase != "" {
		return strings.TrimRight(c.DownloadBase, "/")
	}
	return defaultDownloadBase
}

func (c *Client) resourceKeyHeader(folderID string) string {
	if c.Link.ResourceKey == "" {
		return ""
	}
	if folderID == "" {
		folderID = c.Link.FolderID
	}
	return folderID + "/" + c.Link.ResourceKey
}

func parseGoogleAPIError(status int, retryAfter string, body []byte) error {
	return parseGoogleAPIErrorWithHost(status, retryAfter, "", body)
}

func parseGoogleAPIErrorWithHost(status int, retryAfter, host string, body []byte) error {
	notBefore := cloud.RetryAfter(retryAfter, time.Now())
	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Errors  []struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"errors"`
		} `json:"error"`
	}
	reason := ""
	if json.Unmarshal(body, &payload) == nil && len(payload.Error.Errors) > 0 {
		reason = payload.Error.Errors[0].Reason
	}
	formatDetail := func(extra ...string) string {
		var parts []string
		if host != "" {
			parts = append(parts, "节点 "+host)
		}
		if status > 0 {
			parts = append(parts, fmt.Sprintf("HTTP %d", status))
		}
		for _, item := range extra {
			if item != "" {
				parts = append(parts, item)
			}
		}
		if len(parts) == 0 {
			return ""
		}
		return "（" + strings.Join(parts, "，") + "）"
	}
	lowerBody := strings.ToLower(string(body))
	switch reason {
	case "downloadQuotaExceeded", "quotaExceeded", "dailyLimitExceeded", "storageQuotaExceeded":
		return &cloud.TransferError{Kind: "quota", Message: "Google Drive 配额已用尽，请稍后重试" + formatDetail(reason), NotBefore: notBefore}
	case "rateLimitExceeded", "userRateLimitExceeded", "sharingRateLimitExceeded":
		return &cloud.TransferError{Kind: "throttled", Message: "Google Drive 请求过于频繁，请稍后重试" + formatDetail(reason), NotBefore: notBefore}
	case "keyInvalid", "accessNotConfigured":
		return &cloud.TransferError{Kind: "auth", Message: "Google Drive API Key 无效或未启用 Drive API" + formatDetail(reason)}
	}

	switch {
	case status == http.StatusTooManyRequests:
		return &cloud.TransferError{Kind: "throttled", Message: "Google Drive 请求过于频繁，请稍后重试" + formatDetail(reason), NotBefore: notBefore}
	case status == http.StatusForbidden:
		if strings.Contains(lowerBody, "quota") || strings.Contains(lowerBody, "too many users") {
			return &cloud.TransferError{Kind: "quota", Message: "Google Drive 配额已用尽，请稍后重试" + formatDetail(reason), NotBefore: notBefore}
		}
		if strings.Contains(lowerBody, "rate limit") || strings.Contains(lowerBody, "ratelimit") {
			return &cloud.TransferError{Kind: "throttled", Message: "Google Drive 请求过于频繁，请稍后重试" + formatDetail(reason), NotBefore: notBefore}
		}
		return &cloud.TransferError{Kind: "auth", Message: "无法访问此 Google Drive 公开文件夹，请确认分享权限为“知道链接的任何人可查看”" + formatDetail(reason)}
	case status == http.StatusUnauthorized:
		return &cloud.TransferError{Kind: "auth", Message: "Google Drive 需要登录权限或有效的 API Key" + formatDetail(reason)}
	case status == http.StatusNotFound || status == http.StatusGone:
		return &cloud.TransferError{Kind: "missing", Message: "Google Drive 分享链接已失效或文件已删除" + formatDetail(reason)}
	case status >= 500:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, fmt.Sprintf("Google Drive 服务暂时不可用（HTTP %d）", status))
	default:
		return cloud.HTTPErrorWithHost(status, retryAfter, host, fmt.Sprintf("Google Drive 返回 HTTP %d", status))
	}
}

func (c *Client) doGet(ctx context.Context, targetURL string, headers map[string]string) (finalURL, contentType string, body []byte, err error) {
	skipBackoff := false
	for attempt := 0; attempt < 4; {
		if attempt > 0 && !skipBackoff {
			timer := time.NewTimer(time.Duration(1<<min(attempt, 4)) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", "", nil, ctx.Err()
			case <-timer.C:
			}
		}
		skipBackoff = false

		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if reqErr != nil {
			return "", "", nil, errors.New("Google Drive 请求地址无效")
		}
		req.Header.Set("User-Agent", userAgent)
		for k, v := range headers {
			if v != "" {
				req.Header.Set(k, v)
			}
		}

		resp, doErr := c.HTTP.Do(req)
		if doErr != nil {
			if ctx.Err() != nil {
				return "", "", nil, ctx.Err()
			}
			if attempt < 3 {
				attempt++
				continue
			}
			return "", "", nil, cloud.NetworkErrorWithHost(ctx, doErr, cloud.URLHost(targetURL), "无法连接 Google Drive，请检查网络或在设置中配置代理")
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		ct := resp.Header.Get("Content-Type")
		final := targetURL
		if resp.Request != nil && resp.Request.URL != nil {
			final = resp.Request.URL.String()
		}
		host := cloud.URLHost(final)
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return "", "", nil, cloud.NetworkErrorWithHost(ctx, readErr, host, "读取 Google Drive 响应中断")
		}
		if status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
			waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
			if waitErr != nil {
				return "", "", nil, waitErr
			}
			if waited && attempt < 3 {
				attempt++
				skipBackoff = true
				continue
			}
			if notBefore > 0 || attempt >= 3 {
				return "", "", nil, parseGoogleAPIErrorWithHost(status, retryAfter, host, raw)
			}
			attempt++
			continue
		}
		if status < 200 || status >= 300 {
			apiErr := parseGoogleAPIErrorWithHost(status, retryAfter, host, raw)
			// Retry transient Google 403 rateLimitExceeded if within budget.
			if kind, _, _ := cloud.Failure(apiErr); kind == "throttled" && attempt < 3 {
				waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
				if waitErr != nil {
					return "", "", nil, waitErr
				}
				if waited {
					attempt++
					skipBackoff = true
					continue
				}
				if notBefore == 0 {
					attempt++
					continue
				}
			}
			return "", "", nil, apiErr
		}
		if len(raw) > maxResponseBytes {
			return "", "", nil, errors.New("Google Drive 响应超过大小限制")
		}
		return final, ct, raw, nil
	}
	return "", "", nil, errors.New("Google Drive 请求重试次数已用尽")
}
