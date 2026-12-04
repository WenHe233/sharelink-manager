// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"database/sql"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

// TestSchemaV6ToV7MigrationPreservesWatchSeenAndBackfills builds an authentic
// v6 SQLite database (complete with UNIQUE(source_id, node_id, download_dir) on
// watches and referencing watch_seen rows), upgrades it via OpenStore, and
// verifies 100% watch_seen preservation, clean PRAGMA foreign_key_check,
// canonical_key backfill, descendant rollups, and dropped UNIQUE constraint.
func TestSchemaV6ToV7MigrationPreservesWatchSeenAndBackfills(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "资料库 space dir")
	dbPath := filepath.Join(dir, "library.db")
	// Pre-create directory and write exact v6 schema.
	sInit, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sInit.Close()

	// Recreate a pure v6 database from scratch.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
PRAGMA foreign_keys=OFF;
DROP TABLE IF EXISTS watch_seen;
DROP TABLE IF EXISTS watches;
DROP TABLE IF EXISTS downloads;
DROP TABLE IF EXISTS activities;
DROP TABLE IF EXISTS settings;
DROP TRIGGER IF EXISTS entry_ai;
DROP TRIGGER IF EXISTS entry_ad;
DROP TRIGGER IF EXISTS entry_au;
DROP TABLE IF EXISTS entry_search;
DROP TABLE IF EXISTS entries;
DROP TABLE IF EXISTS sources;
PRAGMA foreign_keys=ON;

CREATE TABLE sources (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, url TEXT NOT NULL, root_id TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'pending', error TEXT NOT NULL DEFAULT '', files INTEGER NOT NULL DEFAULT 0,
 folders INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL,
 last_scan INTEGER NOT NULL DEFAULT 0, last_attempt INTEGER NOT NULL DEFAULT 0, auto_scan INTEGER NOT NULL DEFAULT 1,
 error_key TEXT NOT NULL DEFAULT '', ignored_error TEXT NOT NULL DEFAULT '', issues TEXT NOT NULL DEFAULT '[]',
 provider TEXT NOT NULL DEFAULT 'mega', password TEXT NOT NULL DEFAULT ''
);
CREATE TABLE entries (
 id INTEGER PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL, parent_id TEXT NOT NULL, name TEXT NOT NULL, path TEXT NOT NULL,
 directory INTEGER NOT NULL, size INTEGER NOT NULL, modified INTEGER NOT NULL, first_seen INTEGER NOT NULL,
 changed INTEGER NOT NULL, category TEXT NOT NULL, key TEXT NOT NULL, search_text TEXT NOT NULL,
 version TEXT NOT NULL DEFAULT '', remote_data TEXT NOT NULL DEFAULT '',
 UNIQUE(source_id,node_id)
);
CREATE INDEX entries_parent ON entries(source_id,parent_id);
CREATE INDEX entries_recent ON entries(first_seen);
CREATE INDEX entries_category ON entries(category);
CREATE VIRTUAL TABLE entry_search USING fts5(search_text, content='entries', content_rowid='id', tokenize='trigram');
CREATE TRIGGER entry_ai AFTER INSERT ON entries BEGIN INSERT INTO entry_search(rowid,search_text) VALUES(new.id,new.search_text); END;
CREATE TRIGGER entry_ad AFTER DELETE ON entries BEGIN INSERT INTO entry_search(entry_search,rowid,search_text) VALUES('delete',old.id,old.search_text); END;
CREATE TRIGGER entry_au AFTER UPDATE OF search_text ON entries BEGIN
 INSERT INTO entry_search(entry_search,rowid,search_text) VALUES('delete',old.id,old.search_text);
 INSERT INTO entry_search(rowid,search_text) VALUES(new.id,new.search_text); END;
CREATE TABLE settings (id INTEGER PRIMARY KEY CHECK(id=1), value TEXT NOT NULL);
CREATE TABLE activities (id INTEGER PRIMARY KEY, source_id TEXT NOT NULL, source_name TEXT NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, time INTEGER NOT NULL);
CREATE TABLE downloads (
 id TEXT PRIMARY KEY, source_id TEXT NOT NULL, source_name TEXT NOT NULL, node_id TEXT NOT NULL, name TEXT NOT NULL,
 path TEXT NOT NULL, directory TEXT NOT NULL, relative_path TEXT NOT NULL, partial TEXT NOT NULL,
 size INTEGER NOT NULL, done INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL, updated INTEGER NOT NULL, key TEXT NOT NULL, folder_id TEXT NOT NULL,
 provider TEXT NOT NULL DEFAULT 'mega', source_url TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '',
 version TEXT NOT NULL DEFAULT '', remote_data TEXT NOT NULL DEFAULT '', verification TEXT NOT NULL DEFAULT '',
 target_path TEXT NOT NULL DEFAULT '', retry_count INTEGER NOT NULL DEFAULT 0, next_retry_at INTEGER NOT NULL DEFAULT 0,
 retry_not_before INTEGER NOT NULL DEFAULT 0, error_kind TEXT NOT NULL DEFAULT '', pause_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX downloads_status ON downloads(status,created);
CREATE INDEX downloads_node ON downloads(source_id,node_id);
CREATE INDEX downloads_retry ON downloads(status,next_retry_at);
CREATE TABLE watches (
 id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL, path TEXT NOT NULL, download_dir TEXT NOT NULL, interval_minutes INTEGER NOT NULL,
 enabled INTEGER NOT NULL, include_existing INTEGER NOT NULL, initialized INTEGER NOT NULL DEFAULT 0,
 last_check INTEGER NOT NULL DEFAULT 0, last_attempt INTEGER NOT NULL DEFAULT 0,
 last_added INTEGER NOT NULL DEFAULT 0, total_added INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
 name TEXT NOT NULL DEFAULT '', pattern TEXT NOT NULL DEFAULT '', use_regex INTEGER NOT NULL DEFAULT 0,
 match_target TEXT NOT NULL DEFAULT 'name', path_template TEXT NOT NULL DEFAULT '',
 UNIQUE(source_id,node_id,download_dir)
);
CREATE TABLE watch_seen (
 watch_id TEXT NOT NULL REFERENCES watches(id) ON DELETE CASCADE, node_id TEXT NOT NULL,
 key TEXT NOT NULL, size INTEGER NOT NULL, version TEXT NOT NULL DEFAULT '', PRIMARY KEY(watch_id,node_id)
);

INSERT INTO sources(id,name,url,root_id,status,files,folders,bytes,added,last_scan,provider)
VALUES
 ('mega0001','MEGA测试','https://mega.nz/folder/mega0001#AAAAAAAAAAAAAAAAAAAAAA','root0','ready',3,2,600,100,200,'mega'),
 ('od_abc123','OD测试','https://contoso-my.sharepoint.com/:f:/g/personal/u/token?e=abc&csf=1&web=1','root1','ready',0,0,0,101,201,'onedrive_share');

INSERT INTO entries(source_id,node_id,parent_id,name,path,directory,size,modified,first_seen,changed,category,key,search_text,version)
VALUES
 ('mega0001','dirA','root0','课程','课程',1,0,10,10,10,'folder','k','课程 课程','k'),
 ('mega0001','dirB','dirA','子课','课程/子课',1,0,10,10,10,'folder','k','子课 课程/子课','k'),
 ('mega0001','f1','dirA','a.pdf','课程/a.pdf',0,100,10,10,10,'document','k1','a.pdf 课程/a.pdf','k1'),
 ('mega0001','f2','dirB','b.mp4','课程/子课/b.mp4',0,200,10,10,10,'video','k2','b.mp4 课程/子课/b.mp4','k2'),
 ('mega0001','f3','dirB','c.mp4','课程/子课/c.mp4',0,300,10,10,10,'video','k3','c.mp4 课程/子课/c.mp4','k3');

INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,initialized,name,pattern,match_target)
VALUES
 ('w1','mega0001','dirA','课程','C:\dl',15,1,0,1,'规则1','*.pdf','name'),
 ('w2','mega0001','dirB','课程/子课','C:\dl2',30,1,1,1,'规则2','mp4','name');

INSERT INTO watch_seen(watch_id,node_id,key,size,version)
VALUES
 ('w1','f1','k1',100,'k1'),
 ('w1','f2','k2',200,'k2'),
 ('w2','f2','k2',200,'k2'),
 ('w2','f3','k3',300,'k3');

PRAGMA user_version=6;
`)
	db.Close()
	if err != nil {
		t.Fatalf("failed to seed v6 db: %v", err)
	}

	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore v6->v7 migration failed: %v", err)
	}
	defer store.Close()

	// 1. Verify user_version == 7
	var version int
	if err = store.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != CurrentSchemaVersion {
		t.Fatalf("user_version=%d err=%v", version, err)
	}

	// 2. Verify 100% of watch_seen rows survived the watches 12-step table rebuild!
	var seenCount int
	if err = store.ReadDB.QueryRow("SELECT count(*) FROM watch_seen").Scan(&seenCount); err != nil || seenCount != 4 {
		t.Fatalf("watch_seen rows lost! got=%d err=%v", seenCount, err)
	}

	// 3. Verify PRAGMA foreign_key_check is 100% clean
	fkRows, err := store.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if fkRows.Next() {
		fkRows.Close()
		t.Fatal("PRAGMA foreign_key_check reported violations after v7 migration")
	}
	fkRows.Close()

	// 4. Verify UNIQUE(source_id, node_id, download_dir) was dropped so multiple watches can share the same dir
	_, err = store.DB.Exec(`INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,name,pattern) VALUES('w1_dup','mega0001','dirA','课程','C:\dl',15,1,0,'规则1-音频','mp3')`)
	if err != nil {
		t.Fatalf("watches table still enforces legacy UNIQUE(source_id,node_id,download_dir): %v", err)
	}

	// 5. Verify canonical_key backfilled for both sources (and OneDrive tracking params stripped)
	megaSrc, err := store.Source("mega0001")
	if err != nil || megaSrc.CanonicalKey == "" {
		t.Fatalf("mega canonical_key not backfilled: %+v %v", megaSrc, err)
	}
	odSrc, err := store.Source("od_abc123")
	if err != nil || odSrc.CanonicalKey == "" || strings.Contains(odSrc.CanonicalKey, "csf=") || strings.Contains(odSrc.CanonicalKey, "web=") {
		t.Fatalf("onedrive canonical_key invalid: %q err=%v", odSrc.CanonicalKey, err)
	}

	// 6. Verify descendant_files and descendant_size backfilled bottom-up O(N)
	var dirAFiles, dirASize, dirBFiles, dirBSize int64
	if err = store.ReadDB.QueryRow("SELECT descendant_files, descendant_size FROM entries WHERE source_id='mega0001' AND node_id='dirA'").Scan(&dirAFiles, &dirASize); err != nil {
		t.Fatal(err)
	}
	if err = store.ReadDB.QueryRow("SELECT descendant_files, descendant_size FROM entries WHERE source_id='mega0001' AND node_id='dirB'").Scan(&dirBFiles, &dirBSize); err != nil {
		t.Fatal(err)
	}
	if dirBFiles != 2 || dirBSize != 500 {
		t.Fatalf("dirB rollup mismatch: files=%d size=%d", dirBFiles, dirBSize)
	}
	if dirAFiles != 3 || dirASize != 600 {
		t.Fatalf("dirA rollup mismatch: files=%d size=%d", dirAFiles, dirASize)
	}

	// 7. Verify ReadDB enforces query_only (refuses writes)
	if _, writeErr := store.ReadDB.Exec("INSERT INTO activities(source_id,source_name,kind,message,time) VALUES('x','x','scan','x',1)"); writeErr == nil {
		t.Fatal("ReadDB accepted a write operation")
	}

	// 8. Verify settings defaults include v7 fields
	settings, err := store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.Density != "compact" || settings.SkipSingleFileConfirm || !settings.NotifyOnComplete || !settings.NotifyOnWatch || !settings.NotifyOnError || settings.LaunchAtStartup {
		t.Fatalf("unexpected v7 default settings: %+v", settings)
	}
}

func TestRefusesDowngradeFromFutureSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec("PRAGMA user_version=8"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	_, err = OpenStore(dir)
	if err == nil {
		t.Fatal("expected error when opening schema v8 database")
	}
	if !strings.Contains(err.Error(), "高于") || !strings.Contains(err.Error(), "v8") {
		t.Fatalf("expected explicit Chinese downgrade error, got: %v", err)
	}
}

func TestApplyScanComputesDescendantRollupsAndHash(t *testing.T) {
	s := testStore(t)
	src := addSource(t, s, "rollup01")
	folder := cloud.Folder{
		ID:   "root",
		Name: "根",
		Nodes: []cloud.Node{
			{ID: "d1", Parent: "root", Name: "一层", Path: "一层", Directory: true},
			{ID: "d2", Parent: "d1", Name: "二层", Path: "一层/二层", Directory: true},
			{ID: "f1", Parent: "d1", Name: "1.txt", Path: "一层/1.txt", Size: 50, Hash: "abc123", Key: "k1"},
			{ID: "f2", Parent: "d2", Name: "2.txt", Path: "一层/二层/2.txt", Size: 150, Hash: "def456", Key: "k2"},
		},
	}
	if _, _, _, err := s.ApplyScan(src, folder); err != nil {
		t.Fatal(err)
	}
	res, err := s.Search(SearchOptions{SourceID: src.ID, ParentID: "root"})
	if err != nil || len(res.Entries) != 1 {
		t.Fatalf("search root: %+v %v", res, err)
	}
	if res.Entries[0].DescendantFiles != 2 || res.Entries[0].DescendantSize != 200 {
		t.Fatalf("d1 rollups wrong: %+v", res.Entries[0])
	}
	res2, err := s.Search(SearchOptions{SourceID: src.ID, ParentID: "d1"})
	if err != nil || len(res2.Entries) != 2 {
		t.Fatalf("search d1: %+v %v", res2, err)
	}
	for _, e := range res2.Entries {
		if e.NodeID == "d2" && (e.DescendantFiles != 1 || e.DescendantSize != 150) {
			t.Fatalf("d2 rollups wrong: %+v", e)
		}
		if e.NodeID == "f1" && e.Hash != "abc123" {
			t.Fatalf("f1 hash missing: %+v", e)
		}
	}
}

func TestProxyURLCredentialsDPAPIEncryptionAndMaskPreservation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI requires Windows")
	}
	s := testStore(t)
	settings := defaultSettings()
	settings.DownloadDir = t.TempDir()
	settings.ProxyURL = "http://alice:supersecret@127.0.0.1:7890"
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	// Raw JSON stored in DB must NOT contain the plaintext password!
	var rawJSON string
	if err := s.DB.QueryRow("SELECT value FROM settings WHERE id=1").Scan(&rawJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawJSON, "supersecret") {
		t.Fatalf("plaintext proxy password leaked to sqlite: %s", rawJSON)
	}

	// UI Settings() must return masked URL
	uiSettings, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(uiSettings.ProxyURL, "supersecret") || !strings.Contains(uiSettings.ProxyURL, proxyPasswordMask) {
		t.Fatalf("expected masked proxy URL, got %q", uiSettings.ProxyURL)
	}

	// RawSettings() must return decrypted real URL
	rawSettings, err := s.RawSettings()
	if err != nil {
		t.Fatal(err)
	}
	if rawSettings.ProxyURL != "http://alice:supersecret@127.0.0.1:7890" {
		t.Fatalf("raw proxy mismatch: %q", rawSettings.ProxyURL)
	}

	// Saving UI settings back with the masked proxy URL unchanged must preserve real secret!
	uiSettings.Density = "comfortable"
	if err := s.SaveSettings(uiSettings); err != nil {
		t.Fatal(err)
	}
	rawSettings2, err := s.RawSettings()
	if err != nil {
		t.Fatal(err)
	}
	if rawSettings2.ProxyURL != "http://alice:supersecret@127.0.0.1:7890" || rawSettings2.Density != "comfortable" {
		t.Fatalf("masked save clobbered proxy secret: %+v", rawSettings2)
	}
}
