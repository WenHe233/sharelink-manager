package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func TestWatchMatcher(t *testing.T) {
	file := Entry{Name: "中文教程.MKV", Path: "课程/中文教程.MKV"}
	for _, tc := range []struct {
		name, pattern, target string
		regex, want           bool
	}{
		{"empty", "", "name", false, true},
		{"keyword case", "mkv", "name", false, true},
		{"literal metacharacters", ".*", "name", false, false},
		{"multiple alternatives", "电影\r\n\n教程", "name", false, true},
		{"spaces literal", "中文 教程", "name", false, false},
		{"filename only", "课程", "name", false, false},
		{"path", "课程/中文", "path", false, true},
		{"regex case sensitive", `\.mkv$`, "name", true, false},
		{"regex flags", `(?i)\.(mp4|mkv)$`, "name", true, true},
		{"regex anchored path", `^课程/.*\.MKV$`, "path", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match, err := watchMatcher(Watch{Pattern: tc.pattern, MatchTarget: tc.target, UseRegex: tc.regex})
			if err != nil || match(file) != tc.want {
				t.Fatalf("match=%v err=%v", tc.want, err)
			}
			if match(Entry{Name: file.Name, Directory: true}) {
				t.Fatal("matched a directory")
			}
		})
	}
	for _, w := range []Watch{{Pattern: "[", UseRegex: true}, {Pattern: "(?<=x)y", UseRegex: true}, {MatchTarget: "unknown"}, {Pattern: strings.Repeat("x", 4097)}} {
		if _, err := watchMatcher(w); err == nil {
			t.Fatal("invalid filter accepted")
		}
	}
}

func TestWatchFilteringPreviewAndRuleChanges(t *testing.T) {
	s, source, folder := watchService(t)
	w := Watch{SourceID: source.ID, NodeID: folder.ID, DownloadDir: t.TempDir(), IntervalMinutes: 5, Enabled: true, Pattern: "PDF", MatchTarget: "name", Name: "教程"}
	preview, err := s.PreviewWatch(w)
	if err != nil || preview.Total != 2 || preview.Matched != 1 || len(preview.Samples) != 1 {
		t.Fatal(preview, err)
	}
	jobs, _ := s.store.Downloads()
	if len(jobs) != 0 {
		t.Fatal("preview mutated queue")
	}
	w, err = s.saveWatchLocked(w)
	if err != nil {
		t.Fatal(err)
	}
	applyWatchScan(t, s, source, folder)
	newFile := folder.Nodes[1]
	newFile.ID, newFile.Name, newFile.Path = "file0003", "新增.PDF", "学习资料/新增.PDF"
	folder.Nodes = append(folder.Nodes, newFile)
	zip := folder.Nodes[2]
	zip.ID = "file0004"
	folder.Nodes = append(folder.Nodes, zip)
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 1 || jobs[0].NodeID != "file0003" {
		t.Fatal("filter did not limit new files", jobs)
	}
	folder.Nodes[1].Size++
	folder.Nodes[2].Size++
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("content update filter failed", len(jobs))
	}
	// Persisted filters survive restart and retain the baseline.
	reopened, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := reopened.Watch(w.ID)
	reopened.Close()
	if err != nil || saved.Pattern != "PDF" || saved.MatchTarget != "name" || saved.Name != "教程" || !saved.Initialized {
		t.Fatal(saved, err)
	}
	// A changed filter starts a new baseline, with explicit opt-in for existing content.
	saved.Pattern, saved.UseRegex, saved.IncludeExisting = `(?i)\.zip$`, true, false
	saved, err = s.saveWatchLocked(saved)
	if err != nil || saved.Initialized {
		t.Fatal(saved, err)
	}
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("changed filter unexpectedly backfilled")
	}
	saved.Pattern, saved.IncludeExisting = `(?i)\.(pdf|zip)$`, true
	saved, err = s.saveWatchLocked(saved)
	if err != nil {
		t.Fatal(err)
	}
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 4 {
		t.Fatal("opt-in backfill or dedup failed", len(jobs))
	}
	saved, _ = s.store.Watch(w.ID)
	saved.Pattern = "["
	if _, err = s.saveWatchLocked(saved); err == nil {
		t.Fatal("invalid regex saved")
	}
	unchanged, _ := s.store.Watch(w.ID)
	if !unchanged.Initialized || unchanged.Pattern != `(?i)\.(pdf|zip)$` {
		t.Fatal("invalid edit changed saved state")
	}
}

func TestPathTemplateVariablesAndValidation(t *testing.T) {
	e := Entry{Name: "中文教程.PDF", SourceName: "学习资料", SourceID: "abcdefgh", Provider: cloud.OneDrive}
	parents := []pathDirectory{{"watch", "课程"}, {"sub", "第一章"}}
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.FixedZone("test", 8*60*60))
	for _, tc := range []struct{ template, want string }{
		{"", "学习资料 [abcdefgh]/课程/第一章/中文教程.PDF"},
		{"{provider}/{source_name}/{share_path}/{filename}", "OneDrive/学习资料/课程/第一章/中文教程.PDF"},
		{"{watch_name}/{relative_path}/{filename}", "每周课程/第一章/中文教程.PDF"},
		{"{date}/{year}/{month}/{day}/{stem}{ext}", "2026-11-04/2026/11/04/中文教程.PDF"},
		{`资料\{filename}`, "资料/中文教程.PDF"},
		{"{filename}", "中文教程.PDF"},
	} {
		got, err := renderDownloadPath(tc.template, e, parents, &Watch{NodeID: "watch", Name: "每周课程"}, now)
		if err != nil || filepath.ToSlash(got) != tc.want {
			t.Fatalf("%q: %q, %v", tc.template, got, err)
		}
	}
	for _, bad := range []string{"../{filename}", "/{filename}", `C:\{filename}`, `\\server\share\{filename}`, "x//{filename}", "./{filename}", "{unknown}/{filename}", "{source_name", "{share_path}", "prefix-{share_path}/{filename}", "{filename}/x", "{ext}", "x\x00/{filename}", "*?/{filename}", strings.Repeat("a", 1025) + "/{filename}"} {
		if err := validatePathTemplate(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	e.Name, e.SourceName, e.SourceID = "../../CON.txt", "../来源", "../source"
	got, err := renderDownloadPath("{source_name}/{source_id}/{filename}", e, nil, nil, now)
	if err != nil || !filepath.IsLocal(got) || strings.Contains(filepath.ToSlash(got), "../") {
		t.Fatal(got, err)
	}
	// Root-level files omit empty directory variables without adding an unnamed folder.
	e.Name = "root.txt"
	got, err = renderDownloadPath("{share_path}/{relative_path}/{filename}", e, nil, nil, now)
	if err != nil || got != "root.txt" {
		t.Fatal(got, err)
	}
}

func TestQueueTemplatesCollisionDedupAndImmutablePaths(t *testing.T) {
	s, source, folder := watchService(t)
	dir := t.TempDir()
	settings := Settings{RetryLimit: 5, DownloadDir: dir, PathTemplate: "{filename}", Theme: "system", Concurrent: 1}
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	entries, _ := s.store.Search(SearchOptions{SourceID: source.ID, Query: "中文"})
	id := entries.Entries[0].ID
	if err := os.WriteFile(filepath.Join(dir, folder.Nodes[1].Name), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := s.Queue([]int64{id})
	if err != nil || result.Added != 1 {
		t.Fatal(result, err)
	}
	jobs, _ := s.store.Downloads()
	old := jobs[0]
	if old.RelativePath == folder.Nodes[1].Name || !strings.Contains(old.RelativePath, "file0001") {
		t.Fatal("collision not avoided", old.RelativePath)
	}
	result, err = s.Queue([]int64{id})
	if err != nil || result.Skipped != 1 {
		t.Fatal("dedup lost when target had a collision", result, err)
	}
	settings.PathTemplate = "归档/{filename}"
	if err = s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	result, err = s.Queue([]int64{id})
	if err != nil || result.Added != 1 {
		t.Fatal("new destination skipped", result, err)
	}
	retained, _ := s.store.Download(old.ID)
	if retained.RelativePath != old.RelativePath || retained.Partial != old.Partial {
		t.Fatal("settings changed existing download")
	}
	data, _ := os.ReadFile(filepath.Join(dir, folder.Nodes[1].Name))
	if string(data) != "keep" {
		t.Fatal("existing file overwritten")
	}
	preview, err := s.PreviewDownloadPath(settings.PathTemplate, id, "")
	if err != nil || filepath.ToSlash(preview) != "归档/中文教程.pdf" {
		t.Fatal(preview, err)
	}
}

func TestWatchPathOverrideInheritanceAndRelativeDirectory(t *testing.T) {
	s, source, folder := watchService(t)
	folder.Nodes = append(folder.Nodes, cloud.Node{ID: "nested01", Parent: "folder01", Name: "下级", Path: "学习资料/下级", Directory: true}, cloud.Node{ID: "file0003", Parent: "nested01", Name: "a.pdf", Path: "学习资料/下级/a.pdf", Size: 1, Key: "key"})
	applyWatchScan(t, s, source, folder)
	settings, _ := s.GetSettings()
	settings.DownloadDir, settings.PathTemplate = t.TempDir(), "全局/{filename}"
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	w := createWatch(t, s, source, "folder01", true)
	w.Name, w.PathTemplate = "教程", "{watch_name}/{relative_path}/{filename}"
	w, err := s.saveWatchLocked(w)
	if err != nil {
		t.Fatal(err)
	}
	applyWatchScan(t, s, source, folder)
	jobs, _ := s.store.Downloads()
	for _, job := range jobs {
		want := "教程/中文教程.pdf"
		if job.NodeID == "file0003" {
			want = "教程/下级/a.pdf"
		}
		if filepath.ToSlash(job.RelativePath) != want {
			t.Fatal(job.RelativePath, want)
		}
	}
	w, _ = s.store.Watch(w.ID)
	w.PathTemplate, w.Name, w.IntervalMinutes = "", "改名", 15
	w, err = s.saveWatchLocked(w)
	if err != nil || !w.Initialized {
		t.Fatal("layout edit reset baseline", w, err)
	}
	folder.Nodes[1].Size++
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 3 || filepath.ToSlash(jobs[0].RelativePath) != "全局/中文教程.pdf" {
		t.Fatal("inheritance failed", jobs)
	}
}

func TestDownloadRulesUpgradePreservesLegacyState(t *testing.T) {
	s, source, folder := watchService(t)
	w := createWatch(t, s, source, "folder01", true)
	applyWatchScan(t, s, source, folder)
	oldJobs, _ := s.store.Downloads()
	_, err := s.store.DB.Exec(`ALTER TABLE watches DROP COLUMN name; ALTER TABLE watches DROP COLUMN pattern; ALTER TABLE watches DROP COLUMN use_regex; ALTER TABLE watches DROP COLUMN match_target; ALTER TABLE watches DROP COLUMN path_template; ALTER TABLE downloads DROP COLUMN target_path; PRAGMA user_version=4; INSERT INTO settings(id,value) VALUES(1,'{"theme":"dark","concurrent":2}');`)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	saved, err := reopened.Watch(w.ID)
	if err != nil || !saved.Initialized || saved.TotalAdded != 1 || saved.Pattern != "" || saved.UseRegex || saved.MatchTarget != "name" || saved.PathTemplate != "" {
		t.Fatal(saved, err)
	}
	settings, err := reopened.Settings()
	if err != nil || settings.PathTemplate != DefaultPathTemplate || settings.Theme != "dark" {
		t.Fatal(settings, err)
	}
	jobs, _ := reopened.Downloads()
	if len(jobs) != 1 || jobs[0].RelativePath != oldJobs[0].RelativePath || jobs[0].Status != "paused" {
		t.Fatal("legacy task changed")
	}
	original := s.store
	s.store = reopened
	defer func() { s.store = original }()
	ids, _ := reopened.watchedFiles(saved)
	result, err := s.queueLocked([]int64{ids[0].ID}, &saved, nil)
	if err != nil || result.Skipped != 1 {
		t.Fatal("legacy task not deduplicated", result, err)
	}
	// Opening a second time must not reset the newer schema version or stored rule fields.
	saved.Pattern = "教程"
	saved, err = s.saveWatchLocked(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateProviders(reopened.DB); err != nil {
		t.Fatal(err)
	}
	if err = migrateDownloadRules(reopened.DB); err != nil {
		t.Fatal(err)
	}
	var version int
	_ = reopened.DB.QueryRow("PRAGMA user_version").Scan(&version)
	persisted, _ := reopened.Watch(saved.ID)
	if version != CurrentSchemaVersion || persisted.Pattern != "教程" {
		t.Fatal("migration not idempotent", version, persisted.Pattern)
	}
}
