// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"regexp"
	"strings"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{10,128}$`)

type ShareLink struct {
	ID           string
	FolderID     string
	ResourceKey  string
	URL          string
	CanonicalKey string
}

// ParseShareLink parses public Google Drive folder links:
//   - https://drive.google.com/drive/folders/<id>
//   - https://drive.google.com/drive/u/<N>/folders/<id>
//   - https://drive.google.com/drive/mobile/folders/<id>
//   - https://drive.google.com/folderview?id=<id>
//   - https://drive.google.com/open?id=<id>
func ParseShareLink(raw string) (ShareLink, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "drive.google.com/") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return ShareLink{}, errors.New("请输入完整的 HTTPS Google Drive 公开文件夹链接")
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host != "drive.google.com" {
		return ShareLink{}, errors.New("链接域名必须是 drive.google.com")
	}

	var folderID string
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case len(segs) >= 3 && segs[0] == "drive" && segs[1] == "folders":
		folderID = segs[2]
	case len(segs) >= 5 && segs[0] == "drive" && segs[1] == "u" && segs[3] == "folders":
		folderID = segs[4]
	case len(segs) >= 4 && segs[0] == "drive" && segs[1] == "mobile" && segs[2] == "folders":
		folderID = segs[3]
	case len(segs) == 1 && (segs[0] == "open" || segs[0] == "folderview"):
		folderID = strings.TrimSpace(u.Query().Get("id"))
	}

	if !idPattern.MatchString(folderID) {
		return ShareLink{}, errors.New("仅支持 Google Drive 公开文件夹链接，例如 https://drive.google.com/drive/folders/…")
	}

	resourceKey := strings.TrimSpace(u.Query().Get("resourcekey"))
	canonicalURL := "https://drive.google.com/drive/folders/" + folderID
	if resourceKey != "" {
		q := url.Values{}
		q.Set("resourcekey", resourceKey)
		canonicalURL += "?" + q.Encode()
	}

	sourceID := "gd_" + folderID
	if len(folderID) > 48 {
		sum := sha256.Sum256([]byte(folderID))
		sourceID = fmt.Sprintf("gd_%x", sum[:16])
	}

	return ShareLink{
		ID:           sourceID,
		FolderID:     folderID,
		ResourceKey:  resourceKey,
		URL:          canonicalURL,
		CanonicalKey: "gdrive:" + folderID,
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
		Provider:     cloud.ProviderGDrive,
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
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return host == "drive.google.com" || host == "drive.usercontent.google.com"
}

func NodeURL(sourceURL string, node cloud.Node) string {
	if node.URL != "" {
		return node.URL
	}
	if node.ID == "" {
		return sourceURL
	}
	if node.Directory {
		return "https://drive.google.com/drive/folders/" + node.ID
	}
	return "https://drive.google.com/file/d/" + node.ID + "/view"
}
