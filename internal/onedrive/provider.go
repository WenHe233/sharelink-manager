// SPDX-License-Identifier: AGPL-3.0-only
package onedrive

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing OneDrive Business / SharePoint.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                 cloud.ProviderOneDrive,
		Aliases:            []string{"onedrive"},
		DisplayName:        "OneDrive 企业版 / SharePoint",
		SupportsPassword:   true,
		SupportsSubtree:    true,
		AutoDetectPriority: 20,
		ScanTimeout:        30 * time.Minute,
		ParseLink: func(raw string) (cloud.ParsedLink, error) {
			link, err := ParseLink(raw)
			if err != nil {
				return cloud.ParsedLink{}, err
			}
			return cloud.ParsedLink{
				ID:           link.ID,
				URL:          link.URL,
				Provider:     link.Provider,
				CanonicalKey: CanonicalKey(link.URL),
			}, nil
		},
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL: func(sourceURL string, node cloud.Node) string {
			if node.URL != "" {
				return node.URL
			}
			return sourceURL
		},
		NewClient: func(cfg cloud.ClientConfig) (cloud.Provider, error) {
			return NewClientWithPool(cfg.Link, cfg.Password, cfg.ProxyURL, cfg.Pool())
		},
	}
}

func init() {
	cloud.Register(Spec())
}
