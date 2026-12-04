// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/secrets"
	"os"
	"runtime"
	"strings"
	"testing"
)

type fakeProvider struct {
	folder cloud.Folder
	err    error
}

func (p fakeProvider) Scan(context.Context) (cloud.Folder, error) { return p.folder, p.err }
func (p fakeProvider) Download(context.Context, cloud.Node, *os.Root, string, cloud.Progress, ...cloud.DownloadOptions) (string, error) {
	return "", errors.New("not used")
}

func TestOneDriveMonitoringUsesContentVersions(t *testing.T) {
	s, source, folder := watchService(t)
	_, err := s.store.DB.Exec("UPDATE sources SET provider='onedrive_share',url='https://test-my.sharepoint.com/:f:/g/test' WHERE id=?", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	source, _ = s.store.Source(source.ID)
	for i := range folder.Nodes {
		folder.Nodes[i].Key = ""
		if !folder.Nodes[i].Directory {
			folder.Nodes[i].Version = "ctag:v1"
			folder.Nodes[i].RemoteData = `{"metadataUrl":"https://test-my.sharepoint.com/meta/item"}`
		}
	}
	applyWatchScan(t, s, source, folder)
	w := createWatch(t, s, source, "folder01", false)
	applyWatchScan(t, s, source, folder)
	// Same size, different content must queue; a rename must not queue again.
	folder.Nodes[1].Version = "ctag:v2"
	applyWatchScan(t, s, source, folder)
	jobs, err := s.store.Downloads()
	if err != nil || len(jobs) != 1 || jobs[0].Provider != cloud.OneDrive || jobs[0].Version != "ctag:v2" || jobs[0].SourceURL != source.URL {
		t.Fatal("wrong queued provider/version", err)
	}
	folder.Nodes[1].Name = "renamed.pdf"
	folder.Nodes[1].Path = "学习资料/renamed.pdf"
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 1 {
		t.Fatal("rename duplicated queue")
	}
	if err = s.WatchAction(w.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	folder.Nodes[1].Version = "ctag:v3"
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 1 {
		t.Fatal("paused monitor queued")
	}
	_, _ = s.store.DB.Exec("UPDATE watches SET enabled=1 WHERE id=?", w.ID)
	applyWatchScan(t, s, source, folder)
	applyWatchScan(t, s, source, folder)
	jobs, _ = s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatal("resume or repeated scan dedup failed")
	}
	re, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	saved, _ := re.Downloads()
	if len(saved) != 2 || saved[0].RemoteData == "" || saved[0].Status != "paused" {
		t.Fatal("provider tasks did not persist")
	}
}

func TestProviderMigrationPreservesMEGAState(t *testing.T) {
	s, source, folder := watchService(t)
	w := createWatch(t, s, source, "folder01", true)
	applyWatchScan(t, s, source, folder)
	_, err := s.store.DB.Exec("UPDATE entries SET version='';UPDATE downloads SET version='',source_url='';UPDATE watch_seen SET version='';PRAGMA user_version=3")
	if err != nil {
		t.Fatal(err)
	}
	re, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	var version int
	_ = re.DB.QueryRow("PRAGMA user_version").Scan(&version)
	if version != CurrentSchemaVersion {
		t.Fatal(version)
	}
	saved, err := re.Source(source.ID)
	if err != nil || saved.Provider != cloud.Mega || saved.RootID != folder.ID {
		t.Fatal(saved, err)
	}
	result, err := re.Search(SearchOptions{SourceID: source.ID})
	if err != nil || result.Total != 3 {
		t.Fatal(err)
	}
	for _, entry := range result.Entries {
		if entry.Version != entry.Key {
			t.Fatal("legacy content version lost")
		}
	}
	jobs, _ := re.Downloads()
	if len(jobs) != 1 || jobs[0].Version != jobs[0].Key || jobs[0].SourceURL != source.URL {
		t.Fatal("legacy task changed")
	}
	var seen string
	err = re.DB.QueryRow("SELECT version FROM watch_seen WHERE watch_id=? LIMIT 1", w.ID).Scan(&seen)
	if err != nil || seen == "" {
		t.Fatal("baseline migration failed", err)
	}
}

func TestSharePasswordsAndFailedScansPreserveIndex(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI integration requires Windows")
	}
	s, source, folder := watchService(t)
	s.scanSlots = make(chan struct{}, 2)
	t.Cleanup(func() { s.cancel(); s.wg.Wait() })
	_, _ = s.store.DB.Exec("UPDATE sources SET provider='onedrive_share',url='https://test-my.sharepoint.com/:f:/g/test' WHERE id=?", source.ID)
	source, _ = s.store.Source(source.ID)
	for i := range folder.Nodes {
		folder.Nodes[i].Key = ""
		folder.Nodes[i].Version = "v1"
	}
	s.newOneDrive = func(_ cloud.Link, password, proxy string) (cloud.Provider, error) {
		if password != "test-share-password" {
			return fakeProvider{err: &cloud.ScanError{Message: "/学习资料：分享密码不正确", Issue: cloud.NodeIssue{Path: "/学习资料", LocationID: "folder01", Kind: "read"}}}, nil
		}
		return fakeProvider{folder: folder}, nil
	}
	if err := s.SetSourcePassword(source.ID, "wrong-password"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { current, _ := s.store.Source(source.ID); return current.Status == "error" })
	result, _ := s.store.Search(SearchOptions{SourceID: source.ID})
	if result.Total != 3 {
		t.Fatal("failed scan cleared old index")
	}
	current, _ := s.store.Source(source.ID)
	if len(current.Issues) != 1 {
		t.Fatal("failure location not saved")
	}
	if err := s.SetSourcePassword(source.ID, "test-share-password"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { current, _ := s.store.Source(source.ID); return current.Status == "ready" })
	current, _ = s.store.Source(source.ID)
	if !current.HasPassword || current.Password == "test-share-password" || current.Password == "" {
		t.Fatal("password not protected")
	}
	decoded, err := secrets.Unprotect(current.Password)
	if err != nil || decoded != "test-share-password" {
		t.Fatal("password roundtrip failed", err)
	}
	snapshot, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(snapshot)
	if strings.Contains(string(raw), "test-share-password") || strings.Contains(string(raw), current.Password) {
		t.Fatal("snapshot exposed password")
	}
	exported, _ := s.ExportSources()
	if strings.Contains(string(exported), "password") {
		t.Fatal("export exposed password")
	}
	for _, rawLink := range []string{"https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", source.URL} {
		if _, err = parseSourceLink(rawLink); err != nil {
			t.Fatal(err)
		}
	}
}
