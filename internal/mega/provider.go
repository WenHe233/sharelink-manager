// SPDX-License-Identifier: AGPL-3.0-only
package mega

import (
	"context"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"os"
	"strings"
	"time"
)

type provider struct {
	client *Client
	link   Link
}

func (p *provider) Scan(ctx context.Context) (cloud.Folder, error) {
	return p.client.Scan(ctx, p.link)
}

func (p *provider) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	err := p.client.Download(ctx, p.link.ID, n, root, partial, Progress(progress), options...)
	return "MEGA MAC", err
}

// CanonicalKey returns a stable deduplication key for a MEGA public folder link.
func CanonicalKey(raw string) string {
	link, err := ParseLink(raw)
	if err != nil {
		return ""
	}
	return "mega:" + link.ID
}

// ValidateExternalURL reports whether raw is a safe MEGA public URL.
func ValidateExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return host == "mega.nz" || host == "mega.co.nz"
}

// NewProvider creates a cloud.Provider for MEGA using ClientConfig.
func NewProvider(cfg cloud.ClientConfig) (cloud.Provider, error) {
	var link Link
	var err error
	if strings.TrimSpace(cfg.Link.URL) != "" {
		link, err = ParseLink(cfg.Link.URL)
		if err != nil {
			return nil, err
		}
	} else {
		link = Link{ID: cfg.Link.ID}
	}
	client, err := NewClientWithPool(cfg.ProxyURL, cfg.Pool())
	if err != nil {
		return nil, err
	}
	return &provider{client: client, link: link}, nil
}

// Spec returns the cloud.ProviderSpec describing the MEGA provider.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                 cloud.ProviderMEGA,
		DisplayName:        "MEGA 公开文件夹",
		SupportsPassword:   false,
		SupportsSubtree:    false,
		AutoDetectPriority: 10,
		ScanTimeout:        10 * time.Minute,
		ParseLink: func(raw string) (cloud.ParsedLink, error) {
			link, err := ParseLink(raw)
			if err != nil {
				return cloud.ParsedLink{}, err
			}
			return cloud.ParsedLink{
				ID:           link.ID,
				URL:          link.URL,
				Provider:     cloud.ProviderMEGA,
				CanonicalKey: "mega:" + link.ID,
			}, nil
		},
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL: func(sourceURL string, node cloud.Node) string {
			if node.URL != "" {
				return node.URL
			}
			if sourceURL == "" || node.ID == "" {
				return sourceURL
			}
			return NodeURL(sourceURL, node.ID, node.Directory)
		},
		NewClient: NewProvider,
	}
}

func init() {
	cloud.Register(Spec())
}
