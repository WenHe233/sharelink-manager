// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func TestEnhancedSearchFiltersDownloadStatusAndPagination(t *testing.T) {
	s, source1, _ := watchService(t)
	_, err := s.store.DB.Exec("INSERT INTO sources(id,name,url,added,provider,canonical_key,tags) VALUES('od_src2','OD库','https://contoso-my.sharepoint.com/:f:/g/personal/u/S2',2,'onedrive_share','od:s2','[\"电影\",\"高清\"]')")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateSourceMeta(source1.ID, []string{"学习"}, "笔记", false); err != nil {
		t.Fatal(err)
	}
	source2, _ := s.store.Source("od_src2")

	if _, _, _, err = s.store.ApplyScan(source1, cloud.Folder{
		ID: "root1", Name: "源1",
		Nodes: []cloud.Node{
			{ID: "f1", Parent: "root1", Name: "Go教程.pdf", Path: "Go教程.pdf", Size: 5000, Modified: 100, Key: "k1", Version: "v1"},
			{ID: "f2", Parent: "root1", Name: "Go草稿.txt", Path: "Go草稿.txt", Size: 200, Modified: 200, Key: "k2", Version: "v1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.store.ApplyScan(source2, cloud.Folder{
		ID: "root2", Name: "源2",
		Nodes: []cloud.Node{
			{ID: "v1", Parent: "root2", Name: "电影.mkv", Path: "电影.mkv", Size: 100000, Modified: 300, Hash: "h_movie", Version: "v1"},
			{ID: "v2", Parent: "root2", Name: "预告.mp4", Path: "预告.mp4", Size: 15000, Modified: 400, Hash: "h_trailer", Version: "v1"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Mark f1 completed in downloads, v1 paused
	_, _ = s.store.DB.Exec(`INSERT INTO downloads(`+downloadColumns+`,target_path) VALUES
('dl1',?, '源1','f1','Go教程.pdf','Go教程.pdf','C:\dl','Go教程.pdf','.p1',5000,5000,'completed','',10,100,'k1','root1','mega','','','v1','','SHA','Go教程.pdf'),
('dl2','od_src2','OD库','v1','电影.mkv','电影.mkv','C:\dl','电影.mkv','.p2',100000,1000,'paused','',20,200,'','root2','onedrive_share','','','v1','','','电影.mkv')`, source1.ID)

	// 1. Ext + Exclude
	res, err := s.Search(SearchOptions{Ext: "pdf,txt", Exclude: "草稿"})
	if err != nil || res.Total != 1 || res.Entries[0].NodeID != "f1" {
		t.Fatalf("Ext/Exclude search failed: %+v %v", res, err)
	}
	if res.Entries[0].DownloadStatus != "completed" || res.Entries[0].DownloadID != "dl1" {
		t.Fatalf("DownloadStatus not attached: %+v", res.Entries[0])
	}

	// 2. Provider + Tag + MinSize/MaxSize
	res, err = s.Search(SearchOptions{Provider: "onedrive_share", Tag: "高清", MinSize: 10000, MaxSize: 50000})
	if err != nil || res.Total != 1 || res.Entries[0].NodeID != "v2" {
		t.Fatalf("Provider/Tag/Size search failed: %+v %v", res, err)
	}

	// 3. OnlyUndownloaded excludes f1
	res, err = s.Search(SearchOptions{SourceID: source1.ID, OnlyUndownloaded: true})
	if err != nil || res.Total != 1 || res.Entries[0].NodeID != "f2" {
		t.Fatalf("OnlyUndownloaded failed: %+v %v", res, err)
	}

	// 4. RecentDays + Sort: "changed"
	_, _ = s.store.DB.Exec("UPDATE entries SET first_seen=?, changed=50 WHERE node_id='f2'", time.Now().AddDate(0, 0, -30).Unix())
	_, _ = s.store.DB.Exec("UPDATE entries SET changed=? WHERE node_id='v2'", time.Now().Unix()+1000)
	res, err = s.Search(SearchOptions{RecentDays: 7, Sort: "changed"})
	if err != nil || res.Total != 3 || res.Entries[0].NodeID != "v2" {
		t.Fatalf("RecentDays/changed sort failed: %+v %v", res, err)
	}

	// 5. Paginated ListDownloads & ListActivities
	dlPage, err := s.ListDownloads(DownloadFilter{Status: "active", Limit: 10})
	if err != nil || dlPage.Total != 1 || dlPage.Active != 1 || dlPage.Completed != 1 || dlPage.Items[0].ID != "dl2" {
		t.Fatalf("ListDownloads failed: %+v %v", dlPage, err)
	}
	_ = s.store.ActivityWithDownload(source1.ID, "源1", "dl1", "download", "下载完成：Go教程.pdf")
	actPage, err := s.ListActivities(ActivityFilter{Kind: "download", Query: "Go教程"})
	if err != nil || actPage.Total != 1 || actPage.Items[0].DownloadID != "dl1" {
		t.Fatalf("ListActivities failed: %+v %v", actPage, err)
	}
}

func TestFindDuplicatesHashAndNameSize(t *testing.T) {
	s := testStore(t)
	src1 := addSource(t, s, "dup_src1")
	src2 := addSource(t, s, "dup_src2")

	if _, _, _, err := s.ApplyScan(src1, cloud.Folder{
		ID: "r1", Name: "S1",
		Nodes: []cloud.Node{
			{ID: "a1", Parent: "r1", Name: "same_hash_1.bin", Path: "same_hash_1.bin", Size: 2048, Hash: "HASH_XYZ", Key: "k"},
			{ID: "b1", Parent: "r1", Name: "Photo.JPG", Path: "Photo.JPG", Size: 4096, Key: "k"},
			{ID: "tiny1", Parent: "r1", Name: "tiny.txt", Path: "tiny.txt", Size: 10, Key: "k"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ApplyScan(src2, cloud.Folder{
		ID: "r2", Name: "S2",
		Nodes: []cloud.Node{
			{ID: "a2", Parent: "r2", Name: "renamed_copy.bin", Path: "renamed_copy.bin", Size: 2048, Hash: "HASH_XYZ", Key: "k"},
			{ID: "b2", Parent: "r2", Name: "photo.jpg", Path: "photo.jpg", Size: 4096, Key: "k"},
			{ID: "tiny2", Parent: "r2", Name: "tiny.txt", Path: "tiny.txt", Size: 10, Key: "k"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	groups, err := s.FindDuplicates(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 duplicate groups (tiny filtered out), got %d: %+v", len(groups), groups)
	}
	// Sorted by WastedSize DESC -> 4096 (name_size) first, 2048 (hash) second
	if groups[0].MatchKind != "name_size" || groups[0].WastedSize != 4096 || len(groups[0].Entries) != 2 {
		t.Fatalf("group 0 wrong: %+v", groups[0])
	}
	if groups[1].MatchKind != "hash" || groups[1].Hash != "HASH_XYZ" || groups[1].WastedSize != 2048 || len(groups[1].Entries) != 2 {
		t.Fatalf("group 1 wrong: %+v", groups[1])
	}
}

func TestBackupExportImportVacuumIntoAndTestProxy(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Setup source with password, tags, notes, pinned + watch + sensitive settings
	_, err = s.store.DB.Exec(`INSERT INTO sources(id,name,url,root_id,status,added,provider,password,canonical_key,tags,notes,pinned)
VALUES('abcdefgh','我的分享','https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA','root0','ready',1,'mega','SECRET_CIPHERTEXT','mega:abcdefgh','["收藏"]','备注信息',1)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.saveWatchLocked(Watch{
		Name:            "监控备份",
		SourceID:        "abcdefgh",
		NodeID:          "root0",
		DownloadDir:     t.TempDir(),
		IntervalMinutes: 30,
		Enabled:         false,
		Pattern:         "pdf",
		ExcludePattern:  "tmp",
		Categories:      []string{"document"},
	}); err != nil {
		t.Fatal(err)
	}

	settings := defaultSettings()
	settings.DownloadDir = t.TempDir()
	settings.Density = "comfortable"
	settings.GoogleDriveAPIKey = "AIzaSecretKey123"
	if runtime.GOOS == "windows" {
		settings.ProxyURL = "http://bob:topsecret@127.0.0.1:7890"
	}
	if err = s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	exported, err := s.ExportBackupJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(exported, "SECRET_CIPHERTEXT") || strings.Contains(exported, "topsecret") || strings.Contains(exported, "AIzaSecretKey123") {
		t.Fatalf("backup JSON leaked sensitive secrets: %s", exported)
	}

	// Import into a brand new Service
	s2, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	s2.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return fakeProvider{folder: cloud.Folder{ID: "root0", Name: "我的分享"}}, nil
	}

	impRes, err := s2.ImportBackupJSON(exported)
	if err != nil {
		t.Fatal(err)
	}
	if impRes.SourcesAdded != 1 || impRes.WatchesAdded != 1 || !impRes.SettingsApplied {
		t.Fatalf("unexpected import result: %+v", impRes)
	}
	src2, err := s2.store.Source("abcdefgh")
	if err != nil || !src2.Pinned || src2.Notes != "备注信息" || len(src2.Tags) != 1 || src2.Tags[0] != "收藏" {
		t.Fatalf("restored source metadata mismatch: %+v %v", src2, err)
	}
	wList, _ := s2.store.Watches()
	if len(wList) != 1 || wList[0].ExcludePattern != "tmp" || len(wList[0].Categories) != 1 {
		t.Fatalf("restored watch mismatch: %+v", wList)
	}
	set2, _ := s2.GetSettings()
	if set2.Density != "comfortable" {
		t.Fatalf("restored settings mismatch: %+v", set2)
	}

	// BackupDatabase via VACUUM INTO
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err = s.BackupDatabase(backupPath); err != nil {
		t.Fatalf("BackupDatabase failed: %v", err)
	}
	backupDB, err := sql.Open("sqlite", backupPath)
	if err != nil {
		t.Fatal(err)
	}
	var srcCount int
	if err = backupDB.QueryRow("SELECT count(*) FROM sources").Scan(&srcCount); err != nil || srcCount != 1 {
		backupDB.Close()
		t.Fatalf("VACUUM INTO backup verification failed: count=%d err=%v", srcCount, err)
	}
	backupDB.Close()

	// Refuse overwriting live library.db
	if err = s.BackupDatabase(filepath.Join(s.store.Dir, "library.db")); err == nil {
		t.Fatal("BackupDatabase allowed overwriting live library.db")
	}

	// TestProxy against local httptest server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	s.proxyTestURL = ts.URL
	proxyRes, err := s.TestProxy("")
	if err != nil || !proxyRes.OK || proxyRes.Status != 204 {
		t.Fatalf("TestProxy failed: %+v %v", proxyRes, err)
	}
	if _, err = s.TestProxy("ftp://invalid"); err == nil {
		t.Fatal("TestProxy accepted invalid scheme")
	}
}
