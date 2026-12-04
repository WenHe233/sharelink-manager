// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseOpenListLinks(t *testing.T) {
	a, err := ParseLink("openlists://alist.example.com/Anime/2026/")
	if err != nil || a.URL != "https://alist.example.com/Anime/2026" || a.Provider != cloud.ProviderOpenList {
		t.Fatalf("ParseLink openlists failed: %+v %v", a, err)
	}
	b, err := ParseExplicitLink("https://alist.example.com/Anime/2026")
	if err != nil || b.ID != a.ID || b.CanonicalKey != a.CanonicalKey {
		t.Fatalf("explicit HTTPS link diverged from openlists://: %+v vs %+v", b, a)
	}
	if _, err := ParseLink("https://alist.example.com/Anime/2026"); err == nil {
		t.Fatal("auto-detect ParseLink should not claim plain https:// URLs")
	}
}

func TestOpenListScanPaginationPasswordSubtreeAndDownload(t *testing.T) {
	payload := bytes.Repeat([]byte("openlist payload 内容\n"), 500)
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/list":
			var req struct {
				Path     string `json:"path"`
				Password string `json:"password"`
				Page     int    `json:"page"`
				PerPage  int    `json:"per_page"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Password != "pass123" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "message": "password is incorrect"})
				return
			}
			switch req.Path {
			case "/share":
				if req.Page == 1 {
					items := make([]map[string]any, 0, pageSize)
					items = append(items, map[string]any{"name": "Sub", "is_dir": true, "size": 0, "modified": "2026-02-01T00:00:00Z"})
					items = append(items, map[string]any{"name": "Locked", "is_dir": true, "size": 0, "modified": "2026-02-01T00:00:00Z"})
					for i := 2; i < pageSize; i++ {
						items = append(items, map[string]any{"name": fmt.Sprintf("f%03d.bin", i), "is_dir": false, "size": len(payload), "modified": "2026-02-01T00:00:00Z"})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": map[string]any{"content": items, "total": pageSize + 1}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": map[string]any{
					"content": []any{map[string]any{"name": "page2.bin", "is_dir": false, "size": len(payload), "modified": "2026-02-01T00:00:00Z"}},
					"total":   pageSize + 1,
				}})
			case "/share/Sub":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": map[string]any{
					"content": []any{map[string]any{
						"name":      "movie.mkv",
						"is_dir":    false,
						"size":      len(payload),
						"modified":  "2026-02-01T00:00:00Z",
						"hash_info": map[string]string{"sha256": shaHex},
					}},
					"total": 1,
				}})
			case "/share/Locked":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "message": "password is incorrect"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "object not found"})
			}
		case "/api/fs/get":
			var req struct {
				Path     string `json:"path"`
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Password != "pass123" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "message": "password is incorrect"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": map[string]any{
				"name":      "movie.mkv",
				"is_dir":    false,
				"size":      len(payload),
				"raw_url":   srv.URL + "/raw/movie.mkv",
				"hash_info": map[string]string{"sha256": shaHex},
			}})
		case "/raw/movie.mkv":
			var start, end int64
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err == nil {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Missing password fails with auth error
	cBad, err := NewClient(cloud.ClientConfig{Link: cloud.Link{URL: srv.URL + "/share", Provider: cloud.ProviderOpenList}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cBad.Scan(context.Background()); err == nil {
		t.Fatal("expected password error")
	} else if kind, _, _ := cloud.Failure(err); kind != "auth" {
		t.Fatalf("expected auth kind, got %s (%v)", kind, err)
	}

	// Valid password scans 2 pages + Sub + degrades Locked subdir
	c, err := NewClient(cloud.ClientConfig{Link: cloud.Link{URL: srv.URL + "/share", Provider: cloud.ProviderOpenList}, Password: "pass123"})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := c.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// pageSize + 1 root entries + 1 nested file in Sub = pageSize + 2
	if len(folder.Nodes) != pageSize+2 || folder.Unreadable != 1 || len(folder.Issues) != 1 || folder.Issues[0].Kind != "read" {
		t.Fatalf("unexpected scan: nodes=%d unreadable=%d issues=%+v", len(folder.Nodes), folder.Unreadable, folder.Issues)
	}

	// Subtree scan
	sub, err := c.ScanSubtree(context.Background(), NodeIDForPath("Sub"), "Sub")
	if err != nil || len(sub.Nodes) != 1 || sub.Nodes[0].Path != "Sub/movie.mkv" || sub.Nodes[0].Hash != shaHex {
		t.Fatalf("unexpected subtree: %+v %v", sub, err)
	}

	// Resumable download + SHA-256 verify progress
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "movie.part"), payload[:120], 0600)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var vCalls int
	check, err := c.Download(context.Background(), sub.Nodes[0], root, "movie.part", nil, cloud.DownloadOptions{
		VerifyProgress: func(done, total int64) { vCalls++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "movie.part"))
	if !bytes.Equal(got, payload) || vCalls < 2 || !strings.Contains(check, "SHA-256") {
		t.Fatalf("download/verify mismatch: vCalls=%d check=%q", vCalls, check)
	}
}
