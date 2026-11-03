package library

import (
	"strings"
	"testing"

	"github.com/WenHe233/sharelink-manager/internal/mega"
)

func TestDirectoryNavigationAndScopedSearch(t *testing.T) {
	s := testStore(t)
	source := addSource(t, s, "abcdefgh")
	other := addSource(t, s, "ijklmnop")
	folder := sampleFolder()
	folder.Nodes = append(folder.Nodes, mega.Node{ID: "folder02", Parent: "folder01", Name: "下一级", Path: "学习资料/下一级", Directory: true}, mega.Node{ID: "file0003", Parent: "folder02", Name: "深层教程.pdf", Path: "学习资料/下一级/深层教程.pdf", Key: folder.Nodes[1].Key, Size: 42}, mega.Node{ID: "folder03", Parent: folder.ID, Name: "其他", Path: "其他", Directory: true}, mega.Node{ID: "file0004", Parent: "folder03", Name: "其他教程.pdf", Path: "其他/其他教程.pdf", Key: folder.Nodes[1].Key, Size: 84})
	if _, _, _, err := s.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ApplyScan(other, folder); err != nil {
		t.Fatal(err)
	}
	root, err := s.Search(SearchOptions{SourceID: source.ID, ParentID: folder.ID})
	if err != nil || root.Total != 3 {
		t.Fatalf("root mixed descendant entries: %+v %v", root, err)
	}
	direct, _ := s.Search(SearchOptions{SourceID: source.ID, ParentID: "folder01"})
	if direct.Total != 2 {
		t.Fatal(direct)
	}
	inside, err := s.Search(SearchOptions{SourceID: source.ID, ScopeNodeID: "folder01", Query: "教程"})
	if err != nil || inside.Total != 2 {
		t.Fatalf("scoped search %+v %v", inside, err)
	}
	for _, entry := range inside.Entries {
		if entry.SourceID != source.ID || entry.NodeID == "file0004" {
			t.Fatal("scope escaped its directory/source")
		}
	}
	if _, err = s.Search(SearchOptions{ScopeNodeID: "folder01"}); err == nil {
		t.Fatal("unscoped recursive search accepted")
	}
	path, err := s.DirectoryPath(source.ID, "folder02")
	if err != nil || len(path) != 3 || path[0].ID != folder.ID || path[1].ID != "folder01" || path[2].ID != "folder02" {
		t.Fatalf("breadcrumbs %+v %v", path, err)
	}
	service := &Service{store: s}
	dirs, err := service.ListDirectories(source.ID, folder.ID)
	if err != nil || len(dirs) != 2 {
		t.Fatal(dirs, err)
	}
	for _, dir := range dirs {
		if dir.ID == "folder01" && !dir.HasChildren {
			t.Fatal("missing expand arrow")
		}
		if dir.ID == "folder03" && dir.HasChildren {
			t.Fatal("leaf folder marked expandable")
		}
	}
	if _, err = s.DirectoryPath(source.ID, "file0001"); err == nil {
		t.Fatal("file accepted as directory")
	}
	if _, err = s.DirectoryPath(source.ID, "missing1"); err == nil {
		t.Fatal("missing folder accepted")
	}
	// MEGA permits sibling folders with the same name, so text paths alone cannot detect a move.
	folder.Nodes = append(folder.Nodes, mega.Node{ID: "folder04", Parent: folder.ID, Name: "学习资料", Path: "学习资料", Directory: true})
	for i := range folder.Nodes {
		if folder.Nodes[i].ID == "file0001" {
			folder.Nodes[i].Parent = "folder04"
		}
	}
	if _, _, _, err = s.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	moved, err := s.Search(SearchOptions{SourceID: source.ID, ParentID: "folder04"})
	if err != nil || moved.Total != 1 || moved.Entries[0].NodeID != "file0001" {
		t.Fatalf("move between identically named directories lost: %+v %v", moved, err)
	}
}

func TestDiagnosticLocationsPersistAndKeepIgnoredState(t *testing.T) {
	service, source, folder := watchService(t)
	folder.Unreadable = 1
	folder.UnreadableIDs = []string{"badnode1"}
	applyWatchScan(t, service, source, folder)
	_, _ = service.store.DB.Exec("UPDATE sources SET error_key='legacy:'||error,ignored_error='legacy:'||error WHERE id=?", source.ID)
	folder.Issues = []mega.NodeIssue{{NodeID: "badnode1", ParentID: "folder01", ParentPath: "/学习资料", Path: "/学习资料/名称无法解密（badnode1）", Directory: true, LocationID: "folder01"}}
	applyWatchScan(t, service, source, folder)
	current, err := service.store.Source(source.ID)
	if err != nil || len(current.Issues) != 1 || !strings.Contains(current.Error, "/学习资料") || !current.ErrorIgnored {
		t.Fatalf("diagnostic update: %+v %v", current, err)
	}
	reopened, err := OpenStore(service.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := reopened.Source(source.ID)
	reopened.Close()
	if err != nil || saved.Issues[0].LocationID != "folder01" {
		t.Fatal("location lost after restart")
	}
	folder.Issues = nil
	folder.Unreadable = 0
	folder.UnreadableIDs = nil
	applyWatchScan(t, service, source, folder)
	current, _ = service.store.Source(source.ID)
	if len(current.Issues) != 0 || current.Error != "" {
		t.Fatal("resolved diagnostics were not cleared")
	}
}
