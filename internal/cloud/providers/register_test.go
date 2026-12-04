// SPDX-License-Identifier: AGPL-3.0-only
package providers

import (
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"testing"
)

func TestAllSevenProvidersRegisteredAndAutoDetect(t *testing.T) {
	specs := cloud.Providers()
	if len(specs) != 7 {
		t.Fatalf("expected 7 registered providers, got %d", len(specs))
	}

	autoCases := []struct {
		raw      string
		provider string
	}{
		{"https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", cloud.ProviderMEGA},
		{"https://contoso-my.sharepoint.com/:f:/g/personal/a/share?e=xyz", cloud.ProviderOneDrive},
		{"https://contoso.sharepoint.cn/sites/team/:f:/s/team/share?e=123", cloud.ProviderOneDrive},
		{"https://1drv.ms/f/s!AnExampleToken?e=abc", cloud.ProviderOneDrivePersonal},
		{"https://onedrive.live.com/?cid=1234567890abcdef&id=1234567890abcdef%21100&authkey=%21xyz", cloud.ProviderOneDrivePersonal},
		{"https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUvWx", cloud.ProviderGDrive},
		{"https://cloud.example.com/s/AbCdEf123456", cloud.ProviderNextcloud},
		{"https://cloud.example.com/index.php/s/AbCdEf123456", cloud.ProviderNextcloud},
		{"openlists://alist.example.com/Public/Media", cloud.ProviderOpenList},
		{"webdavs://dav.example.com/Public/Docs", cloud.ProviderWebDAV},
	}

	for _, tc := range autoCases {
		parsed, err := cloud.ParseLink(tc.raw)
		if err != nil {
			t.Fatalf("ParseLink(%q) failed: %v", tc.raw, err)
		}
		if parsed.Provider != tc.provider {
			t.Fatalf("ParseLink(%q) provider=%q want=%q", tc.raw, parsed.Provider, tc.provider)
		}
		if parsed.ID == "" || parsed.URL == "" || parsed.CanonicalKey == "" {
			t.Fatalf("ParseLink(%q) returned incomplete ParsedLink: %+v", tc.raw, parsed)
		}
		if !cloud.ValidateExternalURL(parsed.URL) {
			t.Fatalf("ValidateExternalURL rejected parsed URL %q", parsed.URL)
		}
		client, err := cloud.NewClient(cloud.ClientConfig{Link: parsed.Link()})
		if err != nil {
			t.Fatalf("NewClient(%q) failed: %v", tc.provider, err)
		}
		spec, ok := cloud.Spec(tc.provider)
		if !ok {
			t.Fatalf("Spec(%q) missing", tc.provider)
		}
		_, isSubtree := client.(cloud.SubtreeScanner)
		if spec.SupportsSubtree != isSubtree {
			t.Fatalf("provider %q SupportsSubtree=%v but client implements SubtreeScanner=%v", tc.provider, spec.SupportsSubtree, isSubtree)
		}
	}

	// Explicit provider parsing for plain HTTPS OpenList & WebDAV URLs.
	ol, err := cloud.ParseLinkFor(cloud.ProviderOpenList, "https://alist.example.com/Public/Media")
	if err != nil || ol.Provider != cloud.ProviderOpenList {
		t.Fatalf("explicit openlist parse failed: %+v %v", ol, err)
	}
	dav, err := cloud.ParseLinkFor(cloud.ProviderWebDAV, "https://dav.example.com/Public/Docs")
	if err != nil || dav.Provider != cloud.ProviderWebDAV {
		t.Fatalf("explicit webdav parse failed: %+v %v", dav, err)
	}

	// Alias resolution: "onedrive" -> "onedrive_share", "" -> "mega".
	if spec, ok := cloud.Spec("onedrive"); !ok || spec.ID != cloud.ProviderOneDrive {
		t.Fatalf("alias onedrive failed: %+v %v", spec, ok)
	}
	if spec, ok := cloud.Spec(""); !ok || spec.ID != cloud.ProviderMEGA {
		t.Fatalf("empty provider alias failed: %+v %v", spec, ok)
	}

	// Isolated registry copy via NewRegistry().
	isolated := NewRegistry()
	if len(isolated.All()) != 7 {
		t.Fatalf("isolated registry expected 7 providers, got %d", len(isolated.All()))
	}
}
