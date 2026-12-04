// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing OneDrive Personal.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                  cloud.ProviderOneDrivePersonal,
		DisplayName:         "OneDrive 个人版",
		SupportsPassword:    false,
		SupportsSubtree:     true,
		AutoDetectPriority:  30,
		ScanTimeout:         30 * time.Minute,
		ParseLink:           ParseLink,
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL: func(sourceURL string, node cloud.Node) string {
			if node.URL != "" {
				return node.URL
			}
			return sourceURL
		},
		NewClient: func(cfg cloud.ClientConfig) (cloud.Provider, error) {
			return NewClientWithPool(cfg.Link, cfg.ProxyURL, cfg.Pool())
		},
	}
}

func init() {
	cloud.Register(Spec())
}
