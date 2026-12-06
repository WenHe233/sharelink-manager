// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"bytes"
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
	userAgent = "sharelink-manager/1.2"
	maxJSON   = 32 << 20
)

type Client struct {
	HTTP     *http.Client
	Link     ShareLink
	Password string
	Token    string
}

func NewClient(cfg cloud.ClientConfig) (*Client, error) {
	link, err := parseLinkInternal(cfg.Link.URL, true)
	if err != nil {
		return nil, err
	}
	h, err := cfg.Pool().Client(cfg.ProxyURL, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &Client{
		HTTP:     h,
		Link:     link,
		Password: cfg.Password,
		Token:    cfg.APIKey,
	}, nil
}

func (c *Client) apiError(code int, msg string, retryAfter string) error {
	return c.apiErrorWithHost(code, msg, retryAfter, "")
}

func (c *Client) apiErrorWithHost(code int, msg, retryAfter, host string) error {
	lower := strings.ToLower(msg)
	hostPart := ""
	if host != "" {
		hostPart = "（节点 " + host + "）"
	}
	switch {
	case code == 401 || code == 403 || strings.Contains(lower, "password"):
		if c.Password == "" {
			return &cloud.TransferError{Kind: "auth", Message: "此 OpenList / AList 目录需要访问密码，请填写分享密码" + hostPart}
		}
		return &cloud.TransferError{Kind: "auth", Message: "OpenList / AList 目录密码不正确或无权访问" + hostPart}
	case code == 404 || strings.Contains(lower, "object not found") || strings.Contains(lower, "not found"):
		return &cloud.TransferError{Kind: "missing", Message: "OpenList / AList 目录或文件不存在" + hostPart}
	case code == 429:
		return cloud.HTTPErrorWithHost(429, retryAfter, host, "OpenList / AList 请求过于频繁，请稍后重试")
	case code >= 500:
		return cloud.HTTPErrorWithHost(code, retryAfter, host, fmt.Sprintf("OpenList / AList 服务暂时不可用（%d）", code))
	default:
		if msg != "" {
			return &cloud.TransferError{Kind: "protocol", Message: fmt.Sprintf("OpenList / AList 返回错误（%d）：%s%s", code, msg, hostPart)}
		}
		return &cloud.TransferError{Kind: "protocol", Message: fmt.Sprintf("OpenList / AList 返回错误（%d）%s", code, hostPart)}
	}
}

func (c *Client) postJSON(ctx context.Context, apiPath string, payload any, outData any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("无法构造 OpenList 请求数据")
	}
	endpoint := c.Link.Origin + apiPath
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

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return errors.New("OpenList 接口地址无效")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		if c.Token != "" {
			req.Header.Set("Authorization", c.Token)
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
			return cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(endpoint), "无法连接 OpenList / AList 服务器，请检查网络或代理")
		}
		host := cloud.URLHost(endpoint)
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
				return waitErr
			}
			if waited && attempt < 3 {
				attempt++
				skipBackoff = true
				continue
			}
			if notBefore > 0 || attempt >= 3 {
				return c.apiErrorWithHost(status, "", retryAfter, host)
			}
			attempt++
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
		resp.Body.Close()
		if readErr != nil {
			return cloud.NetworkErrorWithHost(ctx, readErr, host, "读取 OpenList / AList 响应中断")
		}
		if status < 200 || status >= 300 {
			return c.apiErrorWithHost(status, "", retryAfter, host)
		}
		if len(raw) > maxJSON {
			return errors.New("OpenList 单页响应超过大小限制")
		}
		var env struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return errors.New("无法解析 OpenList / AList 接口响应")
		}
		if env.Code != http.StatusOK {
			if env.Code == 429 && attempt < 3 {
				waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
				if waitErr != nil {
					return waitErr
				}
				if waited {
					attempt++
					skipBackoff = true
					continue
				}
				if notBefore > 0 {
					return c.apiErrorWithHost(env.Code, env.Message, retryAfter, host)
				}
			}
			return c.apiErrorWithHost(env.Code, env.Message, retryAfter, host)
		}
		if outData != nil && len(env.Data) > 0 && string(env.Data) != "null" {
			if err := json.Unmarshal(env.Data, outData); err != nil {
				return errors.New("无法解析 OpenList / AList 返回的数据结构")
			}
		}
		return nil
	}
	return errors.New("OpenList / AList 请求重试次数已用尽")
}
