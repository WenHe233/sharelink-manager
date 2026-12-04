// SPDX-License-Identifier: AGPL-3.0-only
package onedrive

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"strings"
)

var volatileDisplayParams = map[string]bool{
	"csf":              true,
	"web":              true,
	"ga":               true,
	"referrer":         true,
	"referrerscenario": true,
	"ct":               true,
	"or":               true,
}

func isSharePointHost(host string) bool {
	if host == "" || strings.HasPrefix(host, ".") {
		return false
	}
	return (strings.HasSuffix(host, ".sharepoint.com") && len(host) > len(".sharepoint.com")) ||
		(strings.HasSuffix(host, ".sharepoint.cn") && len(host) > len(".sharepoint.cn"))
}

func isShareFolderPath(p string) bool {
	if strings.HasPrefix(p, "/:f:/") {
		return true
	}
	// Support team/personal site sharing links:
	// /sites/<site>/:f:/..., /teams/<team>/:f:/..., /personal/<user>/:f:/...
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) >= 4 {
		prefix := strings.ToLower(parts[0])
		if (prefix == "sites" || prefix == "teams" || prefix == "personal") &&
			parts[1] != "" && parts[1] != "." && parts[1] != ".." && parts[2] == ":f:" {
			return true
		}
	}
	return false
}

func ParseLink(raw string) (cloud.Link, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return cloud.Link{}, errors.New("请输入完整的 HTTPS 分享链接")
	}
	host := strings.ToLower(u.Hostname())
	if !isSharePointHost(host) || !isShareFolderPath(u.Path) {
		return cloud.Link{}, errors.New("OneDrive 目前支持企业版／SharePoint（含 .sharepoint.cn 及团队站点）的公开文件夹分享链接")
	}
	u.Host = host
	u.Fragment = ""
	u.RawQuery = u.Query().Encode()
	// CRITICAL: Preserve the exact ID hash formula and full query (including ?e=)
	// for full backwards compatibility with existing library.db rows.
	sum := sha256.Sum256([]byte(u.String()))
	return cloud.Link{ID: fmt.Sprintf("od_%x", sum[:12]), URL: u.String(), Provider: cloud.OneDrive}, nil
}

// CanonicalKey normalizes a SharePoint/OneDrive Business link for deduplication
// by stripping only volatile display/tracking query parameters while preserving
// access parameters such as ?e=.
func CanonicalKey(raw string) string {
	link, err := ParseLink(raw)
	if err != nil {
		return ""
	}
	u, err := url.Parse(link.URL)
	if err != nil {
		return ""
	}
	q := u.Query()
	for k := range q {
		if volatileDisplayParams[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// ValidateExternalURL reports whether raw is a safe SharePoint/OneDrive Business HTTPS URL.
func ValidateExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	return isSharePointHost(strings.ToLower(u.Hostname()))
}
