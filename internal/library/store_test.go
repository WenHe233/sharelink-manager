package library

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/mega"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func addSource(t *testing.T, s *Store, id string) Source {
	t.Helper()
	_, err := s.DB.Exec("INSERT INTO sources(id,name,url,added) VALUES(?,?,?,?)", id, "测试来源", "https://mega.nz/folder/"+id+"#AAAAAAAAAAAAAAAAAAAAAA", time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.Source(id)
	if err != nil {
		t.Fatal(err)
	}
	return source
}
func sampleFolder() mega.Folder {
	return mega.Folder{ID: "root0000", Name: "测试目录", Nodes: []mega.Node{{ID: "folder01", Parent: "root0000", Name: "学习资料", Path: "学习资料", Directory: true}, {ID: "file0001", Parent: "folder01", Name: "中文教程.pdf", Path: "学习资料/中文教程.pdf", Size: 1234, Key: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, {ID: "file0002", Parent: "root0000", Name: "HELLO world.zip", Path: "HELLO world.zip", Size: 3456, Key: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}}}
}

func TestIndexSearchRenameDeleteAndPersistence(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "abcdefgh")
	folder := sampleFolder()
	added, updated, removed, err := s.ApplyScan(source, folder)
	if err != nil || added != 3 || updated != 0 || removed != 0 {
		t.Fatalf("%d %d %d %v", added, updated, removed, err)
	}
	for _, query := range []string{"中文", "中文教程", "HELLO", "hello world", "学习 教程"} {
		r, err := s.Search(SearchOptions{Query: query})
		if err != nil || r.Total != 1 {
			t.Fatalf("query=%q total=%d err=%v", query, r.Total, err)
		}
	}
	for _, query := range []string{`%`, `' OR 1=1 --`, `" OR *`, `不存在`} {
		r, err := s.Search(SearchOptions{Query: query})
		if err != nil || r.Total != 0 {
			t.Fatalf("literal query=%q total=%d err=%v", query, r.Total, err)
		}
	}
	r, _ := s.Search(SearchOptions{Query: "中文"})
	original := r.Entries[0]
	if original.URL != "https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA/file/file0001" {
		t.Fatal(original.URL)
	}
	_, _ = s.DB.Exec("UPDATE entries SET first_seen=100 WHERE id=?", original.ID)
	folder.Nodes[1].Name = "更名教程.pdf"
	folder.Nodes[1].Path = "学习资料/更名教程.pdf"
	folder.Nodes = folder.Nodes[:2]
	added, updated, removed, err = s.ApplyScan(source, folder)
	if err != nil || added != 0 || updated != 1 || removed != 1 {
		t.Fatalf("%d %d %d %v", added, updated, removed, err)
	}
	r, _ = s.Search(SearchOptions{Query: "更名"})
	if r.Total != 1 || r.Entries[0].ID != original.ID || r.Entries[0].FirstSeen != 100 {
		t.Fatalf("identity/first seen lost: %+v", r)
	}
	r, _ = s.Search(SearchOptions{Query: "HELLO"})
	if r.Total != 0 {
		t.Fatal("FTS contains deleted file")
	}
	_, _ = s.DB.Exec("DELETE FROM sources WHERE id=?", source.ID)
	r, err = s.Search(SearchOptions{})
	if err != nil || r.Total != 0 {
		t.Fatal("cascade failed")
	}
}

func TestQueueRecursionDedupAndSafePaths(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "abcdefgh")
	folder := sampleFolder()
	folder.Nodes[1].Name = "../../CON.txt"
	folder.Nodes[1].Path = "学习资料/../../CON.txt"
	if _, _, _, err := s.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	downloadDir := t.TempDir()
	if err := s.SaveSettings(Settings{DownloadDir: downloadDir, Concurrent: 1, ScanHours: 0, Theme: "light"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := &Service{store: s, ctx: ctx, cancel: cancel, running: map[string]*transfer{}, scans: map[string]*scanRun{}, wakeup: make(chan struct{}, 1)}
	r, _ := s.Search(SearchOptions{Category: "folder"})
	selected := r.Entries[0]
	result, err := service.Queue([]int64{selected.ID, selected.ID})
	if err != nil || result.Added != 1 {
		t.Fatalf("queue %+v %v", result, err)
	}
	result, err = service.Queue([]int64{selected.ID})
	if err != nil || result.Skipped != 1 {
		t.Fatalf("dedup %+v %v", result, err)
	}
	jobs, _ := s.Downloads()
	if len(jobs) != 1 || !filepath.IsLocal(jobs[0].RelativePath) || strings.Contains(jobs[0].RelativePath, ".."+string(filepath.Separator)) {
		t.Fatalf("unsafe path %+v", jobs)
	}
	if err = service.DownloadAction(jobs[0].ID, "pause"); err != nil {
		t.Fatal(err)
	}
	if err = service.DownloadAction(jobs[0].ID, "resume"); err != nil {
		t.Fatal(err)
	}
	if err = service.DownloadAction(jobs[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err = service.DownloadAction(jobs[0].ID, "remove"); err != nil {
		t.Fatal(err)
	}
	jobs, _ = s.Downloads()
	if len(jobs) != 0 {
		t.Fatal("task not removed")
	}
}

func TestSafeName(t *testing.T) {
	for _, name := range []string{"..", ".", "CON", "con.txt", "LPT1", "a/b\\c", "a:b*?", "ending. ", "\x00x", "你好.pdf"} {
		safe := SafeName(name)
		if safe == "" || safe == "." || safe == ".." || strings.ContainsAny(safe, "/\\:*?\x00") {
			t.Fatalf("unsafe %q -> %q", name, safe)
		}
	}
}

func TestRestartPausesTasksAndKeepsSettings(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	settings := Settings{DownloadDir: t.TempDir(), ScanHours: 12, Concurrent: 3, ScanOnStartup: false, Theme: "dark"}
	if err = s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	_, err = s.DB.Exec(`INSERT INTO downloads(`+downloadColumns+`) VALUES('job','src','name','node','file','file',?,'file','.part',1,0,'downloading','',1,1,'key','folder','mega','','','key','','')`, settings.DownloadDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	actual, _ := s.Settings()
	settings.PathTemplate = DefaultPathTemplate
	settings.RetryLimit = 5
	settings.CloseBehavior = "ask"
	settings.Density = "compact"
	if actual != settings {
		t.Fatalf("settings changed: got=%+v want=%+v", actual, settings)
	}
	jobs, _ := s.Downloads()
	if len(jobs) != 1 || jobs[0].Status != "paused" {
		t.Fatalf("restart %+v", jobs)
	}
	if _, err = os.Stat(filepath.Join(dir, "library.db")); err != nil {
		t.Fatal(err)
	}
}

func TestPartialScanRetainsOldEntriesUntilComplete(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "abcdefgh")
	folder := sampleFolder()
	if _, _, _, err := s.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	partial := mega.Folder{ID: folder.ID, Name: folder.Name, Nodes: folder.Nodes[:1], Unreadable: 1, UnreadableIDs: []string{"file0001"}}
	_, _, removed, err := s.ApplyScan(source, partial)
	if err != nil || removed != 1 {
		t.Fatal(removed, err)
	}
	result, _ := s.Search(SearchOptions{})
	if result.Total != 2 {
		t.Fatal("partial scan removed cached nodes")
	}
	current, _ := s.Source(source.ID)
	if current.Status != "partial" || current.Files != 1 || current.Bytes != 1234 {
		t.Fatalf("partial stats %+v", current)
	}
	partial.Unreadable = 0
	partial.UnreadableIDs = nil
	_, _, removed, err = s.ApplyScan(current, partial)
	if err != nil || removed != 1 {
		t.Fatal(removed, err)
	}
	current, _ = s.Source(source.ID)
	if current.Status != "ready" || current.Error != "" || current.Files != 0 {
		t.Fatalf("recovery %+v", current)
	}
}

func TestSearchSortSizeOrdersFoldersByDescendantSize(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "sizesort")
	folder := mega.Folder{
		ID:   "root0000",
		Name: "根",
		Nodes: []mega.Node{
			{ID: "dir_small", Parent: "root0000", Name: "其他自制", Path: "其他自制", Directory: true},
			{ID: "dir_large", Parent: "root0000", Name: "成品", Path: "成品", Directory: true},
			{ID: "dir_mid", Parent: "root0000", Name: "换图", Path: "换图", Directory: true},
			{ID: "f_root", Parent: "root0000", Name: "大单文件.epub", Path: "大单文件.epub", Size: 5000, Key: "k"},
			{ID: "f_s1", Parent: "dir_small", Name: "a.epub", Path: "其他自制/a.epub", Size: 2000, Key: "k"},
			{ID: "f_l1", Parent: "dir_large", Name: "b.epub", Path: "成品/b.epub", Size: 10000, Key: "k"},
			{ID: "f_l2", Parent: "dir_large", Name: "c.epub", Path: "成品/c.epub", Size: 4000, Key: "k"},
			{ID: "f_m1", Parent: "dir_mid", Name: "d.epub", Path: "换图/d.epub", Size: 3500, Key: "k"},
		},
	}
	if _, _, _, err := s.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}

	res, err := s.Search(SearchOptions{SourceID: source.ID, ParentID: "root0000", Sort: "size"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 4 {
		t.Fatalf("expected 4 root entries, got %d", len(res.Entries))
	}
	wantDesc := []string{"dir_large", "f_root", "dir_mid", "dir_small"}
	for i, want := range wantDesc {
		if res.Entries[i].NodeID != want {
			t.Fatalf("sort=size pos %d: got %s (dir=%v size=%d descSize=%d), want %s",
				i, res.Entries[i].NodeID, res.Entries[i].Directory, res.Entries[i].Size, res.Entries[i].DescendantSize, want)
		}
	}

	resAsc, err := s.Search(SearchOptions{SourceID: source.ID, ParentID: "root0000", Sort: "size_asc"})
	if err != nil {
		t.Fatal(err)
	}
	wantAsc := []string{"dir_small", "dir_mid", "f_root", "dir_large"}
	for i, want := range wantAsc {
		if resAsc.Entries[i].NodeID != want {
			t.Fatalf("sort=size_asc pos %d: got %s, want %s", i, resAsc.Entries[i].NodeID, want)
		}
	}
}

func TestSubtreeSearchAndPreviewWatchAccuracyAndSpeed(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "bigtree1")

	// Build a 2,863-entry tree (460 folders + 2,403 files across 3 top-level branches).
	nodes := make([]mega.Node, 0, 2863)
	dir1Dirs := 0
	dir1Files := 0
	dir1EpubFiles := 0
	var dir1EpubBytes int64
	totalEpubFiles := 0
	var totalEpubBytes int64

	for f := 0; f < 460; f++ {
		id := fmt.Sprintf("dir_%03d", f)
		parent := "root0000"
		path := id
		if f >= 3 {
			branch := f % 3
			parent = fmt.Sprintf("dir_%03d", branch)
			path = parent + "/" + id
			if branch == 1 {
				dir1Dirs++
			}
		}
		nodes = append(nodes, mega.Node{ID: id, Parent: parent, Name: id, Path: path, Directory: true})
	}
	for i := 0; i < 2403; i++ {
		folderIdx := i % 460
		parent := fmt.Sprintf("dir_%03d", folderIdx)
		inDir1 := folderIdx == 1 || (folderIdx >= 3 && folderIdx%3 == 1)
		isEpub := i%2 == 0
		ext := ".txt"
		if isEpub {
			ext = ".epub"
		}
		name := fmt.Sprintf("book_%04d%s", i, ext)
		size := int64(1000 + i)
		path := parent + "/" + name
		if folderIdx >= 3 {
			path = fmt.Sprintf("dir_%03d/%s/%s", folderIdx%3, parent, name)
		}
		nodes = append(nodes, mega.Node{ID: fmt.Sprintf("file_%04d", i), Parent: parent, Name: name, Path: path, Size: size, Key: "k"})
		if isEpub {
			totalEpubFiles++
			totalEpubBytes += size
		}
		if inDir1 {
			dir1Files++
			if isEpub {
				dir1EpubFiles++
				dir1EpubBytes += size
			}
		}
	}
	if _, _, _, err := s.ApplyScan(source, mega.Folder{ID: "root0000", Name: "大库", Nodes: nodes}); err != nil {
		t.Fatal(err)
	}

	// 1. Root-node ScopeNodeID matches all entries cleanly and skips recursive CTE.
	t0 := time.Now()
	rootScoped, err := s.Search(SearchOptions{SourceID: source.ID, ScopeNodeID: "root0000", Ext: ".epub", Limit: 50})
	rootElapsed := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	rootUnscoped, err := s.Search(SearchOptions{SourceID: source.ID, Ext: ".epub", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if rootScoped.Total != int64(totalEpubFiles) || rootUnscoped.Total != int64(totalEpubFiles) {
		t.Fatalf("root search mismatch: scoped=%d unscoped=%d want=%d", rootScoped.Total, rootUnscoped.Total, totalEpubFiles)
	}

	// 2. Subfolder ScopeNodeID returns exact matching descendants (files + nested folders) quickly.
	t1 := time.Now()
	subAll, err := s.Search(SearchOptions{SourceID: source.ID, ScopeNodeID: "dir_001", Limit: 50})
	subAllElapsed := time.Since(t1)
	if err != nil {
		t.Fatal(err)
	}
	if subAll.Total != int64(dir1Dirs+dir1Files) {
		t.Fatalf("subfolder total=%d want=%d (dirs=%d files=%d)", subAll.Total, dir1Dirs+dir1Files, dir1Dirs, dir1Files)
	}
	for _, e := range subAll.Entries {
		if e.NodeID == "dir_001" {
			t.Fatal("ScopeNodeID itself must not appear in results")
		}
		if !strings.HasPrefix(e.Path, "dir_001/") {
			t.Fatalf("entry outside dir_001 leaked into results: %+v", e)
		}
	}

	t2 := time.Now()
	subEpub, err := s.Search(SearchOptions{SourceID: source.ID, ScopeNodeID: "dir_001", Ext: ".epub", Limit: 50})
	subEpubElapsed := time.Since(t2)
	if err != nil {
		t.Fatal(err)
	}
	if subEpub.Total != int64(dir1EpubFiles) {
		t.Fatalf("subfolder epub total=%d want=%d", subEpub.Total, dir1EpubFiles)
	}

	// 3. PreviewWatch at root (empty & root0000) and at subfolder dir_001.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := &Service{store: s, ctx: ctx, cancel: cancel, running: map[string]*transfer{}, scans: map[string]*scanRun{}, wakeup: make(chan struct{}, 1)}

	t3 := time.Now()
	rootPreview, err := svc.PreviewWatch(Watch{SourceID: source.ID, NodeID: "root0000", Pattern: ".epub", MatchTarget: "name"})
	rootPreviewElapsed := time.Since(t3)
	if err != nil {
		t.Fatal(err)
	}
	if rootPreview.Total != 2403 || rootPreview.MatchedCount != totalEpubFiles || rootPreview.MatchedBytes != totalEpubBytes {
		t.Fatalf("root preview mismatch: %+v want total=2403 matched=%d bytes=%d", rootPreview, totalEpubFiles, totalEpubBytes)
	}

	emptyNodePreview, err := svc.PreviewWatch(Watch{SourceID: source.ID, NodeID: "", Pattern: ".epub", MatchTarget: "name"})
	if err != nil {
		t.Fatal(err)
	}
	if emptyNodePreview.Total != 2403 || emptyNodePreview.MatchedCount != totalEpubFiles || emptyNodePreview.MatchedBytes != totalEpubBytes {
		t.Fatalf("empty node preview mismatch: %+v", emptyNodePreview)
	}

	t4 := time.Now()
	subPreview, err := svc.PreviewWatch(Watch{SourceID: source.ID, NodeID: "dir_001", Pattern: ".epub", MatchTarget: "name"})
	subPreviewElapsed := time.Since(t4)
	if err != nil {
		t.Fatal(err)
	}
	if subPreview.Total != dir1Files || subPreview.MatchedCount != dir1EpubFiles || subPreview.MatchedBytes != dir1EpubBytes {
		t.Fatalf("subfolder preview mismatch: %+v want total=%d matched=%d bytes=%d", subPreview, dir1Files, dir1EpubFiles, dir1EpubBytes)
	}

	t.Logf("2863-entry timings: rootSearch=%v subAll=%v subEpub=%v rootPreview=%v subPreview=%v",
		rootElapsed, subAllElapsed, subEpubElapsed, rootPreviewElapsed, subPreviewElapsed)
	for name, d := range map[string]time.Duration{
		"rootSearch":  rootElapsed,
		"subAll":      subAllElapsed,
		"subEpub":     subEpubElapsed,
		"rootPreview": rootPreviewElapsed,
		"subPreview":  subPreviewElapsed,
	} {
		if d > 250*time.Millisecond {
			t.Fatalf("%s took %v (>250ms regression threshold)", name, d)
		}
	}
}
