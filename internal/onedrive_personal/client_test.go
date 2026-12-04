// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/quickxorhash"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseOneDrivePersonalLinks(t *testing.T) {
	for _, good := range []string{
		"https://1drv.ms/f/s!AnExampleShareToken?e=AbCdEf",
		"https://1drv.ms/u/c/1234567890abcdef/EgAbCdEfGh?e=xyz",
		"https://onedrive.live.com/?cid=1234567890abcdef&id=1234567890ABCDEF%21101&authkey=%21AbCd",
		"https://onedrive.live.com/redir?resid=ABC%21123&authkey=%21XYZ",
		"https://onedrive.live.com/?redeem=aHR0cHM6Ly8xZHJ2Lm1zL2Yvcw",
	} {
		parsed, err := ParseLink(good)
		if err != nil || parsed.Provider != cloud.ProviderOneDrivePersonal || !strings.HasPrefix(parsed.ID, "odp_") {
			t.Fatalf("failed to parse valid link %s: %+v %v", good, parsed, err)
		}
		if !ValidateExternalURL(parsed.URL) {
			t.Fatalf("ValidateExternalURL rejected %s", parsed.URL)
		}
	}

	a := "https://1drv.ms/f/s!AnExample?e=123&ga=1&migratedtospo=true&ithint=folder"
	b := "https://1drv.ms/f/s!AnExample?e=123"
	if CanonicalKey(a) != CanonicalKey(b) {
		t.Fatalf("canonical keys mismatch: %q vs %q", CanonicalKey(a), CanonicalKey(b))
	}

	if tok := EncodeShareToken("https://1drv.ms/f/s!abc"); !strings.HasPrefix(tok, "u!") || strings.ContainsAny(tok, "+/=") {
		t.Fatalf("invalid share token encoding: %s", tok)
	}

	for _, bad := range []string{
		"http://1drv.ms/f/s!abc",
		"https://1drv.ms/b/s!abc",
		"https://onedrive.live.com/",
		"https://contoso.sharepoint.com/:f:/g/share",
		"https://user:pass@1drv.ms/f/s!abc",
	} {
		if _, err := ParseLink(bad); err == nil {
			t.Fatalf("accepted invalid link %s", bad)
		}
	}
}

type personalFixture struct {
	server           *httptest.Server
	data             []byte
	mode             string
	badgerCalls      atomic.Int32
	downloadCalls    atomic.Int32
	throttledOnce    atomic.Bool
}

func newPersonalFixture(t *testing.T, mode string) *personalFixture {
	t.Helper()
	f := &personalFixture{
		mode: mode,
		data: bytes.Repeat([]byte("personal onedrive payload 中文测试\n"), 800),
	}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *personalFixture) newClient() *Client {
	return &Client{
		HTTP:            f.server.Client(),
		Link:            cloud.Link{ID: "odp_test", URL: f.server.URL + "/f/s!testshare", Provider: cloud.ProviderOneDrivePersonal},
		BadgerEndpoint:  f.server.URL + "/badger/token",
		PersonalAPIBase: f.server.URL + "/personal/_api/v2.0",
		LegacyAPIBase:   f.server.URL + "/legacy/v1.0",
		BadgerAppID:     defaultBadgerAppID,
	}
}

func (f *personalFixture) fileItem(id, name string, useSHA1Only bool) map[string]any {
	hashes := map[string]string{}
	if useSHA1Only {
		sum := sha1.Sum(f.data)
		hashes["sha1Hash"] = strings.ToUpper(hex.EncodeToString(sum[:]))
	} else {
		qx := quickxorhash.Sum(f.data)
		hashes["quickXorHash"] = base64.StdEncoding.EncodeToString(qx[:])
	}
	ctag := "ctag-v1"
	if f.mode == "changed" {
		ctag = "ctag-v2"
	}
	return map[string]any{
		"id":                   id,
		"name":                 name,
		"size":                 len(f.data),
		"cTag":                 ctag,
		"webUrl":               "https://onedrive.live.com/?id=" + id,
		"lastModifiedDateTime": "2026-02-01T12:00:00Z",
		"parentReference":      map[string]string{"driveId": "drive-001"},
		"file":                 map[string]any{"mimeType": "application/octet-stream", "hashes": hashes},
		"@content.downloadUrl": f.server.URL + "/content/" + id,
	}
}

func (f *personalFixture) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.URL.Path == "/f/s!testshare":
		http.Redirect(w, r, "/resolved?cid=drive-001&resid=drive-001!100&authkey=!AK123", http.StatusFound)
		return
	case r.URL.Path == "/resolved":
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		return
	case r.URL.Path == "/badger/token":
		f.badgerCalls.Add(1)
		if f.mode == "legacy_fallback" || f.mode == "cid_fallback" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"token":         "badger-tok-1",
			"expiryTimeUtc": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
		return
	}

	// Badger personal API
	if strings.HasPrefix(r.URL.Path, "/personal/_api/v2.0/") {
		if r.Header.Get("Authorization") != "Badger badger-tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f.mode == "scan_short_retry" && f.throttledOnce.CompareAndSwap(false, true) {
			target := time.Now().UTC().Truncate(time.Second).Add(1 * time.Second)
			if !target.After(time.Now()) {
				target = target.Add(time.Second)
			}
			w.Header().Set("Retry-After", target.Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if f.mode == "not_found" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.mode == "forbidden" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if f.mode == "rate_limit_long" {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		f.serveGraphRoutes(w, r, strings.TrimPrefix(r.URL.Path, "/personal/_api/v2.0"))
		return
	}

	// Legacy API
	if strings.HasPrefix(r.URL.Path, "/legacy/v1.0/") {
		sub := strings.TrimPrefix(r.URL.Path, "/legacy/v1.0")
		if f.mode == "cid_fallback" && strings.HasPrefix(sub, "/shares/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if f.mode == "not_found" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.mode == "forbidden" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if f.mode == "rate_limit_long" {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		f.serveGraphRoutes(w, r, sub)
		return
	}

	// Content downloads
	if strings.HasPrefix(r.URL.Path, "/content/") {
		n := f.downloadCalls.Add(1)
		if f.mode == "download_429" {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if f.mode == "expired_dl" && n == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		payload := append([]byte(nil), f.data...)
		if f.mode == "corrupt" {
			payload[250] ^= 0xff
		}
		var start, end int64
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.mode == "ignore_range" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
		return
	}

	w.WriteHeader(http.StatusNotFound)
}

func (f *personalFixture) serveGraphRoutes(w http.ResponseWriter, r *http.Request, sub string) {
	switch {
	case strings.HasSuffix(sub, "/driveItem") || strings.HasSuffix(sub, "/root") || strings.HasSuffix(sub, "/items/drive-001!100"):
		if f.mode == "single_file" {
			_ = json.NewEncoder(w).Encode(f.fileItem("file-single", "only.txt", false))
			return
		}
		nextLink := f.server.URL + "/personal/_api/v2.0/page2"
		if strings.HasPrefix(r.URL.Path, "/legacy/v1.0/") {
			nextLink = f.server.URL + "/legacy/v1.0/page2"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":              "root-001",
			"name":            "个人公开目录",
			"folder":          map[string]int{"childCount": 3},
			"parentReference": map[string]string{"driveId": "drive-001"},
			"children": []any{
				map[string]any{
					"id":                   "sub-001",
					"name":                 "子目录",
					"webUrl":               "https://onedrive.live.com/?id=sub-001",
					"lastModifiedDateTime": "2026-02-01T12:00:00Z",
					"parentReference":      map[string]string{"driveId": "drive-001"},
					"folder":               map[string]int{"childCount": 1},
				},
				f.fileItem("file-001", "文档1.pdf", false),
			},
			"children@odata.nextLink": nextLink,
		})
	case sub == "/page2":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"value": []any{f.fileItem("file-002", "文档2.pdf", true)},
		})
	case strings.HasSuffix(sub, "/items/sub-001/children"):
		if f.mode == "subdir_forbidden" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"value": []any{f.fileItem("nested-001", "嵌套.epub", false)},
		})
	case strings.HasSuffix(sub, "/items/file-001"):
		_ = json.NewEncoder(w).Encode(f.fileItem("file-001", "文档1.pdf", false))
	case strings.HasSuffix(sub, "/items/file-002"):
		_ = json.NewEncoder(w).Encode(f.fileItem("file-002", "文档2.pdf", true))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestOneDrivePersonalScanFallbacksAndSubtree(t *testing.T) {
	for _, mode := range []string{"normal", "legacy_fallback", "cid_fallback", "scan_short_retry"} {
		t.Run(mode, func(t *testing.T) {
			f := newPersonalFixture(t, mode)
			c := f.newClient()
			folder, err := c.Scan(context.Background())
			if err != nil {
				t.Fatalf("scan failed in mode %s: %v", mode, err)
			}
			if folder.Name != "个人公开目录" || len(folder.Nodes) != 4 {
				t.Fatalf("unexpected folder in %s: name=%s nodes=%d", mode, folder.Name, len(folder.Nodes))
			}
			var foundNested bool
			for _, n := range folder.Nodes {
				if n.ID == "nested-001" && n.Path == "子目录/嵌套.epub" && n.Hash != "" && n.URL != "" {
					foundNested = true
				}
			}
			if !foundNested {
				t.Fatalf("nested node missing metadata: %+v", folder.Nodes)
			}

			// Subtree scan
			sub, err := c.ScanSubtree(context.Background(), "sub-001", "子目录")
			if err != nil || len(sub.Nodes) != 1 || sub.Nodes[0].Path != "子目录/嵌套.epub" {
				t.Fatalf("ScanSubtree failed: %+v %v", sub, err)
			}
		})
	}
}

func TestOneDrivePersonalPartialDegradationAndErrorKinds(t *testing.T) {
	f := newPersonalFixture(t, "subdir_forbidden")
	folder, err := f.newClient().Scan(context.Background())
	if err != nil || len(folder.Nodes) != 3 || folder.Unreadable != 1 || len(folder.Issues) != 1 || folder.Issues[0].Kind != "read" {
		t.Fatalf("expected partial subdir degradation: %+v %v", folder, err)
	}

	for _, tc := range []struct {
		mode string
		kind string
	}{
		{"not_found", "missing"},
		{"forbidden", "auth"},
		{"rate_limit_long", "throttled"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			fx := newPersonalFixture(t, tc.mode)
			_, err := fx.newClient().Scan(context.Background())
			if err == nil {
				t.Fatal("expected error")
			}
			kind, _, _ := cloud.Failure(err)
			if kind != tc.kind {
				t.Fatalf("expected kind=%s, got %s (%v)", tc.kind, kind, err)
			}
		})
	}

	single := newPersonalFixture(t, "single_file")
	if _, err := single.newClient().Scan(context.Background()); err == nil {
		t.Fatal("expected single file link to fail folder scan")
	}
}

func TestOneDrivePersonalDownloadResumeAndHashVerify(t *testing.T) {
	for _, mode := range []string{"normal", "sha1", "ignore_range", "expired_dl", "corrupt", "changed", "download_429"} {
		t.Run(mode, func(t *testing.T) {
			srvMode := mode
			if mode == "sha1" {
				srvMode = "normal"
			}
			f := newPersonalFixture(t, srvMode)
			c := f.newClient()
			folder, err := c.Scan(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			targetID := "file-001"
			if mode == "sha1" {
				targetID = "file-002"
			}
			var node cloud.Node
			for _, n := range folder.Nodes {
				if n.ID == targetID {
					node = n
				}
			}
			if mode == "changed" {
				// Mutate expected version to trigger changed error on download fetch.
				node.Version = "ctag:stale"
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "part"), f.data[:200], 0600); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			var vCalls int
			var lastDone, lastTotal int64
			check, err := c.Download(context.Background(), node, root, "part", nil, cloud.DownloadOptions{
				VerifyProgress: func(done, total int64) {
					vCalls++
					lastDone, lastTotal = done, total
				},
			})
			switch mode {
			case "normal", "sha1", "ignore_range", "expired_dl":
				if err != nil {
					t.Fatalf("unexpected download error: %v", err)
				}
				got, _ := os.ReadFile(filepath.Join(dir, "part"))
				if !bytes.Equal(got, f.data) {
					t.Fatal("downloaded content mismatch")
				}
				if vCalls < 2 || lastDone != int64(len(f.data)) || lastTotal != int64(len(f.data)) {
					t.Fatalf("verify progress not reported: calls=%d %d/%d", vCalls, lastDone, lastTotal)
				}
				if mode == "sha1" && !strings.Contains(check, "SHA-1") {
					t.Fatalf("expected SHA-1 verification label, got %q", check)
				}
			case "corrupt":
				if kind, _, _ := cloud.Failure(err); kind != "integrity" {
					t.Fatalf("expected integrity error, got %s (%v)", kind, err)
				}
			case "changed":
				if kind, _, _ := cloud.Failure(err); kind != "changed" {
					t.Fatalf("expected changed error, got %s (%v)", kind, err)
				}
			case "download_429":
				kind, retryable, notBefore := cloud.Failure(err)
				if kind != "throttled" || !retryable || notBefore <= time.Now().Unix() {
					t.Fatalf("expected throttled cooldown, got kind=%s retry=%v notBefore=%d err=%v", kind, retryable, notBefore, err)
				}
			}
		})
	}
}
