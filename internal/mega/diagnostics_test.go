package mega

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestUnreadableNodeLocationsUseKnownAncestors(t *testing.T) {
	share := make([]byte, 16)
	nodes := []map[string]any{encryptedNode("rootnode", "external", "来源", true, share), encryptedNode("known001", "rootnode", "层级目录", true, share), encryptedNode("broken01", "known001", "隐藏目录", true, share), encryptedNode("broken02", "broken01", "隐藏文件", false, share), encryptedNode("child001", "broken01", "可解密后代.pdf", false, share)}
	nodes[2]["a"] = "bad"
	nodes[3]["a"] = "bad"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"f": nodes}})
	}))
	defer server.Close()
	client, _ := NewClient("")
	client.Endpoint = server.URL
	link, _ := ParseLink("https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA")
	folder, err := client.Scan(context.Background(), link)
	if err != nil || folder.Unreadable != 3 || len(folder.Issues) != 2 {
		t.Fatalf("diagnostics %+v %v", folder, err)
	}
	for _, issue := range folder.Issues {
		if issue.LocationID != "known001" || !strings.HasPrefix(issue.ParentPath, "/层级目录") {
			t.Fatalf("wrong location %+v", issue)
		}
		if strings.Contains(issue.Path, "隐藏") {
			t.Fatal("guessed a name that could not be decrypted")
		}
	}
	nodes[2]["p"] = "broken02"
	if _, err = client.Scan(context.Background(), link); err == nil {
		t.Fatal("malformed unreadable hierarchy accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadErrorDiagnostics(t *testing.T) {
	client := &Client{
		HTTP: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: io.EOF}
			}),
		},
	}
	err := client.receiveRange(context.Background(), "https://storage-node.example.com/dl/secret-token-xyz", 0, 1023, io.Discard, nil, func(int64) {})
	if err == nil {
		t.Fatal("expected network error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "storage-node.example.com") || !strings.Contains(msg, "EOF") {
		t.Fatalf("expected host and EOF reason in %q", msg)
	}
	if strings.Contains(msg, "secret-token-xyz") {
		t.Fatalf("download error leaked secret URL path: %q", msg)
	}

	qErr := &QuotaError{RetryAfter: 120, Host: "storage-node.example.com"}
	if !strings.Contains(qErr.Error(), "storage-node.example.com") || !strings.Contains(qErr.Error(), "2 分钟") {
		t.Fatalf("unexpected quota error: %q", qErr.Error())
	}

	key := make([]byte, 32)
	key[24] = 0xAA
	key[25] = 0xBB
	if err := Verify(context.Background(), bytes.NewReader([]byte("hello world")), key, 11); err == nil || !strings.Contains(err.Error(), "MAC 预期") {
		t.Fatalf("expected detailed MAC diagnostic, got: %v", err)
	}
}
