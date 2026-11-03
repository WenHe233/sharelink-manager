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

func ParseLink(raw string) (cloud.Link, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return cloud.Link{}, errors.New("请输入完整的 HTTPS 分享链接")
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".sharepoint.com") || !strings.HasPrefix(u.Path, "/:f:/") {
		return cloud.Link{}, errors.New("OneDrive 目前支持企业版／SharePoint 的公开文件夹分享链接")
	}
	u.Host = host
	u.Fragment = ""
	u.RawQuery = u.Query().Encode()
	sum := sha256.Sum256([]byte(u.String()))
	return cloud.Link{ID: fmt.Sprintf("od_%x", sum[:12]), URL: u.String(), Provider: cloud.OneDrive}, nil
}
