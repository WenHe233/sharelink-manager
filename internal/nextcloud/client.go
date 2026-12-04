// SPDX-License-Identifier: AGPL-3.0-only
package nextcloud

import (
	"context"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/webdav"
	"net/http"
	"os"
	"path"
)

var _ cloud.Provider = (*Client)(nil)
var _ cloud.SubtreeScanner = (*Client)(nil)

type Client struct {
	Link     ShareLink
	WebDAV   *webdav.Client
	password string
}

func NewClient(cfg cloud.ClientConfig) (*Client, error) {
	link, err := ParseShareLink(cfg.Link.URL)
	if err != nil {
		return nil, err
	}
	dav, err := webdav.NewClientWithAuth(link.WebDAVURL, link.Token, cfg.Password, cfg.ProxyURL, cfg.Pool())
	if err != nil {
		return nil, err
	}
	pass := cfg.Password
	dav.CustomAuthErr = func(status int) error {
		if status == http.StatusUnauthorized {
			if pass == "" {
				return &cloud.TransferError{Kind: "auth", Message: "此 Nextcloud / OwnCloud 分享需要密码，请填写分享密码"}
			}
			return &cloud.TransferError{Kind: "auth", Message: "Nextcloud / OwnCloud 分享密码不正确，请重新填写"}
		}
		return &cloud.TransferError{Kind: "auth", Message: "没有权限访问此 Nextcloud / OwnCloud 分享"}
	}
	return &Client{Link: link, WebDAV: dav, password: pass}, nil
}

func (c *Client) decorateFolder(folder cloud.Folder, isRoot bool) cloud.Folder {
	if isRoot {
		if c.Link.SubPath != "" {
			folder.Name = path.Base(c.Link.SubPath)
		} else {
			folder.Name = "Nextcloud 分享 " + c.Link.Token
		}
	}
	for i := range folder.Nodes {
		folder.Nodes[i].URL = NodeShareURL(c.Link.URL, folder.Nodes[i])
	}
	return folder
}

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	folder, err := c.WebDAV.Scan(ctx)
	if err != nil {
		return cloud.Folder{}, err
	}
	return c.decorateFolder(folder, true), nil
}

func (c *Client) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	folder, err := c.WebDAV.ScanSubtree(ctx, nodeID, relPath)
	if err != nil {
		return cloud.ScanResult{}, err
	}
	return c.decorateFolder(folder, relPath == ""), nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	return c.WebDAV.Download(ctx, n, root, partial, progress, options...)
}
