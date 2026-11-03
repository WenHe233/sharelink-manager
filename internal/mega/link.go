package mega

import (
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var handlePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8}$`)

type Link struct {
	ID  string
	Key []byte
	URL string
}

func ParseLink(input string) (Link, error) {
	input = strings.TrimSpace(input)
	if strings.HasPrefix(input, "mega.nz/") || strings.HasPrefix(input, "mega.co.nz/") {
		input = "https://" + input
	}
	u, err := url.Parse(input)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Port() != "" {
		return Link{}, errors.New("请输入完整的 MEGA 公开文件夹链接")
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host != "mega.nz" && host != "mega.co.nz" {
		return Link{}, errors.New("链接域名必须是 mega.nz 或 mega.co.nz")
	}
	var id, key string
	if strings.HasPrefix(u.Fragment, "F!") {
		parts := strings.Split(u.Fragment, "!")
		if len(parts) >= 3 {
			id, key = parts[1], parts[2]
		}
	} else {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "folder" {
			id = parts[1]
			key = strings.SplitN(u.Fragment, "/", 2)[0]
		}
	}
	if !handlePattern.MatchString(id) {
		return Link{}, errors.New("只支持公开文件夹链接，例如 https://mega.nz/folder/…#…")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(key, "="))
	if err != nil || len(decoded) != 16 {
		return Link{}, errors.New("文件夹解密密钥缺失或不正确，请复制包含 # 后密钥的完整链接")
	}
	key = base64.RawURLEncoding.EncodeToString(decoded)
	return Link{ID: id, Key: decoded, URL: "https://mega.nz/folder/" + id + "#" + key}, nil
}

func NodeURL(sourceURL, nodeID string, directory bool) string {
	kind := "/file/"
	if directory {
		kind = "/folder/"
	}
	return sourceURL + kind + nodeID
}
