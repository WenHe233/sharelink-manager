// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"path"
	"strings"
)

type ShareLink struct {
	ID           string
	URL          string
	CanonicalKey string
	Origin       string
	RootPath     string
}

func parseLinkInternal(raw string, allowHTTP bool) (ShareLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ShareLink{}, errors.New("请输入有效的 OpenList / AList 分享目录地址")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return ShareLink{}, errors.New("请输入完整的 OpenList / AList 地址，例如 openlists://host/path")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "openlist":
		u.Scheme = "http"
	case "openlists":
		u.Scheme = "https"
	case "http", "https":
		if !allowHTTP {
			return ShareLink{}, errors.New("自动识别 OpenList 请使用 openlist:// 或 openlists:// 协议，或手动选择 OpenList 网盘类型")
		}
		u.Scheme = scheme
	default:
		return ShareLink{}, errors.New("OpenList 地址必须以 openlist://、openlists://、http:// 或 https:// 开头")
	}

	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" {
		if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
			u.Host = host
		} else {
			u.Host = host + ":" + port
		}
	} else {
		u.Host = host
	}

	decodedPath := u.Path
	if decodedPath == "" {
		decodedPath = "/"
	}
	cleanPath := path.Clean("/" + decodedPath)
	if cleanPath != "/" {
		cleanPath = strings.TrimRight(cleanPath, "/")
	}

	origin := u.Scheme + "://" + u.Host
	escapedPath := escapePathSegments(cleanPath)
	canonical := origin + escapedPath
	sum := sha256.Sum256([]byte(canonical))
	return ShareLink{
		ID:           fmt.Sprintf("ol_%x", sum[:12]),
		URL:          canonical,
		CanonicalKey: "openlist:" + canonical,
		Origin:       origin,
		RootPath:     cleanPath,
	}, nil
}

func escapePathSegments(p string) string {
	clean := strings.Trim(p, "/")
	if clean == "" {
		return "/"
	}
	parts := strings.Split(clean, "/")
	escaped := make([]string, 0, len(parts))
	for _, seg := range parts {
		escaped = append(escaped, url.PathEscape(seg))
	}
	return "/" + strings.Join(escaped, "/")
}

// ParseLink auto-detects openlist:// and openlists:// links.
func ParseLink(raw string) (cloud.ParsedLink, error) {
	link, err := parseLinkInternal(raw, false)
	if err != nil {
		return cloud.ParsedLink{}, err
	}
	return cloud.ParsedLink{
		ID:           link.ID,
		URL:          link.URL,
		Provider:     cloud.ProviderOpenList,
		CanonicalKey: link.CanonicalKey,
	}, nil
}

// ParseExplicitLink accepts openlist(s):// as well as plain http(s):// when
// the user explicitly selects the OpenList provider.
func ParseExplicitLink(raw string) (cloud.ParsedLink, error) {
	link, err := parseLinkInternal(raw, true)
	if err != nil {
		return cloud.ParsedLink{}, err
	}
	return cloud.ParsedLink{
		ID:           link.ID,
		URL:          link.URL,
		Provider:     cloud.ProviderOpenList,
		CanonicalKey: link.CanonicalKey,
	}, nil
}

func CanonicalKey(raw string) string {
	link, err := parseLinkInternal(raw, true)
	if err != nil {
		return ""
	}
	return link.CanonicalKey
}

func ValidateExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}
