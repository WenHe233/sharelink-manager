package library

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/mega"
)

func await(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for task")
}

func TestServiceImportScanQueueDownloadAndFailureRecovery(t *testing.T) {
	plain := make([]byte, 151511)
	for i := range plain {
		plain[i] = byte(i % 255)
	}
	key, _ := base64.RawURLEncoding.DecodeString("AAAAAAAAAABnFCfbJFwAxwAAAAAAAAAAZxQn2yRcAMc")
	zero, _ := aes.NewCipher(make([]byte, 16))
	ciphertext := make([]byte, len(plain))
	cipher.NewCTR(zero, make([]byte, 16)).XORKeyStream(ciphertext, plain)
	pack := func(id, parent, name string, directory bool) map[string]any {
		k := append([]byte(nil), key...)
		kind := 0
		if directory {
			k = make([]byte, 16)
			kind = 1
		}
		attr, _ := json.Marshal(map[string]string{"n": name})
		attr = append([]byte("MEGA"), attr...)
		attr = append(attr, make([]byte, (16-len(attr)%16)%16)...)
		cipher.NewCBCEncrypter(zero, make([]byte, 16)).CryptBlocks(attr, attr)
		for i := 0; i < len(k); i += 16 {
			zero.Encrypt(k[i:i+16], k[i:i+16])
		}
		return map[string]any{"h": id, "p": parent, "t": kind, "s": len(plain), "ts": 1234, "a": base64.RawURLEncoding.EncodeToString(attr), "k": "root0000:" + base64.RawURLEncoding.EncodeToString(k)}
	}
	nodes := []map[string]any{pack("root0000", "external", "测试分享", true), pack("folder01", "root0000", "中文目录", true), pack("file0001", "folder01", "校验数据.bin", false)}
	var scanFail atomic.Bool
	var quota atomic.Bool
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var request []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&request)
			if request[0]["a"] == "f" {
				if scanFail.Load() {
					_, _ = w.Write([]byte("[-9]"))
					return
				}
				_ = json.NewEncoder(w).Encode([]any{map[string]any{"f": nodes}})
			} else {
				_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": server.URL + "/data", "s": len(plain)}})
			}
			return
		}
		if quota.Load() {
			w.WriteHeader(509)
			return
		}
		var start, end int
		_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/data/"), "%d-%d", &start, &end)
		_, _ = w.Write(ciphertext[start : end+1])
	}))
	defer server.Close()
	s, err := newService(t.TempDir(), func(proxy string) (*mega.Client, error) {
		c, err := mega.NewClient(proxy)
		if err == nil {
			c.HTTP = server.Client()
			c.Endpoint = server.URL
		}
		return c, err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	downloadDir := t.TempDir()
	if err = s.SaveSettings(Settings{RetryLimit: 5, DownloadDir: downloadDir, PathTemplate: "{provider}/{source_name}/{share_path}/{stem}{ext}", ScanHours: 0, Concurrent: 2, Theme: "light"}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Import("https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", "")
	if err != nil || result.Added != 1 {
		t.Fatal(result, err)
	}
	await(t, func() bool { source, _ := s.store.Source("abcdefgh"); return source.Status == "ready" })
	snap, _ := s.Snapshot()
	if snap.Stats.Files != 1 || snap.Sources[0].Name != "测试分享" {
		t.Fatal(snap)
	}
	entries, _ := s.Search(SearchOptions{Category: "folder"})
	quota.Store(true)
	queued, err := s.Queue([]int64{entries.Entries[0].ID})
	if err != nil || queued.Added != 1 {
		t.Fatal(queued, err)
	}
	await(t, func() bool { jobs, _ := s.store.Downloads(); return len(jobs) == 1 && jobs[0].Status == "failed" })
	jobs, _ := s.store.Downloads()
	if !strings.Contains(jobs[0].Error, "配额") {
		t.Fatal(jobs[0].Error)
	}
	quota.Store(false)
	if err = s.DownloadAction(jobs[0].ID, "resume"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { job, _ := s.store.Download(jobs[0].ID); return job.Status == "completed" })
	jobs, _ = s.store.Downloads()
	data, err := os.ReadFile(filepath.Join(jobs[0].Directory, jobs[0].RelativePath))
	if err != nil || !bytes.Equal(data, plain) {
		t.Fatal("completed file differs", err)
	}
	if !strings.Contains(jobs[0].RelativePath, "中文目录"+string(filepath.Separator)) {
		t.Fatal("folder structure changed")
	}
	if filepath.ToSlash(jobs[0].RelativePath) != "MEGA/测试分享/中文目录/校验数据.bin" {
		t.Fatal("completed transfer did not use the custom path", jobs[0].RelativePath)
	}
	scanFail.Store(true)
	if err = s.Scan("abcdefgh"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { source, _ := s.store.Source("abcdefgh"); return source.Status == "error" })
	found, _ := s.Search(SearchOptions{Query: "校验"})
	if found.Total != 1 {
		t.Fatal("failed scan deleted cached index")
	}
	if err = s.RemoveSource("abcdefgh"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(jobs[0].Directory, jobs[0].RelativePath)); err != nil {
		t.Fatal("source removal affected downloaded file")
	}
}

func TestPublishNeverOverwritesExistingFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, _ := root.Create("partial")
	f.WriteString("new")
	f.Close()
	f, _ = root.Create("existing")
	f.WriteString("keep")
	f.Close()
	if err = publishDownload(context.Background(), root, "partial", "existing"); err == nil {
		t.Fatal("overwrote existing destination")
	}
	data, _ := root.ReadFile("existing")
	if string(data) != "keep" {
		t.Fatal("existing bytes changed")
	}
	if err = publishDownload(context.Background(), root, "partial", "new"); err != nil {
		t.Fatal(err)
	}
	data, _ = root.ReadFile("new")
	if string(data) != "new" {
		t.Fatal("publish mismatch")
	}
}

func TestRemovedScanCannotOverwriteReimport(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "abcdefgh")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old := &scanRun{cancel: cancel}
	current := &scanRun{cancel: cancel}
	service := &Service{store: s, ctx: ctx, scans: map[string]*scanRun{source.ID: current}}
	service.finishScan(old, source, sampleFolder(), nil)
	result, _ := s.Search(SearchOptions{})
	if result.Total != 0 || service.scans[source.ID] != current {
		t.Fatal("obsolete scan updated reimported source")
	}
}
