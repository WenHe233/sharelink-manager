// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func TestProvidersRegistryExposesAllSevenProviders(t *testing.T) {
	list := Providers()
	if len(list) != 7 {
		t.Fatalf("expected 7 providers, got %d: %+v", len(list), list)
	}
	seen := map[string]ProviderInfo{}
	for _, p := range list {
		seen[p.ID] = p
		if p.DisplayName == "" || len(p.Hints) == 0 {
			t.Fatalf("provider %s missing metadata: %+v", p.ID, p)
		}
	}
	for _, id := range []string{
		cloud.ProviderMEGA,
		cloud.ProviderOneDrive,
		cloud.ProviderOneDrivePersonal,
		cloud.ProviderGDrive,
		cloud.ProviderNextcloud,
		cloud.ProviderOpenList,
		cloud.ProviderWebDAV,
	} {
		if _, ok := seen[id]; !ok {
			t.Fatalf("missing provider %s", id)
		}
	}
	if !seen[cloud.ProviderOneDrive].SupportsPassword || !seen[cloud.ProviderNextcloud].SupportsPassword {
		t.Fatal("expected password support on OneDrive and Nextcloud")
	}
	if !seen[cloud.ProviderGDrive].SupportsAPIKey {
		t.Fatal("expected API key support on GDrive")
	}
}

func TestSmartFreeTextExtractionAndPasswords(t *testing.T) {
	messy := `
欢迎下载本期资料！
1. 【MEGA合集】链接：https://mega.nz/folder/abcd1234#AAAAAAAAAAAAAAAAAAAAAA，请尽快保存！
2. [OneDrive课程](https://contoso-my.sharepoint.com/:f:/g/personal/u/Eabc123?e=tok1) 提取码：pass999）
3. Nextcloud 分享：https://cloud.example.org/s/tokXYZ。
密码：ncSecret!
4. 另一个：https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUvWxYz；pwd=ignored_for_gdrive
`
	cands := extractImportCandidates(messy)
	if len(cands) != 4 {
		t.Fatalf("expected 4 candidates, got %d: %+v", len(cands), cands)
	}
	if cands[0].rawURL != "https://mega.nz/folder/abcd1234#AAAAAAAAAAAAAAAAAAAAAA" {
		t.Fatalf("cand 0 punctuation not stripped: %q", cands[0].rawURL)
	}
	if cands[1].rawURL != "https://contoso-my.sharepoint.com/:f:/g/personal/u/Eabc123?e=tok1" || cands[1].password != "pass999" {
		t.Fatalf("cand 1 mismatch: %+v", cands[1])
	}
	if cands[2].rawURL != "https://cloud.example.org/s/tokXYZ" || cands[2].password != "ncSecret!" {
		t.Fatalf("cand 2 next-line password mismatch: %+v", cands[2])
	}
	if cands[3].rawURL != "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUvWxYz" {
		t.Fatalf("cand 3 mismatch: %+v", cands[3])
	}
}

func TestImportWithOptionsPasswordImmediateScanAndCanonicalDedup(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI password protection requires Windows")
	}
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var seenPassword atomic.Value
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		seenPassword.Store(cfg.Password)
		return fakeProvider{folder: cloud.Folder{ID: "root", Name: "加密分享", Nodes: []cloud.Node{
			{ID: "f1", Parent: "root", Name: "ok.txt", Path: "ok.txt", Size: 10, Version: "v1"},
		}}}, nil
	}

	res, err := s.ImportWithOptions(
		"分享给你：https://contoso-my.sharepoint.com/:f:/g/personal/u/Eabc123?e=tokenA&csf=1，密码：mySecret42！",
		"", "",
	)
	if err != nil || res.Added != 1 || len(res.Errors) != 0 {
		t.Fatalf("import failed: %+v %v", res, err)
	}
	id := res.AddedIDs[0]
	await(t, func() bool { src, _ := s.store.Source(id); return src.Status == "ready" })
	if got, _ := seenPassword.Load().(string); got != "mySecret42" {
		t.Fatalf("expected inline password on first scan, got %q", got)
	}

	// Re-importing same share with different tracking params or token should dedup via canonical_key!
	dupRes, err := s.ImportWithOptions(
		"https://contoso-my.sharepoint.com/:f:/g/personal/u/Eabc123?e=tokenA&web=1",
		"", "",
	)
	if err != nil || dupRes.Added != 0 || len(dupRes.Duplicates) != 1 {
		t.Fatalf("expected 1 duplicate, got %+v %v", dupRes, err)
	}
	dup := dupRes.Duplicates[0]
	if dup.ExistingSourceID != id || dup.ExistingSourceName != "加密分享" || !dup.TokenDiffers {
		t.Fatalf("unexpected duplicate metadata: %+v", dup)
	}

	// Explicit provider mode: plain http:// URL for webdav
	wdRes, err := s.ImportWithOptions("https://files.example.com/public/", cloud.ProviderWebDAV, "user:pass")
	if err != nil || wdRes.Added != 1 {
		t.Fatalf("explicit webdav import failed: %+v %v", wdRes, err)
	}
	wdSrc, _ := s.store.Source(wdRes.AddedIDs[0])
	if wdSrc.Provider != cloud.ProviderWebDAV || !wdSrc.HasPassword {
		t.Fatalf("explicit webdav source wrong: %+v", wdSrc)
	}
}

type fakeSubtreeProvider struct {
	subtreeCalls atomic.Int32
	fullCalls    atomic.Int32
	sub          cloud.ScanResult
}

func (f *fakeSubtreeProvider) Scan(ctx context.Context) (cloud.Folder, error) {
	f.fullCalls.Add(1)
	return cloud.Folder{ID: "root", Name: "root"}, nil
}
func (f *fakeSubtreeProvider) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	f.subtreeCalls.Add(1)
	if cloud.InlineRetryBudget(ctx) <= 0 {
		panic("inline retry budget not set on subtree scan")
	}
	return f.sub, nil
}
func (f *fakeSubtreeProvider) Download(context.Context, cloud.Node, *os.Root, string, cloud.Progress, ...cloud.DownloadOptions) (string, error) {
	return "", nil
}

func TestSubtreeScannerUsedForSubfolderWatch(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	subProv := &fakeSubtreeProvider{
		sub: cloud.ScanResult{
			ID:   "dir1",
			Name: "子目录",
			Nodes: []cloud.Node{
				{ID: "f1", Parent: "dir1", Name: "old.txt", Path: "子目录/old.txt", Size: 10, Version: "v1"},
				{ID: "f2", Parent: "dir1", Name: "new.txt", Path: "子目录/new.txt", Size: 25, Version: "v1"},
			},
		},
	}
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return subProv, nil
	}

	_, err = s.store.DB.Exec("INSERT INTO sources(id,name,url,root_id,status,added,provider,canonical_key,auto_scan) VALUES('od_sub','OD','https://contoso-my.sharepoint.com/:f:/g/personal/u/Sub','root','ready',1,'onedrive_share','od:sub',0)")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := s.store.Source("od_sub")
	initial := cloud.Folder{
		ID:   "root",
		Name: "OD",
		Nodes: []cloud.Node{
			{ID: "dir1", Parent: "root", Name: "子目录", Path: "子目录", Directory: true},
			{ID: "f1", Parent: "dir1", Name: "old.txt", Path: "子目录/old.txt", Size: 10, Version: "v1"},
			{ID: "other", Parent: "root", Name: "outside.txt", Path: "outside.txt", Size: 99, Version: "v1"},
		},
	}
	if _, _, _, err = s.store.ApplyScan(src, initial); err != nil {
		t.Fatal(err)
	}
	w, err := s.saveWatchLocked(Watch{
		SourceID:        src.ID,
		NodeID:          "dir1",
		DownloadDir:     t.TempDir(),
		IntervalMinutes: 5,
		Enabled:         true,
		IncludeExisting: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark initialized baseline
	s.mu.Lock()
	s.processWatchesLocked(src.ID, initial)
	s.mu.Unlock()

	w, _ = s.store.Watch(w.ID)
	if !w.Initialized {
		t.Fatalf("watch not initialized: %+v", w)
	}
	if err = s.triggerWatchScan(w); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool {
		jobs, _ := s.store.Downloads()
		cur, _ := s.store.Watch(w.ID)
		if cur.Error != "" {
			t.Fatalf("watch scan error: %s", cur.Error)
		}
		return len(jobs) == 1
	})
	if subProv.subtreeCalls.Load() != 1 || subProv.fullCalls.Load() != 0 {
		t.Fatalf("expected 1 subtree call and 0 full calls, got sub=%d full=%d", subProv.subtreeCalls.Load(), subProv.fullCalls.Load())
	}
	// Ensure unrelated outside.txt was NOT deleted by subtree scan!
	outside, _ := s.store.Search(SearchOptions{SourceID: src.ID, Query: "outside.txt"})
	if outside.Total != 1 {
		t.Fatalf("subtree scan deleted outside entry: %+v", outside)
	}
}

func TestSourceHealthStateMachineCancelRetryAndMeta(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	_, err = s.store.DB.Exec("INSERT INTO sources(id,name,url,added,provider,canonical_key,auto_scan) VALUES('src1','源1','https://mega.nz/folder/src1#AAAAAAAAAAAAAAAAAAAAAA',1,'mega','mega:src1',1),('src2','源2','https://mega.nz/folder/src2#AAAAAAAAAAAAAAAAAAAAAA',2,'mega','mega:src2',0)")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Permanent auth/missing failure pauses periodic auto-scan
	var attempts atomic.Int32
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		attempts.Add(1)
		return fakeProvider{err: &cloud.TransferError{Kind: "missing", Message: "分享已失效"}}, nil
	}
	if err = s.Scan("src1"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { src, _ := s.store.Source("src1"); return src.Status == "error" })
	src1, _ := s.store.Source("src1")
	if src1.FailureKind != "missing" || src1.ConsecutiveFailures != 1 || src1.NextAutoScanAt != -1 {
		t.Fatalf("permanent failure state wrong: %+v", src1)
	}
	// Set LastAttempt far in the past and run scanDue -> src1 must NOT auto-scan!
	_, _ = s.store.DB.Exec("UPDATE sources SET last_attempt=1 WHERE id='src1'")
	before := attempts.Load()
	s.scanDueWithSources(true)
	time.Sleep(50 * time.Millisecond)
	if attempts.Load() != before {
		t.Fatal("permanent failure source was auto-scanned")
	}

	// 2. RetryFailedSources resets health and rescans failed sources
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return fakeProvider{folder: cloud.Folder{ID: "r1", Name: "恢复成功"}}, nil
	}
	restarted, err := s.RetryFailedSources()
	if err != nil || restarted != 1 {
		t.Fatalf("RetryFailedSources=%d err=%v", restarted, err)
	}
	await(t, func() bool { src, _ := s.store.Source("src1"); return src.Status == "ready" })
	src1, _ = s.store.Source("src1")
	if src1.FailureKind != "" || src1.ConsecutiveFailures != 0 || src1.NextAutoScanAt != 0 {
		t.Fatalf("health state not cleared after recovery: %+v", src1)
	}

	// 3. CancelScan cancels an in-flight scan and restores status cleanly
	blockCh := make(chan struct{})
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return cancelableProvider{blockCh: blockCh}, nil
	}
	if err = s.Scan("src1"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { src, _ := s.store.Source("src1"); return src.Status == "scanning" })
	if err = s.CancelScan("src1"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { src, _ := s.store.Source("src1"); return src.Status == "ready" })

	// 4. UpdateSourceMeta persists tags/notes/pinned and sorts pinned sources first
	if err = s.UpdateSourceMeta("src2", []string{"电影", " 电影 ", "收藏"}, "我的备注", true); err != nil {
		t.Fatal(err)
	}
	sources, err := s.store.Sources()
	if err != nil || len(sources) != 2 || sources[0].ID != "src2" || !sources[0].Pinned || sources[0].Notes != "我的备注" || len(sources[0].Tags) != 2 {
		t.Fatalf("UpdateSourceMeta or pinned sort failed: %+v %v", sources, err)
	}
}

type cancelableProvider struct {
	blockCh chan struct{}
}

func (c cancelableProvider) Scan(ctx context.Context) (cloud.Folder, error) {
	select {
	case <-ctx.Done():
		return cloud.Folder{}, ctx.Err()
	case <-c.blockCh:
		return cloud.Folder{ID: "r"}, nil
	}
}
func (c cancelableProvider) Download(context.Context, cloud.Node, *os.Root, string, cloud.Progress, ...cloud.DownloadOptions) (string, error) {
	return "", nil
}

func TestClientCacheReusesAndInvalidates(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	src := Source{ID: "od_cache1", Provider: cloud.ProviderOneDrive, URL: "https://contoso-my.sharepoint.com/:f:/g/personal/u/Cache"}
	c1, err := s.provider(src, "")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.provider(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatal("expected cached provider client instance to be reused")
	}

	s.invalidateClientCache(src.ID)
	c3, err := s.provider(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if c3 == c1 {
		t.Fatal("expected new client instance after invalidation")
	}
	if !strings.Contains(Providers()[0].DisplayName, "MEGA") {
		// Sanity check provider priority order
		t.Logf("first provider: %s", Providers()[0].DisplayName)
	}
}
