// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseGDriveLinks(t *testing.T) {
	id := "1AbCdEfGhIjKlMnOpQrStUvWxYz"
	variants := []string{
		"https://drive.google.com/drive/folders/" + id + "?usp=sharing",
		"https://drive.google.com/drive/u/0/folders/" + id + "?usp=drive_link",
		"https://drive.google.com/drive/u/2/folders/" + id,
		"https://drive.google.com/drive/mobile/folders/" + id,
		"https://drive.google.com/open?id=" + id,
		"https://drive.google.com/folderview?id=" + id,
	}
	var canonical string
	for _, raw := range variants {
		parsed, err := ParseLink(raw)
		if err != nil || parsed.Provider != cloud.ProviderGDrive || parsed.ID != "gd_"+id {
			t.Fatalf("failed to parse %s: %+v %v", raw, parsed, err)
		}
		if canonical == "" {
			canonical = parsed.CanonicalKey
		} else if parsed.CanonicalKey != canonical {
			t.Fatalf("canonical keys diverged for %s: %q vs %q", raw, parsed.CanonicalKey, canonical)
		}
	}

	withRK, err := ParseShareLink("https://drive.google.com/drive/folders/" + id + "?resourcekey=0-rk1234")
	if err != nil || withRK.ResourceKey != "0-rk1234" || !strings.Contains(withRK.URL, "resourcekey=0-rk1234") {
		t.Fatalf("resourcekey parsing failed: %+v %v", withRK, err)
	}

	for _, bad := range []string{
		"http://drive.google.com/drive/folders/" + id,
		"https://drive.google.com/file/d/" + id + "/view",
		"https://drive.google.com/drive/folders/short",
		"https://example.com/drive/folders/" + id,
	} {
		if _, err := ParseLink(bad); err == nil {
			t.Fatalf("accepted invalid gdrive link: %s", bad)
		}
	}
}

func TestGDriveAPIKeyModeScanSubtreeAndDownload(t *testing.T) {
	payload := bytes.Repeat([]byte("gdrive api payload 中文\n"), 500)
	md5Sum := md5.Sum(payload)
	md5Hex := hex.EncodeToString(md5Sum[:])

	rootID := "1RootFolderId123456"
	subID := "1SubFolderId1234567"
	fileID := "1FileId123456789012"

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "test-api-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/drive/v3/files/" + rootID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": rootID, "name": "科研资料库", "mimeType": folderMimeType})
		case "/drive/v3/files":
			q := r.URL.Query().Get("q")
			if strings.Contains(q, rootID) {
				if r.URL.Query().Get("pageToken") == "" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"nextPageToken": "page-2",
						"files": []any{
							map[string]any{"id": subID, "name": "论文", "mimeType": folderMimeType, "modifiedTime": "2026-02-01T00:00:00Z"},
							// Google Docs virtual file should be skipped
							map[string]any{"id": "1DocVirtualId123456", "name": "笔记", "mimeType": "application/vnd.google-apps.document"},
						},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"files": []any{
						map[string]any{"id": "1LockedSubId1234567", "name": "受限目录", "mimeType": folderMimeType},
					},
				})
				return
			}
			if strings.Contains(q, subID) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"files": []any{
						map[string]any{
							"id":           fileID,
							"name":         "paper.pdf",
							"mimeType":     "application/pdf",
							"size":         fmt.Sprint(len(payload)),
							"modifiedTime": "2026-02-01T00:00:00Z",
							"md5Checksum":  md5Hex,
							"webViewLink":  "https://drive.google.com/file/d/" + fileID + "/view",
						},
					},
				})
				return
			}
			if strings.Contains(q, "1LockedSubId1234567") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":403,"errors":[{"reason":"forbidden"}]}}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "/drive/v3/files/" + fileID:
			if r.URL.Query().Get("alt") != "media" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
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

	c, err := NewClient(cloud.ClientConfig{
		Link:   cloud.Link{URL: "https://drive.google.com/drive/folders/" + rootID, Provider: cloud.ProviderGDrive},
		APIKey: "test-api-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP = srv.Client()
	c.APIBase = srv.URL

	folder, err := c.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 2 subdirs + 1 file (virtual Google Doc skipped), 1 degraded locked subdir
	if folder.Name != "科研资料库" || len(folder.Nodes) != 3 || folder.Unreadable != 1 || len(folder.Issues) != 1 {
		t.Fatalf("unexpected API scan: name=%s nodes=%d unreadable=%d issues=%+v", folder.Name, len(folder.Nodes), folder.Unreadable, folder.Issues)
	}

	sub, err := c.ScanSubtree(context.Background(), subID, "论文")
	if err != nil || len(sub.Nodes) != 1 || sub.Nodes[0].Path != "论文/paper.pdf" || sub.Nodes[0].Hash != md5Hex {
		t.Fatalf("unexpected subtree scan: %+v %v", sub, err)
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "paper.part"), payload[:99], 0600)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var vCalls int
	check, err := c.Download(context.Background(), sub.Nodes[0], root, "paper.part", nil, cloud.DownloadOptions{
		VerifyProgress: func(done, total int64) { vCalls++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "paper.part"))
	if !bytes.Equal(got, payload) || vCalls < 2 || !strings.Contains(check, "MD5") {
		t.Fatalf("download mismatch: vCalls=%d check=%q", vCalls, check)
	}
}

func TestGDriveUnauthenticatedFallbackAndLargeFileConfirmAndQuota(t *testing.T) {
	payload := bytes.Repeat([]byte("large public gdrive file\n"), 400)
	rootID := "1PublicRoot12345678"
	subID := "1PublicSub123456789"
	fileID := "1LargeFile123456789"
	var quotaMode atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/folders/" + rootID:
			// Encode _DRIVE_ivd JSON with \x22 quotes just like Google Drive HTML.
			rawJSON := fmt.Sprintf(`[[["%s",["%s"],"子目录","%s",null,null,null,null,null,1738368000000,null,null,null,0],["%s",["%s"],"big.zip","application/zip",null,null,null,null,null,1738368000000,null,null,null,"%d"]]]`,
				subID, rootID, folderMimeType, fileID, rootID, len(payload))
			escaped := strings.ReplaceAll(rawJSON, `"`, `\x22`)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<html><head><title>公开合集 - Google Drive</title></head><body><script>window['_DRIVE_ivd'] = '%s';</script></body></html>`, escaped)
		case "/drive/folders/" + subID:
			// Simulate _DRIVE_ivd absent so embeddedfolderview fallback is exercised!
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>子目录 - Google Drive</title></head><body>no ivd</body></html>`)
		case "/embeddedfolderview":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><body><div class="flip-entries"><div class="flip-entry" id="entry-1EmbedFile123456789"><a href="https://drive.google.com/file/d/1EmbedFile123456789/view"><div class="flip-entry-title">readme.txt</div></a></div></div></body></html>`)
		case "/download":
			if quotaMode.Load() {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprint(w, `<html><body>Sorry, you can't view or download this file at this time. Too many users have viewed or downloaded this file recently. Download quota exceeded.</body></html>`)
				return
			}
			// First hit without uuid returns virus-scan confirm form!
			if r.URL.Query().Get("uuid") != "confirmed-uuid-99" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, `<html><body><form id="download-form" action="%s/download" method="get"><input type="hidden" name="id" value="%s"><input type="hidden" name="export" value="download"><input type="hidden" name="confirm" value="t"><input type="hidden" name="uuid" value="confirmed-uuid-99"></form></body></html>`, srv.URL, fileID)
				return
			}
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

	c, err := NewClient(cloud.ClientConfig{
		Link: cloud.Link{URL: "https://drive.google.com/drive/folders/" + rootID, Provider: cloud.ProviderGDrive},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP = srv.Client()
	c.WebBase = srv.URL
	c.DownloadBase = srv.URL

	folder, err := c.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if folder.Name != "公开合集" || len(folder.Nodes) != 3 {
		t.Fatalf("unexpected web fallback scan: name=%s nodes=%+v", folder.Name, folder.Nodes)
	}

	var bigFile cloud.Node
	for _, n := range folder.Nodes {
		if n.ID == fileID {
			bigFile = n
		}
	}
	if bigFile.ID == "" || bigFile.Size != int64(len(payload)) {
		t.Fatalf("missing big.zip node: %+v", bigFile)
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "big.part"), payload[:50], 0600)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := c.Download(context.Background(), bigFile, root, "big.part", nil); err != nil {
		t.Fatalf("confirm-form download failed: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "big.part"))
	if !bytes.Equal(got, payload) {
		t.Fatal("confirmed download content mismatch")
	}

	// Quota exceeded HTML maps to TransferError{Kind: "quota"}
	quotaMode.Store(true)
	_, err = c.Download(context.Background(), bigFile, root, "big2.part", nil)
	if kind, retryable, _ := cloud.Failure(err); kind != "quota" || !retryable {
		t.Fatalf("expected retryable quota error, got kind=%s retryable=%v err=%v", kind, retryable, err)
	}

	// API 403 quota / 429 rate-limit classification
	qErr := parseGoogleAPIError(http.StatusForbidden, "", []byte(`{"error":{"errors":[{"reason":"downloadQuotaExceeded"}]}}`))
	if kind, retry, _ := cloud.Failure(qErr); kind != "quota" || !retry {
		t.Fatalf("expected quota, got %s %v", kind, retry)
	}
	tErr := parseGoogleAPIError(http.StatusTooManyRequests, "45", []byte(`{"error":{"errors":[{"reason":"userRateLimitExceeded"}]}}`))
	if kind, retry, nb := cloud.Failure(tErr); kind != "throttled" || !retry || nb == 0 {
		t.Fatalf("expected throttled with NotBefore, got %s %v %d", kind, retry, nb)
	}
}
