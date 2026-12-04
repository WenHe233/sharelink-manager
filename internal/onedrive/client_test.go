// SPDX-License-Identifier: AGPL-3.0-only
package onedrive

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/quickxorhash"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fixture struct {
	server                      *httptest.Server
	data                        []byte
	password, mode              string
	shares, requests, downloads atomic.Int32
	expired                     atomic.Bool
}

func newFixture(t *testing.T, mode, password string) *fixture {
	t.Helper()
	f := &fixture{mode: mode, password: password, data: bytes.Repeat([]byte("share content 中文\n"), 1000)}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}
func (f *fixture) client(password string) *Client {
	return &Client{HTTP: f.server.Client(), Link: cloud.Link{ID: "test", URL: f.server.URL + "/:f:/g/share", Provider: cloud.OneDrive}, password: password}
}
func (f *fixture) row(id, name string, folder bool) map[string]any {
	kind, size := "0", fmt.Sprint(len(f.data))
	if folder {
		kind = "1"
		size = "0"
	}
	return map[string]any{"UniqueId": "{" + id + "}", "FileLeafRef": name, "FSObjType": kind, "File_x0020_Size": size, "Modified.": "2026-01-01T00:00:00Z", ".ctag": "version-1", ".spItemUrl": f.server.URL + "/meta/" + id}
}
func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if (f.mode == "server_wait_metadata" && strings.HasPrefix(r.URL.Path, "/meta/")) || (strings.HasPrefix(f.mode, "server_wait_content") && r.URL.Path == "/content") {
		w.Header().Set("Retry-After", "3600")
		if strings.HasSuffix(f.mode, "html") || f.mode == "server_wait_metadata" {
			w.Header().Set("Content-Type", "text/html")
		}
		w.WriteHeader(500)
		fmt.Fprint(w, "server temporarily unavailable")
		return
	}
	switch {
	case r.URL.Path == "/:f:/g/share":
		f.shares.Add(1)
		if f.password != "" && r.FormValue("txtPassword") != f.password {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<form id="inputForm" action="/:f:/g/share"><input type="hidden" name="__VIEWSTATE" value="test"><input id="txtPassword" name="txtPassword"></form>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "public-share", Path: "/", Secure: true})
		http.Redirect(w, r, "/personal/site/_layouts/15/onedrive.aspx?id="+url.QueryEscape("/personal/site/Documents/资料"), 302)
	case strings.HasSuffix(r.URL.Path, "onedrive.aspx"):
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<script>var _spPageContextInfo={"listUrl":"/personal/site/Documents"};_spPageContextInfo.test=true;</script>`)
	case strings.HasSuffix(r.URL.Path, "/graphql") || strings.HasSuffix(r.URL.Path, "/RenderListDataAsStream"):
		f.requests.Add(1)
		if cookie, err := r.Cookie("FedAuth"); err != nil || cookie.Value != "public-share" {
			w.WriteHeader(403)
			return
		}
		if f.mode == "refresh" && f.expired.CompareAndSwap(false, true) {
			w.WriteHeader(401)
			return
		}
		if f.mode == "throttle" {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		if f.mode == "malformed" {
			fmt.Fprint(w, `{broken`)
			return
		}
		if f.mode == "graphql_error" {
			fmt.Fprint(w, `{"errors":[{"message":"refused"}]}`)
			return
		}
		rows := []any{}
		next := ""
		second := strings.HasSuffix(r.URL.Path, "/RenderListDataAsStream")
		if second {
			rows = append(rows, f.row("file-two", "第二页.epub", false))
			if f.mode == "loop" {
				next = "?cursor=2"
			}
		} else {
			var body struct {
				Variables struct {
					Params struct {
						Folder string `json:"folderServerRelativeUrl"`
					} `json:"renderListDataAsStreamParameters"`
				} `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.HasSuffix(body.Variables.Params.Folder, "/子目录 # % 中文") {
				if f.mode == "child_failure" {
					w.WriteHeader(404)
					return
				}
				if f.mode == "child_forbidden" {
					w.WriteHeader(403)
					return
				}
				rows = append(rows, f.row("nested-file", "嵌套文件.epub", false))
			} else if f.mode != "empty" {
				rows = append(rows, f.row("folder-one", "子目录 # % 中文", true), f.row("file-one", "第一页.epub", false))
				next = "?cursor=2"
			}
		}
		data := map[string]any{"Row": rows, "NextHref": next}
		if f.mode == "missing_rows" {
			delete(data, "Row")
		}
		result := map[string]any{"ListData": data, "ViewMetadata": map[string]string{"ListViewXml": "<View/>"}}
		if second {
			_ = json.NewEncoder(w).Encode(result)
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"legacy": map[string]any{"renderListDataAsStream": result}}})
		}
	case strings.HasPrefix(r.URL.Path, "/meta/"):
		version := "version-1"
		if f.mode == "changed" {
			version = "version-2"
		}
		hash := quickxorhash.Sum(f.data)
		qx := base64.StdEncoding.EncodeToString(hash[:])
		if f.mode == "no_hash" {
			qx = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "file-one", "size": len(f.data), "cTag": version, "lastModifiedDateTime": "2026-01-01T00:00:00Z", "file": map[string]any{"hashes": map[string]string{"quickXorHash": qx}}, "@content.downloadUrl": f.server.URL + "/content"})
	case r.URL.Path == "/content":
		n := f.downloads.Add(1)
		if f.mode == "expired_download" && n == 1 {
			w.WriteHeader(403)
			return
		}
		data := append([]byte(nil), f.data...)
		if f.mode == "corrupt" {
			data[200] ^= 1
		}
		var start, end int64
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			w.WriteHeader(400)
			return
		}
		if f.mode == "ignore_range" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(200)
			_, _ = w.Write(data)
			return
		}
		if f.mode == "range_416" {
			w.WriteHeader(416)
			return
		}
		actualStart := start
		if f.mode == "wrong_range" {
			actualStart++
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", actualStart, end, len(data)))
		w.WriteHeader(206)
		if f.mode == "truncated" {
			end = start + (end-start)/2 - 1
		}
		if end >= start {
			_, _ = w.Write(data[start : end+1])
		}
	default:
		w.WriteHeader(404)
	}
}

func TestOneDriveLinkValidation(t *testing.T) {
	if !sameOrigin("https://example.sharepoint.com/share", "https://example.sharepoint.com:443/meta") || sameOrigin("https://example.sharepoint.com/share", "https://example.sharepoint.com:444/meta") || sameOrigin("https://example.sharepoint.com/share", "https://example.sharepoint.com.evil.test/meta") {
		t.Fatal("origin/default HTTPS port validation failed")
	}
	good := "https://example-my.sharepoint.com/:f:/g/personal/a/share?e=xyz"
	a, err := ParseLink(good)
	if err != nil || a.Provider != cloud.OneDrive || !strings.HasPrefix(a.ID, "od_") {
		t.Fatal(a, err)
	}
	for _, bad := range []string{"http://example-my.sharepoint.com/:f:/g/a", "https://onedrive.live.com/?id=x", "https://evilsharepoint.com/:f:/g/a", "https://example-my.sharepoint.com/:u:/g/a", "https://user:pass@example-my.sharepoint.com/:f:/g/a"} {
		if _, err = ParseLink(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestOneDriveDirectoryPagesAndFailures(t *testing.T) {
	for _, mode := range []string{"normal", "empty", "refresh", "malformed", "missing_rows", "graphql_error", "loop", "child_failure", "child_forbidden", "throttle"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, mode, "")
			result, err := f.client("").Scan(context.Background())
			switch mode {
			case "normal", "refresh":
				if err != nil || len(result.Nodes) != 4 {
					t.Fatalf("nodes=%d err=%v", len(result.Nodes), err)
				}
				for _, n := range result.Nodes {
					if n.ID == "nested-file" {
						if n.Parent != "folder-one" || n.Path != "子目录 # % 中文/嵌套文件.epub" {
							t.Fatal(n)
						}
						if !strings.Contains(n.URL, "onedrive.aspx") || !strings.Contains(n.URL, "parent=") {
							t.Fatalf("expected direct file SharePoint URL, got %s", n.URL)
						}
					}
					if n.ID == "folder-one" && (!strings.Contains(n.URL, "onedrive.aspx") || strings.Contains(n.URL, "parent=")) {
						t.Fatalf("expected direct folder SharePoint URL, got %s", n.URL)
					}
				}
				if mode == "refresh" && f.shares.Load() < 2 {
					t.Fatal("session did not refresh")
				}
			case "child_failure", "child_forbidden":
				// Subdirectory-level 404/403 degrades partially instead of aborting the whole scan.
				if err != nil || len(result.Nodes) != 3 || result.Unreadable != 1 || len(result.Issues) != 1 {
					t.Fatalf("expected partial degradation for %s: nodes=%d unreadable=%d issues=%+v err=%v", mode, len(result.Nodes), result.Unreadable, result.Issues, err)
				}
				if result.Issues[0].Kind != "read" || result.Issues[0].NodeID != "folder-one" {
					t.Fatalf("unexpected issue: %+v", result.Issues[0])
				}
			case "empty":
				if err != nil || len(result.Nodes) != 0 {
					t.Fatal(result, err)
				}
			default:
				if err == nil || len(result.Nodes) != 0 {
					t.Fatal("partial/invalid scan accepted", err)
				}
			}
			if mode == "throttle" && f.requests.Load() != 4 {
				t.Fatal("retry was not bounded", f.requests.Load())
			}
		})
	}
}

func TestOneDrivePasswordAndCancellation(t *testing.T) {
	f := newFixture(t, "normal", "secret")
	for _, pass := range []string{"", "wrong", "secret"} {
		_, err := f.client(pass).Scan(context.Background())
		if (pass == "secret") != (err == nil) {
			t.Fatal(pass, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.client("secret").Scan(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestOneDriveDownloadsResumeAndVerify(t *testing.T) {
	for _, mode := range []string{"normal", "ignore_range", "expired_download", "changed", "corrupt", "wrong_range", "range_416", "truncated", "no_hash"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, mode, "")
			c := f.client("")
			remote, _ := json.Marshal(remoteData{MetadataURL: f.server.URL + "/meta/file-one"})
			n := cloud.Node{ID: "file-one", Size: int64(len(f.data)), Version: "ctag:version-1", RemoteData: string(remote)}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "file.part"), f.data[:137], 0600); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			check, err := c.Download(context.Background(), n, root, "file.part", nil)
			success := mode == "normal" || mode == "ignore_range" || mode == "expired_download" || mode == "no_hash"
			if success != (err == nil) {
				t.Fatal(mode, check, err)
			}
			if success {
				data, _ := os.ReadFile(filepath.Join(dir, "file.part"))
				if !bytes.Equal(data, f.data) {
					t.Fatal("resume output differs")
				}
				if mode == "no_hash" && !strings.Contains(check, "未提供散列") {
					t.Fatal(check)
				}
			}
			if mode == "changed" && f.downloads.Load() != 0 {
				t.Fatal("downloaded changed content")
			}
		})
	}
}

func TestLiveOneDriveShare(t *testing.T) {
	raw := os.Getenv("ONEDRIVE_TEST_SHARE_URL")
	if raw == "" {
		t.Skip("set ONEDRIVE_TEST_SHARE_URL for opt-in live verification")
	}
	link, err := ParseLink(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(link, os.Getenv("ONEDRIVE_TEST_PASSWORD"), os.Getenv("ONEDRIVE_TEST_PROXY"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	folder, err := c.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files, dirs := 0, 0
	var smallest *cloud.Node
	for i := range folder.Nodes {
		n := &folder.Nodes[i]
		if n.Directory {
			dirs++
		} else {
			files++
			if strings.EqualFold(filepath.Ext(n.Name), ".epub") && n.Size > 0 && (smallest == nil || n.Size < smallest.Size) {
				smallest = n
			}
		}
	}
	t.Logf("Complete tree: %d files, %d folders", files, dirs)
	if smallest == nil || smallest.Size > 4<<20 {
		t.Fatal("no small file available for bounded live download")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	check, err := c.Download(ctx, *smallest, root, "sample.part", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Downloaded and verified %d bytes (%s)", smallest.Size, check)
}

func TestOneDriveSharedLimiterUpdatesActiveDownload(t *testing.T) {
	f := newFixture(t, "normal", "")
	c := f.client("")
	remote, _ := json.Marshal(remoteData{MetadataURL: f.server.URL + "/meta/file-one"})
	n := cloud.Node{ID: "file-one", Size: int64(len(f.data)), Version: "ctag:version-1", RemoteData: string(remote)}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	limit := cloud.NewBandwidthLimiter(1)
	_ = limit.WaitN(context.Background(), cloud.BandwidthBurst)
	done := make(chan error, 1)
	go func() {
		_, err := c.Download(context.Background(), n, root, "limited.part", nil, cloud.DownloadOptions{Limiter: limit})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatal("OneDrive did not use limiter", err)
	case <-time.After(50 * time.Millisecond):
	}
	limit.Update(0)
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active OneDrive download did not react to limit change")
	}
	data, _ := root.ReadFile("limited.part")
	if !bytes.Equal(data, f.data) {
		t.Fatal("limited payload differs")
	}
}

func TestServerRetryAfterIsReturnedToScheduler(t *testing.T) {
	before := time.Now().Add(time.Hour).Unix()
	err := waitRetry(context.Background(), "3600", 0)
	kind, retry, deadline := cloud.Failure(err)
	if !retry || kind != "throttled" || deadline < before {
		t.Fatal(kind, deadline, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(waitRetry(ctx, "3600", 0), context.Canceled) {
		t.Fatal("server delay ignored cancellation")
	}
}

func TestServerErrorsPreserveCooldownIncludingHTMLResponses(t *testing.T) {
	for _, mode := range []string{"server_wait_metadata", "server_wait_content", "server_wait_content_html"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, mode, "")
			remote, _ := json.Marshal(remoteData{MetadataURL: f.server.URL + "/meta/file-one"})
			node := cloud.Node{ID: "file-one", Size: int64(len(f.data)), Version: "ctag:version-1", RemoteData: string(remote)}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			deadline := time.Now().Add(time.Hour).Unix()
			_, err = f.client("").Download(context.Background(), node, root, "test.part", nil)
			kind, retry, notBefore := cloud.Failure(err)
			if kind != "server" || !retry || notBefore < deadline {
				t.Fatal("server response lost classification or cooldown", kind, retry, notBefore, err)
			}
		})
	}
}

func TestOneDriveSharePointCNTeamSitesAndCanonicalKey(t *testing.T) {
	// REDLINE: Existing link keeps exact ID hash formula and preserves ?e= in URL.
	legacyRaw := "https://example-my.sharepoint.com/:f:/g/personal/a/share?e=xyz&ga=1&csf=1&web=1&CT=123&OR=Teams&referrer=Office&referrerScenario=Share"
	legacyLink, err := ParseLink(legacyRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(legacyLink.URL, "e=xyz") {
		t.Fatalf("must preserve ?e= in stored URL: %s", legacyLink.URL)
	}
	// CanonicalKey strips ONLY pure display/tracking params, preserving ?e=.
	cleanRaw := "https://example-my.sharepoint.com/:f:/g/personal/a/share?e=xyz"
	if CanonicalKey(legacyRaw) != CanonicalKey(cleanRaw) {
		t.Fatalf("canonical keys did not match: %q vs %q", CanonicalKey(legacyRaw), CanonicalKey(cleanRaw))
	}
	if !strings.Contains(CanonicalKey(legacyRaw), "e=xyz") {
		t.Fatalf("CanonicalKey stripped ?e=: %s", CanonicalKey(legacyRaw))
	}

	// Verify sharepoint.cn and team/personal site paths are accepted.
	for _, good := range []string{
		"https://contoso-my.sharepoint.cn/:f:/g/personal/alice/AbCdEf?e=123",
		"https://contoso.sharepoint.com/sites/research/:f:/s/research/EgAbCd?e=456",
		"https://contoso.sharepoint.cn/personal/bob_cn/:f:/g/personal/bob_cn/XyZ?e=789",
		"https://contoso.sharepoint.com/teams/design/:f:/r/teams/design/Shared?e=111",
	} {
		parsed, err := ParseLink(good)
		if err != nil || parsed.Provider != cloud.OneDrive || !strings.HasPrefix(parsed.ID, "od_") {
			t.Fatalf("failed to accept valid link %s: %+v %v", good, parsed, err)
		}
		if !ValidateExternalURL(parsed.URL) {
			t.Fatalf("ValidateExternalURL rejected %s", parsed.URL)
		}
	}

	for _, bad := range []string{
		"https://contoso.sharepoint.cn/sites/../:f:/g/a",
		"https://contoso.sharepoint.com/sites/team/:u:/s/team/file",
		"https://.sharepoint.cn/:f:/g/a",
	} {
		if _, err := ParseLink(bad); err == nil {
			t.Fatalf("accepted invalid link %s", bad)
		}
	}
}

func TestOneDriveSubtreeScanAndQuickXorHashAndVerifyProgress(t *testing.T) {
	f := newFixture(t, "normal", "")
	c := f.client("")

	sub, err := c.ScanSubtree(context.Background(), "folder-one", "子目录 # % 中文")
	if err != nil {
		t.Fatal(err)
	}
	if sub.ID != "folder-one" || sub.Name != "子目录 # % 中文" || len(sub.Nodes) != 1 {
		t.Fatalf("unexpected subtree scan result: %+v", sub)
	}
	if sub.Nodes[0].ID != "nested-file" || sub.Nodes[0].Parent != "folder-one" || sub.Nodes[0].Path != "子目录 # % 中文/嵌套文件.epub" {
		t.Fatalf("unexpected subtree node: %+v", sub.Nodes[0])
	}

	// VerifyProgress callback during QuickXorHash verification.
	remote, _ := json.Marshal(remoteData{MetadataURL: f.server.URL + "/meta/file-one"})
	n := cloud.Node{ID: "file-one", Size: int64(len(f.data)), Version: "ctag:version-1", RemoteData: string(remote)}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var calls int
	var lastDone, lastTotal int64
	_, err = c.Download(context.Background(), n, root, "vp.part", nil, cloud.DownloadOptions{
		VerifyProgress: func(done, total int64) {
			calls++
			lastDone, lastTotal = done, total
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls < 2 || lastDone != int64(len(f.data)) || lastTotal != int64(len(f.data)) {
		t.Fatalf("unexpected verify progress: calls=%d done=%d total=%d", calls, lastDone, lastTotal)
	}
}

func TestOneDriveScanWaitsShortRetryAfterInline(t *testing.T) {
	var throttledOnce atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/:f:/g/share":
			http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "ok", Path: "/", Secure: true})
			http.Redirect(w, r, "/personal/site/_layouts/15/onedrive.aspx?id="+url.QueryEscape("/personal/site/Documents/资料"), 302)
		case strings.HasSuffix(r.URL.Path, "onedrive.aspx"):
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<script>var _spPageContextInfo={"listUrl":"/personal/site/Documents"};</script>`)
		case strings.HasSuffix(r.URL.Path, "/graphql"):
			if throttledOnce.CompareAndSwap(false, true) {
				target := time.Now().UTC().Truncate(time.Second).Add(1 * time.Second)
				if !target.After(time.Now()) {
					target = target.Add(time.Second)
				}
				w.Header().Set("Retry-After", target.Format(http.TimeFormat))
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			hash := quickxorhash.Sum([]byte("hello"))
			qx := base64.StdEncoding.EncodeToString(hash[:])
			row := map[string]any{
				"UniqueId":        "{file-qx}",
				"FileLeafRef":     "a.txt",
				"FSObjType":       "0",
				"File_x0020_Size": "5",
				"Modified.":       "2026-01-01T00:00:00Z",
				".ctag":           "v1",
				".spItemUrl":      srv.URL + "/meta/file-qx",
				"QuickXorHash":    qx,
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"legacy": map[string]any{
						"renderListDataAsStream": map[string]any{
							"ListData":     map[string]any{"Row": []any{row}, "NextHref": ""},
							"ViewMetadata": map[string]string{"ListViewXml": "<View/>"},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Link: cloud.Link{ID: "test", URL: srv.URL + "/:f:/g/share", Provider: cloud.OneDrive}}
	folder, err := c.Scan(context.Background())
	if err != nil || len(folder.Nodes) != 1 {
		t.Fatalf("expected Scan to wait out short Retry-After inline: nodes=%d err=%v", len(folder.Nodes), err)
	}
	expectedHash := quickxorhash.Sum([]byte("hello"))
	if folder.Nodes[0].Hash != base64.StdEncoding.EncodeToString(expectedHash[:]) {
		t.Fatalf("expected QuickXorHash on Node.Hash, got %q", folder.Nodes[0].Hash)
	}
}
