package mega

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
