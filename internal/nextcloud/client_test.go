// SPDX-License-Identifier: AGPL-3.0-only
package nextcloud

import (
	"bytes"
	"context"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNextcloudLinks(t *testing.T) {
	a, err := ParseShareLink("https://cloud.example.com/s/AbCdEf123456")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseShareLink("https://cloud.example.com/index.php/s/AbCdEf123456/")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || a.CanonicalKey != b.CanonicalKey {
		t.Fatalf("/s/ and /index.php/s/ should normalize identically: %+v vs %+v", a, b)
	}
	if a.WebDAVURL != "https://cloud.example.com/public.php/webdav" || a.Token != "AbCdEf123456" {
		t.Fatalf("unexpected WebDAV derivation: %+v", a)
	}

	sub, err := ParseShareLink("https://cloud.example.com/nc/index.php/s/Token12345?path=%2FPhotos")
	if err != nil {
		t.Fatal(err)
	}
	if sub.WebDAVURL != "https://cloud.example.com/nc/public.php/webdav/Photos" {
		t.Fatalf("unexpected subpath WebDAV URL: %s", sub.WebDAVURL)
	}

	for _, bad := range []string{
		"https://cloud.example.com/s/short",
		"https://cloud.example.com/s/page.html",
		"https://mega.nz/s/AbCdEf123456",
		"https://drive.google.com/s/AbCdEf123456",
	} {
		if _, err := ParseShareLink(bad); err == nil {
			t.Fatalf("accepted invalid nextcloud link: %s", bad)
		}
	}
}

func TestNextcloudScanPasswordSubtreeAndDownload(t *testing.T) {
	payload := bytes.Repeat([]byte("nextcloud payload 测试\n"), 400)
	sharePass := "nc-secret"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "ShareTok12345" || p != sharePass {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			switch r.URL.Path {
			case "/public.php/webdav/":
				fmt.Fprintf(w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/public.php/webdav/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/public.php/webdav/Docs/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/public.php/webdav/root.txt</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>%d</d:getcontentlength><d:getetag>"nc-etag-1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`, len(payload))
			case "/public.php/webdav/Docs/":
				fmt.Fprintf(w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/public.php/webdav/Docs/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/public.php/webdav/Docs/guide.pdf</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>%d</d:getcontentlength><d:getetag>"nc-etag-2"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`, len(payload))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodGet:
			if r.URL.Path != "/public.php/webdav/Docs/guide.pdf" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `"nc-etag-2"`)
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

	shareURL := srv.URL + "/index.php/s/ShareTok12345"

	// Missing password
	cNoPass, err := NewClient(cloud.ClientConfig{Link: cloud.Link{URL: shareURL, Provider: cloud.ProviderNextcloud}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cNoPass.Scan(context.Background()); err == nil || !strings.Contains(err.Error(), "需要密码") {
		t.Fatalf("expected password-required Chinese error, got %v", err)
	} else if kind, _, _ := cloud.Failure(err); kind != "auth" {
		t.Fatalf("expected auth error kind, got %s", kind)
	}

	// Wrong password
	cWrong, _ := NewClient(cloud.ClientConfig{Link: cloud.Link{URL: shareURL, Provider: cloud.ProviderNextcloud}, Password: "bad"})
	if _, err := cWrong.Scan(context.Background()); err == nil || !strings.Contains(err.Error(), "密码不正确") {
		t.Fatalf("expected wrong-password Chinese error, got %v", err)
	}

	// Valid password
	c, err := NewClient(cloud.ClientConfig{Link: cloud.Link{URL: shareURL, Provider: cloud.ProviderNextcloud}, Password: sharePass})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := c.Scan(context.Background())
	if err != nil || len(folder.Nodes) != 3 {
		t.Fatalf("Nextcloud scan failed: nodes=%d err=%v", len(folder.Nodes), err)
	}

	var guide cloud.Node
	var docsID string
	for _, n := range folder.Nodes {
		if n.Path == "Docs" {
			docsID = n.ID
			if !strings.Contains(n.URL, "/s/ShareTok12345?path=%2FDocs") {
				t.Fatalf("unexpected folder share URL: %s", n.URL)
			}
		}
		if n.Path == "Docs/guide.pdf" {
			guide = n
		}
	}
	if guide.ID == "" || !strings.Contains(guide.URL, "openfile=guide.pdf") {
		t.Fatalf("unexpected file node: %+v", guide)
	}

	// Subtree scan
	sub, err := c.ScanSubtree(context.Background(), docsID, "Docs")
	if err != nil || len(sub.Nodes) != 1 || sub.Nodes[0].Path != "Docs/guide.pdf" {
		t.Fatalf("Nextcloud ScanSubtree failed: %+v %v", sub, err)
	}

	// Resumable download
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "guide.part"), payload[:100], 0600)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := c.Download(context.Background(), guide, root, "guide.part", nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "guide.part"))
	if !bytes.Equal(got, payload) {
		t.Fatal("Nextcloud downloaded content mismatch")
	}
}
