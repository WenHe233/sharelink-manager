// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"time"
)

// Spec returns the cloud.ProviderSpec describing Google Drive public folders.
func Spec() cloud.ProviderSpec {
	return cloud.ProviderSpec{
		ID:                  cloud.ProviderGDrive,
		DisplayName:         "Google Drive 公开文件夹",
		SupportsPassword:    false,
		SupportsAPIKey:      true,
		SupportsSubtree:     true,
		AutoDetectPriority:  40,
		ScanTimeout:         20 * time.Minute,
		ParseLink:           ParseLink,
		CanonicalKey:        CanonicalKey,
		ValidateExternalURL: ValidateExternalURL,
		NodeURL:             NodeURL,
		NewClient: func(cfg cloud.ClientConfig) (cloud.Provider, error) {
			return NewClient(cfg)
		},
	}
}

func init() {
	cloud.Register(Spec())
}
