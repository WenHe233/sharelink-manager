// SPDX-License-Identifier: AGPL-3.0-only
// Package providers imports and registers all built-in ShareLink Manager cloud
// providers with cloud.DefaultRegistry.
package providers

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/gdrive"
	"github.com/WenHe233/sharelink-manager/internal/mega"
	"github.com/WenHe233/sharelink-manager/internal/nextcloud"
	"github.com/WenHe233/sharelink-manager/internal/onedrive"
	"github.com/WenHe233/sharelink-manager/internal/onedrive_personal"
	"github.com/WenHe233/sharelink-manager/internal/openlist"
	"github.com/WenHe233/sharelink-manager/internal/webdav"
)

// All returns the full list of built-in ProviderSpecs.
func All() []cloud.ProviderSpec {
	return []cloud.ProviderSpec{
		mega.Spec(),
		onedrive.Spec(),
		onedrive_personal.Spec(),
		gdrive.Spec(),
		nextcloud.Spec(),
		openlist.Spec(),
		webdav.Spec(),
	}
}

// NewRegistry returns a standalone *cloud.Registry populated with all built-in providers.
func NewRegistry() *cloud.Registry {
	reg := cloud.NewRegistry()
	for _, spec := range All() {
		reg.Register(spec)
	}
	return reg
}

// RegisterAll registers all built-in providers into target (or cloud.DefaultRegistry if nil).
func RegisterAll(target *cloud.Registry) {
	if target == nil {
		target = cloud.DefaultRegistry
	}
	for _, spec := range All() {
		target.Register(spec)
	}
}
