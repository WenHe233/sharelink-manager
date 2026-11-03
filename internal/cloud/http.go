// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"errors"
	"net/http"
	"net/url"
	"time"
)

func NewHTTP(proxy string) (*http.Client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 45 * time.Second
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return nil, errors.New("代理地址必须以 http://、https:// 或 socks5:// 开头")
		}
		t.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: t, Timeout: 2 * time.Minute}, nil
}
