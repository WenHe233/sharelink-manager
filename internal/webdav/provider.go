// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing the standard WebDAV provider.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                  cloud.ProviderWebDAV,
		DisplayName:         "WebDAV 公开目录",
		SupportsPassword:    true,
		SupportsSubtree:     true,
		AutoDetectPriority:  70,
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
