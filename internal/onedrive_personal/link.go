// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"strings"
)

var volatileParams = map[string]bool{
	"ga":               true,
	"web":              true,
	"csf":              true,
	"migratedtospo":    true,
	"ithint":           true,
	"wdo":              true,
	"referrer":         true,
	"referrerscenario": true,
	"ct":               true,
	"or":               true,
}

func isShortHost(host string) bool {
	return host == "1drv.ms" || host == "www.1drv.ms"
}

func isLiveHost(host string) bool {
	return host == "onedrive.live.com" || host == "www.onedrive.live.com"
}

// EncodeShareToken converts a OneDrive personal share URL into Microsoft's
// u!<unpadded-base64url> sharing token format.
func EncodeShareToken(rawURL string) string {
	return "u!" + base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(rawURL)))
}

// ParseLink parses and normalizes a OneDrive Personal public folder link
// (1drv.ms/f/..., 1drv.ms/u/..., or onedrive.live.com/...).
func ParseLink(raw string) (cloud.ParsedLink, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return cloud.ParsedLink{}, errors.New("请输入完整的 HTTPS OneDrive 个人版分享链接")
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case isShortHost(host):
		host = "1drv.ms"
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 2 || (parts[0] != "f" && parts[0] != "u") || parts[1] == "" {
			return cloud.ParsedLink{}, errors.New("OneDrive 个人版短链仅支持 1drv.ms/f/ 或 1drv.ms/u/ 公开分享链接")
		}
	case isLiveHost(host):
		host = "onedrive.live.com"
		q := u.Query()
		hasParam := q.Get("id") != "" || q.Get("resid") != "" || q.Get("cid") != "" || q.Get("redeem") != "" || q.Get("authkey") != ""
		if !hasParam {
			return cloud.ParsedLink{}, errors.New("OneDrive 个人版链接缺少分享参数（id / resid / cid / redeem）")
		}
	default:
		return cloud.ParsedLink{}, errors.New("请输入 1drv.ms 或 onedrive.live.com 个人版分享链接")
	}
	u.Host = host
	u.Fragment = ""
	u.RawQuery = u.Query().Encode()
	canonical := canonicalFromURL(u)
	sum := sha256.Sum256([]byte(u.String()))
	return cloud.ParsedLink{
		ID:           fmt.Sprintf("odp_%x", sum[:12]),
		URL:          u.String(),
		Provider:     cloud.ProviderOneDrivePersonal,
		CanonicalKey: canonical,
	}, nil
}

func canonicalFromURL(u *url.URL) string {
	cp := *u
	q := cp.Query()
	for k := range q {
		if volatileParams[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	cp.RawQuery = q.Encode()
	return cp.String()
}

// CanonicalKey returns a deduplication key stripping volatile display query parameters.
func CanonicalKey(raw string) string {
	parsed, err := ParseLink(raw)
	if err != nil {
		return ""
	}
	return parsed.CanonicalKey
}

// ValidateExternalURL reports whether raw is a safe OneDrive Personal URL.
func ValidateExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return isShortHost(host) || isLiveHost(host) ||
		strings.HasSuffix(host, ".onedrive.live.com") ||
		host == "my.microsoftpersonalcontent.com"
}
