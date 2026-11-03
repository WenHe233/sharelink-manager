package library

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/mega"
)

func watchService(t *testing.T) (*Service, Source, mega.Folder) {
	t.Helper()
	store := testStore(t)
	source := addSource(t, store, "abcdefgh")
	folder := sampleFolder()
	if _, _, _, err := store.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &Service{store: store, ctx: ctx, cancel: cancel, running: map[string]*transfer{}, scans: map[string]*scanRun{}, wakeup: make(chan struct{}, 1)}
	source, _ = store.Source(source.ID)
	return s, source, folder
}
func applyWatchScan(t *testing.T, s *Service, source Source, folder mega.Folder) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, _, err := s.store.ApplyScan(source, folder); err != nil {
		t.Fatal(err)
	}
	s.processWatchesLocked(source.ID, folder)
}
func createWatch(t *testing.T, s *Service, source Source, node string, existing bool) Watch {
	t.Helper()
	w, err := s.saveWatchLocked(Watch{SourceID: source.ID, NodeID: node, DownloadDir: t.TempDir(), IntervalMinutes: 5, Enabled: true, IncludeExisting: existing})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWatchBaselineChangesAndRestart(t *testing.T) {
	s, source, folder := watchService(t)
	w := createWatch(t, s, source, "folder01", false)
	applyWatchScan(t, s, source, folder)
	jobs, _ := s.store.Downloads()
	if len(jobs) != 0 {
		t.Fatal("baseline downloaded existing files")
	}
	w, _ = s.store.Watch(w.ID)
	if !w.Initialized || w.LastCheck == 0 {
		t.Fatal("baseline not saved")
	}
	added := folder.Nodes[1]
	added.ID = "file0003"
	added.Name = "新增.pdf"
	added.Path = "学习资料/新增.pdf"
	folder.Nodes = append(folder.Nodes, added)
	outside := added
	outside.ID = "file0004"
	outside.Parent = folder.ID
	folder.Nodes = append(folder.Nodes, outside)
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 1 || jobs[0].NodeID != "file0003" {
		t.Fatalf("wrong scope: %+v", jobs)
	}
	folder.Nodes[3].Name = "改名.pdf"
	folder.Nodes[3].Path = "学习资料/改名.pdf"
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 1 {
		t.Fatal("rename re-downloaded content")
	}
	folder.Nodes[1].Size++
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("content change was not downloaded")
	}
	// A second store simulates restart, with persisted seen versions and queued work.
	reopened, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	original := s.store
	s.store = reopened
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("restart duplicated downloads")
	}
	w, _ = s.store.Watch(w.ID)
	if w.TotalAdded != 2 {
		t.Fatal(w)
	}
	s.store = original
}

func TestWatchExistingPauseAndAtomicQueue(t *testing.T) {
	s, source, folder := watchService(t)
	w := createWatch(t, s, source, folder.ID, true)
	_, err := s.store.DB.Exec(`CREATE TRIGGER fail_seen BEFORE INSERT ON watch_seen BEGIN SELECT RAISE(ABORT,'simulated storage failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	applyWatchScan(t, s, source, folder)
	jobs, _ := s.store.Downloads()
	w, _ = s.store.Watch(w.ID)
	if len(jobs) != 0 || w.Initialized || w.Error == "" {
		t.Fatal("queue and observation were not atomic")
	}
	_, _ = s.store.DB.Exec("DROP TRIGGER fail_seen")
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("include-existing did not enqueue files")
	}
	if err = s.WatchAction(w.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	node := folder.Nodes[1]
	node.ID = "file0009"
	folder.Nodes = append(folder.Nodes, node)
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("paused monitor enqueued work")
	}
	_, _ = s.store.DB.Exec("UPDATE watches SET enabled=1 WHERE id=?", w.ID)
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 3 {
		t.Fatal("resumed monitor missed new content")
	}
	if err = s.RemoveSource(source.ID); err != nil {
		t.Fatal(err)
	}
	watches, _ := s.store.Watches()
	if len(watches) != 0 {
		t.Fatal("orphaned watch")
	}
	jobs, _ = s.store.Downloads()
	if len(jobs) != 3 {
		t.Fatal("source removal deleted downloads")
	}
}

func TestWatchUnreadableDirectoryDoesNotCreateBaseline(t *testing.T) {
	s, source, folder := watchService(t)
	w := createWatch(t, s, source, "folder01", false)
	partial := mega.Folder{ID: folder.ID, Name: folder.Name, Nodes: folder.Nodes[2:], Unreadable: 2, UnreadableIDs: []string{"folder01", "file0001"}}
	applyWatchScan(t, s, source, partial)
	w, _ = s.store.Watch(w.ID)
	if w.Initialized || w.Error == "" {
		t.Fatal("unreadable target accepted as empty baseline")
	}
	applyWatchScan(t, s, source, folder)
	w, _ = s.store.Watch(w.ID)
	jobs, _ := s.store.Downloads()
	if !w.Initialized || w.Error != "" || len(jobs) != 0 {
		t.Fatal("recovery should initialize without downloading")
	}
}

func TestWatchSchedulerIndependentOfGeneralScanning(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	source := addSource(t, store, "abcdefgh")
	_, _, _, _ = store.ApplyScan(source, sampleFolder())
	_ = store.SaveSettings(Settings{DownloadDir: t.TempDir(), Theme: "system", ScanHours: 0, ScanOnStartup: false, Concurrent: 1})
	_, _ = store.DB.Exec("UPDATE sources SET auto_scan=0")
	_, err = store.DB.Exec("INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing) VALUES('watch',?,'root0000','/',?,5,1,0)", source.ID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); _, _ = w.Write([]byte("[-9]")) }))
	defer server.Close()
	s, err := newService(dir, func(proxy string) (*mega.Client, error) {
		client, err := mega.NewClient(proxy)
		if err == nil {
			client.Endpoint = server.URL
		}
		return client, err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	await(t, func() bool { w, _ := s.store.Watch("watch"); return w.Error != "" })
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
	s.scanDue()
	time.Sleep(50 * time.Millisecond)
	if hits.Load() != 1 {
		t.Fatal("monitor ignored its interval")
	}
}

func TestIgnoredErrorPersistenceAndNewWarning(t *testing.T) {
	s, source, folder := watchService(t)
	folder.Unreadable = 1
	folder.UnreadableIDs = []string{"bad00001"}
	applyWatchScan(t, s, source, folder)
	if err := s.IgnoreSourceError(source.ID, true); err != nil {
		t.Fatal(err)
	}
	// Old databases know only the warning text. Carry that acknowledgement over
	// once when the next scan supplies the more precise node fingerprint.
	_, _ = s.store.DB.Exec("UPDATE sources SET error_key='legacy:'||error,ignored_error='legacy:'||error WHERE id=?", source.ID)
	applyWatchScan(t, s, source, folder)
	current, _ := s.store.Source(source.ID)
	if !current.ErrorIgnored {
		t.Fatal("same warning resurfaced")
	}
	reopened, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	current, _ = reopened.Source(source.ID)
	reopened.Close()
	if !current.ErrorIgnored {
		t.Fatal("ignored state not persisted")
	}
	folder.UnreadableIDs = []string{"bad00002"}
	applyWatchScan(t, s, source, folder)
	current, _ = s.store.Source(source.ID)
	if current.ErrorIgnored {
		t.Fatal("new unreadable node was silently ignored")
	}
	if err = s.IgnoreSourceError(source.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = s.IgnoreSourceError(source.ID, false); err != nil {
		t.Fatal(err)
	}
	current, _ = s.store.Source(source.ID)
	if current.ErrorIgnored {
		t.Fatal("restore alert failed")
	}
}

func TestSchemaUpgradeAndSystemThemeDefault(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE sources (id TEXT PRIMARY KEY,name TEXT NOT NULL,url TEXT NOT NULL,root_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL DEFAULT 'pending',error TEXT NOT NULL DEFAULT '',files INTEGER NOT NULL DEFAULT 0,folders INTEGER NOT NULL DEFAULT 0,bytes INTEGER NOT NULL DEFAULT 0,added INTEGER NOT NULL,last_scan INTEGER NOT NULL DEFAULT 0,last_attempt INTEGER NOT NULL DEFAULT 0,auto_scan INTEGER NOT NULL DEFAULT 1);INSERT INTO sources(id,name,url,added,error,status) VALUES('abcdefgh','saved','url',1,'legacy error','partial');PRAGMA user_version=1;`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	source, err := store.Source("abcdefgh")
	if err != nil || source.Name != "saved" || source.Error != "legacy error" {
		t.Fatal(source, err)
	}
	settings, _ := store.Settings()
	if settings.Theme != "system" {
		t.Fatal("default theme should follow system")
	}
}
