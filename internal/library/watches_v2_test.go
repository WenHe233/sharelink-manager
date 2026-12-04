// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"testing"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func TestWatchV2FiltersPreviewMultiRulePruneDuplicateAndBatch(t *testing.T) {
	s, source, _ := watchService(t)
	folder := cloud.Folder{
		ID:   "root0000",
		Name: "根",
		Nodes: []cloud.Node{
			{ID: "dir1", Parent: "root0000", Name: "资源", Path: "资源", Directory: true},
			{ID: "f1", Parent: "dir1", Name: "课程1.mp4", Path: "资源/课程1.mp4", Size: 5000, Key: "k1", Version: "v1"},
			{ID: "f2", Parent: "dir1", Name: "课程1-试看.mp4", Path: "资源/课程1-试看.mp4", Size: 500, Key: "k2", Version: "v1"},
			{ID: "f3", Parent: "dir1", Name: "讲义.pdf", Path: "资源/讲义.pdf", Size: 2000, Key: "k3", Version: "v1"},
			{ID: "f4", Parent: "dir1", Name: "超大.mp4", Path: "资源/超大.mp4", Size: 50000, Key: "k4", Version: "v1"},
		},
	}
	if _, _, _, err := s.store.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}

	dlDir := t.TempDir()
	// Rule 1: videos between 1000..10000 bytes, excluding "试看"
	w1Draft := Watch{
		Name:            "正片视频",
		SourceID:        source.ID,
		NodeID:          "dir1",
		DownloadDir:     dlDir,
		IntervalMinutes: 15,
		Enabled:         true,
		IncludeExisting: true,
		ExcludePattern:  "试看",
		MinSize:         1000,
		MaxSize:         10000,
		Categories:      []string{"video"},
	}
	preview, err := s.PreviewWatch(w1Draft)
	if err != nil {
		t.Fatal(err)
	}
	if preview.MatchedCount != 1 || preview.Matched != 1 || preview.MatchedBytes != 5000 || len(preview.Samples) != 1 || preview.Samples[0].NodeID != "f1" {
		t.Fatalf("unexpected WatchPreview: %+v", preview)
	}

	w1, err := s.saveWatchLocked(w1Draft)
	if err != nil {
		t.Fatal(err)
	}

	// Rule 2: SAME (source_id, node_id, download_dir) allowed in v7 for documents!
	w2, err := s.saveWatchLocked(Watch{
		Name:            "讲义文档",
		SourceID:        source.ID,
		NodeID:          "dir1",
		DownloadDir:     dlDir,
		IntervalMinutes: 15,
		Enabled:         true,
		IncludeExisting: true,
		Categories:      []string{"document"},
	})
	if err != nil {
		t.Fatalf("second watch on same dir should succeed in v7: %v", err)
	}

	// Apply scan -> w1 queues f1, w2 queues f3, with watch_id recorded!
	applyWatchScan(t, s, source, folder)
	jobs, _ := s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatalf("expected 2 downloads across 2 watches, got %d: %+v", len(jobs), jobs)
	}
	watchIDs := map[string]string{}
	for _, j := range jobs {
		watchIDs[j.NodeID] = j.WatchID
	}
	if watchIDs["f1"] != w1.ID || watchIDs["f3"] != w2.ID {
		t.Fatalf("watch_id not stored on downloads: %+v", watchIDs)
	}

	// Prune deleted nodes from watch_seen: remove f4 from remote folder
	folder.Nodes = folder.Nodes[:4]
	applyWatchScan(t, s, source, folder)
	var seenF4 int
	if err = s.store.ReadDB.QueryRow("SELECT count(*) FROM watch_seen WHERE watch_id=? AND node_id='f4'", w1.ID).Scan(&seenF4); err != nil || seenF4 != 0 {
		t.Fatalf("deleted node f4 was not pruned from watch_seen: count=%d err=%v", seenF4, err)
	}

	// DuplicateWatch clones rule disabled & uninitialized
	dup, err := s.DuplicateWatch(w1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID == w1.ID || dup.Enabled || dup.Initialized || dup.ExcludePattern != "试看" || dup.MinSize != 1000 || len(dup.Categories) != 1 {
		t.Fatalf("DuplicateWatch mismatch: %+v", dup)
	}

	// BatchWatchAction pause then remove
	if err = s.BatchWatchAction([]string{w1.ID, w2.ID}, "pause"); err != nil {
		t.Fatal(err)
	}
	w1Reload, _ := s.store.Watch(w1.ID)
	w2Reload, _ := s.store.Watch(w2.ID)
	if w1Reload.Enabled || w2Reload.Enabled {
		t.Fatal("BatchWatchAction pause failed")
	}
	if err = s.BatchWatchAction([]string{w1.ID, w2.ID, dup.ID}, "remove"); err != nil {
		t.Fatal(err)
	}
	remaining, _ := s.store.Watches()
	if len(remaining) != 0 {
		t.Fatalf("BatchWatchAction remove left %d watches", len(remaining))
	}

	// Invalid size range rejected
	if _, err = watchMatcher(Watch{MinSize: 500, MaxSize: 100}); err == nil {
		t.Fatal("expected MinSize > MaxSize error")
	}
}
