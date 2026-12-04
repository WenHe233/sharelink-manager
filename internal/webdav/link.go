// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"path"
	"strings"
)

func parseLinkInternal(raw string, allowHTTP bool) (cloud.ParsedLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return cloud.ParsedLink{}, errors.New("请输入有效的 WebDAV 目录地址")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return cloud.ParsedLink{}, errors.New("请输入完整的 WebDAV 地址，例如 webdavs://host/path")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "webdav", "dav":
		u.Scheme = "http"
	case "webdavs", "davs":
		u.Scheme = "https"
	case "http", "https":
		if !allowHTTP {
			return cloud.ParsedLink{}, errors.New("自动识别 WebDAV 请使用 webdav:// 或 webdavs:// 协议，或手动选择 WebDAV 网盘类型")
		}
		u.Scheme = scheme
	default:
		return cloud.ParsedLink{}, errors.New("WebDAV 地址必须以 webdav://、webdavs://、http:// 或 https:// 开头")
	}

	var passwordHint string
	if u.User != nil {
		user := u.User.Username()
		pass, hasPass := u.User.Password()
		if user != "" || hasPass {
			if user != "" {
				passwordHint = user + ":" + pass
			} else {
				passwordHint = pass
			}
		}
		// Never persist credentials in stored URLs.
		u.User = nil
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
	if u.Path == "" {
		u.Path = "/"
	} else {
		cleaned := path.Clean("/" + u.Path)
		u.Path = cleaned
	}
	u.RawPath = ""
	u.Fragment = ""
	u.RawQuery = u.Query().Encode()

	canonical := u.String()
	sum := sha256.Sum256([]byte(canonical))
	return cloud.ParsedLink{
		ID:           fmt.Sprintf("dav_%x", sum[:12]),
		URL:          canonical,
		Provider:     cloud.ProviderWebDAV,
		CanonicalKey: "webdav:" + canonical,
		Password:     passwordHint,
	}, nil
}

// ParseLink parses auto-detected webdav:// / webdavs:// / dav:// / davs:// links.
func ParseLink(raw string) (cloud.ParsedLink, error) {
	return parseLinkInternal(raw, false)
}

// ParseExplicitLink parses a WebDAV link when the user explicitly selected WebDAV,
// allowing plain http:// and https:// URLs in addition to webdav(s)://.
func ParseExplicitLink(raw string) (cloud.ParsedLink, error) {
	return parseLinkInternal(raw, true)
}

// CanonicalKey returns a normalized deduplication key for a WebDAV URL.
func CanonicalKey(raw string) string {
	parsed, err := ParseExplicitLink(raw)
	if err != nil {
		return ""
	}
	return parsed.CanonicalKey
}

// ValidateExternalURL reports whether raw is a safe HTTP/HTTPS WebDAV URL.
func ValidateExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}
