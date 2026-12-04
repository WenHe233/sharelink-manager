// SPDX-License-Identifier: AGPL-3.0-only
package nextcloud

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)

type ShareLink struct {
	ID           string
	URL          string
	CanonicalKey string
	Origin       string
	BasePath     string
	Token        string
	SubPath      string
	WebDAVURL    string
}

func isReservedNonNextcloudHost(host string) bool {
	return host == "mega.nz" || host == "mega.co.nz" ||
		host == "1drv.ms" || host == "onedrive.live.com" ||
		host == "drive.google.com" ||
		strings.HasSuffix(host, ".sharepoint.com") ||
		strings.HasSuffix(host, ".sharepoint.cn")
}

// ParseShareLink parses a Nextcloud / OwnCloud public folder share link:
//   - https://<host>/s/<token>
//   - https://<host>/index.php/s/<token>
//   - https://<host>/<subpath>/s/<token>
//   - https://<host>/<subpath>/index.php/s/<token>
//   - optional ?path=/SubFolder query parameter
func ParseShareLink(raw string) (ShareLink, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ShareLink{}, errors.New("请输入有效的 Nextcloud / OwnCloud 公开分享链接")
	}
	host := strings.ToLower(u.Hostname())
	if isReservedNonNextcloudHost(host) {
		return ShareLink{}, errors.New("此链接不属于 Nextcloud / OwnCloud 公开分享")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if port := u.Port(); port != "" {
		if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
			u.Host = host
		} else {
			u.Host = host + ":" + port
		}
	} else {
		u.Host = host
	}

	cleanedPath := strings.TrimRight(path.Clean("/"+u.Path), "/")
	segs := strings.Split(strings.TrimPrefix(cleanedPath, "/"), "/")
	if len(segs) < 2 || segs[len(segs)-2] != "s" {
		return ShareLink{}, errors.New("Nextcloud / OwnCloud 分享链接必须包含 /s/<令牌> 或 /index.php/s/<令牌>")
	}
	token := segs[len(segs)-1]
	if !tokenPattern.MatchString(token) {
		return ShareLink{}, errors.New("Nextcloud / OwnCloud 分享令牌格式无效")
	}

	prefixSegs := segs[:len(segs)-2]
	if len(prefixSegs) > 0 && strings.EqualFold(prefixSegs[len(prefixSegs)-1], "index.php") {
		prefixSegs = prefixSegs[:len(prefixSegs)-1]
	}
	basePath := ""
	if len(prefixSegs) > 0 {
		basePath = "/" + strings.Join(prefixSegs, "/")
	}

	subPath := strings.Trim(u.Query().Get("path"), "/")
	if subPath == "." {
		subPath = ""
	}
	for _, seg := range strings.Split(subPath, "/") {
		if seg == ".." {
			return ShareLink{}, errors.New("Nextcloud 分享子路径无效")
		}
	}

	origin := u.Scheme + "://" + u.Host
	canonicalURL := origin + basePath + "/s/" + token
	if subPath != "" {
		q := url.Values{}
		q.Set("path", "/"+subPath)
		canonicalURL += "?" + q.Encode()
	}

	davPath := basePath + "/public.php/webdav"
	if subPath != "" {
		parts := strings.Split(subPath, "/")
		escaped := make([]string, 0, len(parts))
		for _, p := range parts {
			if p != "" {
				escaped = append(escaped, url.PathEscape(p))
			}
		}
		if len(escaped) > 0 {
			davPath += "/" + strings.Join(escaped, "/")
		}
	}

	sum := sha256.Sum256([]byte(canonicalURL))
	return ShareLink{
		ID:           fmt.Sprintf("nc_%x", sum[:12]),
		URL:          canonicalURL,
		CanonicalKey: "nextcloud:" + canonicalURL,
		Origin:       origin,
		BasePath:     basePath,
		Token:        token,
		SubPath:      subPath,
		WebDAVURL:    origin + davPath,
	}, nil
}

func ParseLink(raw string) (cloud.ParsedLink, error) {
	link, err := ParseShareLink(raw)
	if err != nil {
		return cloud.ParsedLink{}, err
	}
	return cloud.ParsedLink{
		ID:           link.ID,
		URL:          link.URL,
		Provider:     cloud.ProviderNextcloud,
		CanonicalKey: link.CanonicalKey,
	}, nil
}

func CanonicalKey(raw string) string {
	link, err := ParseShareLink(raw)
	if err != nil {
		return ""
	}
	return link.CanonicalKey
}

func ValidateExternalURL(raw string) bool {
	_, err := ParseShareLink(raw)
	return err == nil
}

// NodeShareURL builds a direct Nextcloud web UI link for a shared file or folder.
func NodeShareURL(sourceURL string, node cloud.Node) string {
	link, err := ParseShareLink(sourceURL)
	if err != nil {
		return sourceURL
	}
	rel := strings.Trim(node.Path, "/")
	if rel == "" {
		return link.URL
	}
	fullRel := rel
	if link.SubPath != "" {
		fullRel = link.SubPath + "/" + rel
	}
	q := url.Values{}
	if node.Directory {
		q.Set("path", "/"+fullRel)
	} else {
		dir := path.Dir(fullRel)
		if dir == "." || dir == "/" {
			q.Set("path", "/")
		} else {
			q.Set("path", "/"+dir)
		}
		q.Set("openfile", path.Base(fullRel))
	}
	return link.Origin + link.BasePath + "/s/" + link.Token + "?" + q.Encode()
}
