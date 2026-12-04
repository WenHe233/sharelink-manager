// SPDX-License-Identifier: AGPL-3.0-only
package nextcloud

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing Nextcloud / OwnCloud public shares.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                  cloud.ProviderNextcloud,
		DisplayName:         "Nextcloud / OwnCloud",
		SupportsPassword:    true,
		SupportsSubtree:     true,
		AutoDetectPriority:  50,
		ScanTimeout:         20 * time.Minute,
		ParseLink:           ParseLink,
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL:             NodeShareURL,
		NewClient: func(cfg cloud.ClientConfig) (cloud.Provider, error) {
			return NewClient(cfg)
		},
	}
}

func init() {
	cloud.Register(Spec())
}
