// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing OpenList / AList public shares.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                  cloud.ProviderOpenList,
		DisplayName:         "OpenList / AList",
		SupportsPassword:    true,
		SupportsAPIKey:      true,
		SupportsSubtree:     true,
		AutoDetectPriority:  60,
		ScanTimeout:         20 * time.Minute,
		ParseLink:           ParseLink,
		ParseExplicitLink:   ParseExplicitLink,
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL: func(sourceURL string, node cloud.Node) string {
			if node.URL != "" {
				return node.URL
			}
			return sourceURL
		},
		NewClient: func(cfg cloud.ClientConfig) (cloud.Provider, error) {
			return NewClient(cfg)
		},
	}
}

func init() {
	cloud.Register(Spec())
}
