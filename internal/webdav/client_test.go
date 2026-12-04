// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"bytes"
	"context"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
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

func TestParseWebDAVLinks(t *testing.T) {
	p1, err := ParseLink("webdavs://dav.example.com/public/books/")
	if err != nil || p1.URL != "https://dav.example.com/public/books" || p1.Provider != cloud.ProviderWebDAV {
		t.Fatalf("ParseLink webdavs failed: %+v %v", p1, err)
	}
	p2, err := ParseExplicitLink("https://dav.example.com/public/books")
	if err != nil || p2.ID != p1.ID || p2.CanonicalKey != p1.CanonicalKey {
		t.Fatalf("explicit HTTPS link ID/CanonicalKey diverged from webdavs://: %+v vs %+v", p2, p1)
	}
	p3, err := ParseLink("webdav://alice:secret@192.168.1.5:8080/share/")
	if err != nil || p3.URL != "http://192.168.1.5:8080/share" || p3.Password != "alice:secret" {
		t.Fatalf("embedded credentials handling failed: %+v %v", p3, err)
	}
	// Plain HTTPS must not match auto-detect ParseLink.
	if _, err := ParseLink("https://dav.example.com/public/books"); err == nil {
		t.Fatal("auto-detect ParseLink should not claim arbitrary https:// URLs")
	}
}

func TestWebDAVScanSubtreeDownloadAndAuth(t *testing.T) {
	payload := bytes.Repeat([]byte("webdav file content 中文\n"), 500)
	var throttledOnce atomic.Bool
	var authUser, authPass string
	var requireAuth atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requireAuth.Load() {
			u, p, ok := r.BasicAuth()
			if !ok || u != authUser || p != authPass {
				w.Header().Set("WWW-Authenticate", `Basic realm="WebDAV"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		switch r.Method {
		case "PROPFIND":
			if r.URL.Path == "/dav/" && throttledOnce.CompareAndSwap(false, true) {
				target := time.Now().UTC().Truncate(time.Second).Add(1 * time.Second)
				if !target.After(time.Now()) {
					target = target.Add(time.Second)
				}
				w.Header().Set("Retry-After", target.Format(http.TimeFormat))
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			switch r.URL.Path {
			case "/dav/":
				w.Header().Set("Content-Type", "application/xml; charset=utf-8")
				w.WriteHeader(http.StatusMultiStatus)
				fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/dav/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/%s/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype><D:getlastmodified>Mon, 02 Feb 2026 08:00:00 GMT</D:getlastmodified></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/forbidden/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/readme.txt</D:href>
    <D:propstat><D:prop><D:resourcetype/><D:getcontentlength>%d</D:getcontentlength><D:getetag>"etag-root-1"</D:getetag><D:getlastmodified>Mon, 02 Feb 2026 08:00:00 GMT</D:getlastmodified></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
</D:multistatus>`, url.PathEscape("子目录 #1"), len(payload))
			case "/dav/子目录 #1/":
				w.Header().Set("Content-Type", "application/xml; charset=utf-8")
				w.WriteHeader(http.StatusMultiStatus)
				fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/dav/%s/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/%s/%s</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>%d</d:getcontentlength><d:getetag>W/"etag-nested-1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`, url.PathEscape("子目录 #1"), url.PathEscape("子目录 #1"), url.PathEscape("手册.pdf"), len(payload))
			case "/dav/forbidden/":
				w.WriteHeader(http.StatusForbidden)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodGet:
			if r.URL.Path != "/dav/子目录 #1/手册.pdf" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `W/"etag-nested-1"`)
			var start, end int64
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err == nil {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	c, err := NewClientWithAuth(srv.URL+"/dav", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := c.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(folder.Nodes) != 4 || folder.Unreadable != 1 || len(folder.Issues) != 1 || folder.Issues[0].Kind != "read" {
		t.Fatalf("unexpected scan result: nodes=%d unreadable=%d issues=%+v", len(folder.Nodes), folder.Unreadable, folder.Issues)
	}

	// Subtree scan on "子目录 #1"
	sub, err := c.ScanSubtree(context.Background(), NodeIDForPath("子目录 #1"), "子目录 #1")
	if err != nil || len(sub.Nodes) != 1 || sub.Nodes[0].Path != "子目录 #1/手册.pdf" || sub.Nodes[0].Hash != "etag-nested-1" {
		t.Fatalf("unexpected subtree result: %+v %v", sub, err)
	}

	// Resumable download with verify progress
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.part"), payload[:123], 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var vDone, vTotal int64
	check, err := c.Download(context.Background(), sub.Nodes[0], root, "doc.part", nil, cloud.DownloadOptions{
		VerifyProgress: func(done, total int64) { vDone, vTotal = done, total },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "doc.part"))
	if !bytes.Equal(got, payload) || vDone != int64(len(payload)) || vTotal != int64(len(payload)) || !strings.Contains(check, "ETag") {
		t.Fatalf("download mismatch: vDone=%d vTotal=%d check=%q", vDone, vTotal, check)
	}

	// ETag change detection
	staleNode := sub.Nodes[0]
	staleNode.Hash = "different-etag"
	staleNode.RemoteData = `{"relPath":"子目录 #1/手册.pdf","etag":"different-etag"}`
	if _, err := c.Download(context.Background(), staleNode, root, "doc2.part", nil); err == nil {
		t.Fatal("expected ETag mismatch to fail with changed error")
	} else if kind, _, _ := cloud.Failure(err); kind != "changed" {
		t.Fatalf("expected changed kind, got %s (%v)", kind, err)
	}

	// Auth protection test ("user:pass" passed via Password field)
	authUser, authPass = "alice", "s3cret"
	requireAuth.Store(true)
	if _, err := c.Scan(context.Background()); err == nil {
		t.Fatal("expected 401 auth error without password")
	} else if kind, _, _ := cloud.Failure(err); kind != "auth" {
		t.Fatalf("expected auth kind, got %s (%v)", kind, err)
	}
	cAuth, err := NewClientWithAuth(srv.URL+"/dav", "", "alice:s3cret", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cAuth.Scan(context.Background()); err != nil {
		t.Fatalf("expected authenticated WebDAV scan to succeed: %v", err)
	}
}
