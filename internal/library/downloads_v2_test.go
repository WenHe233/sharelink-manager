// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func TestIntegrityResumeDeletesPartAndRetryNowClearsCooldown(t *testing.T) {
	s, d := retryFixture(t)
	now := time.Unix(2000000000, 0)
	s.clock = func() time.Time { return now }

	// Create a corrupt .part file on disk and mark task failed with error_kind='integrity'
	partFull := filepath.Join(d.Directory, d.Partial)
	if err := os.MkdirAll(filepath.Dir(partFull), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partFull, []byte("corrupt-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := s.store.DB.Exec("UPDATE downloads SET status='failed',error_kind='integrity',error='hash mismatch',done=13 WHERE id=?", d.ID)
	if err != nil {
		t.Fatal(err)
	}

	if err = s.DownloadAction(d.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	updated, _ := s.store.Download(d.ID)
	if updated.Status != "queued" || updated.Done != 0 {
		t.Fatalf("integrity resume did not reset done/status: %+v", updated)
	}
	if _, statErr := os.Stat(partFull); !os.IsNotExist(statErr) {
		t.Fatalf("corrupt .part file was not deleted: %v", statErr)
	}

	// Oversized .part file also deleted on resume
	if err := os.WriteFile(partFull, make([]byte, d.Size+100), 0600); err != nil {
		t.Fatal(err)
	}
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='paused',done=? WHERE id=?", d.Size+100, d.ID)
	if err = s.DownloadAction(d.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	updated, _ = s.store.Download(d.ID)
	if updated.Done != 0 {
		t.Fatalf("oversized .part not reset: %+v", updated)
	}
	if _, statErr := os.Stat(partFull); !os.IsNotExist(statErr) {
		t.Fatalf("oversized .part not deleted: %v", statErr)
	}

	// retry_now clears both NextRetryAt and RetryNotBefore
	future := now.Add(2 * time.Hour).Unix()
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='retry_wait',next_retry_at=?,retry_not_before=?,retry_count=3 WHERE id=?", future, future, d.ID)
	if err = s.DownloadAction(d.ID, "retry_now"); err != nil {
		t.Fatal(err)
	}
	updated, _ = s.store.Download(d.ID)
	if updated.Status != "queued" || updated.NextRetryAt != 0 || updated.RetryNotBefore != 0 || updated.RetryCount != 0 {
		t.Fatalf("retry_now did not clear cooldown: %+v", updated)
	}
}

func TestOneStepRemoveCancelRaceAndForceRemove(t *testing.T) {
	s, d := retryFixture(t)

	// 1. One-step remove on queued task succeeds directly
	if err := s.DownloadAction(d.ID, "remove"); err != nil {
		t.Fatalf("one-step remove on queued failed: %v", err)
	}
	if _, err := s.store.Download(d.ID); err == nil {
		t.Fatal("queued task still exists after remove")
	}

	// 2. One-step remove on retry_wait succeeds directly
	files, _ := s.store.Search(SearchOptions{Query: "中文"})
	if _, err := s.Queue([]int64{files.Entries[0].ID}); err != nil {
		t.Fatal(err)
	}
	jobs, _ := s.store.Downloads()
	d = jobs[0]
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='retry_wait',next_retry_at=? WHERE id=?", time.Now().Add(time.Hour).Unix(), d.ID)
	if err := s.DownloadAction(d.ID, "remove"); err != nil {
		t.Fatalf("one-step remove on retry_wait failed: %v", err)
	}

	// 3. Cancel -> immediate remove waits cleanly for running transfer without race
	if _, err := s.Queue([]int64{files.Entries[0].ID}); err != nil {
		t.Fatal(err)
	}
	jobs, _ = s.store.Downloads()
	d = jobs[0]
	started := make(chan struct{})
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return blockingDownloadProvider{started: started}, nil
	}
	s.pump()
	<-started
	if err := s.DownloadAction(d.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := s.DownloadAction(d.ID, "remove"); err != nil {
		t.Fatalf("cancel->remove raced: %v", err)
	}
	if _, err := s.store.Download(d.ID); err == nil {
		t.Fatal("canceled task was not removed")
	}

	// 4. force_remove succeeds even if target directory is a non-directory invalid path
	if _, err := s.Queue([]int64{files.Entries[0].ID}); err != nil {
		t.Fatal(err)
	}
	jobs, _ = s.store.Downloads()
	d = jobs[0]
	notADir := filepath.Join(t.TempDir(), "file-blocking-dir")
	_ = os.WriteFile(notADir, []byte("x"), 0600)
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='paused',directory=? WHERE id=?", notADir, d.ID)
	if err := s.DownloadAction(d.ID, "remove"); err == nil {
		t.Fatal("expected normal remove to report unreachable directory error")
	}
	if err := s.DownloadAction(d.ID, "force_remove"); err != nil {
		t.Fatalf("force_remove failed: %v", err)
	}
}

type blockingDownloadProvider struct {
	started chan struct{}
}

func (b blockingDownloadProvider) Scan(context.Context) (cloud.Folder, error) {
	return cloud.Folder{}, nil
}
func (b blockingDownloadProvider) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	_ = root.WriteFile(partial, []byte("partial"), 0600)
	close(b.started)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestQueueDedupChecksLocalFileAndConflictPolicies(t *testing.T) {
	s, source, folder := watchService(t)
	dir := t.TempDir()
	settings := defaultSettings()
	settings.DownloadDir = dir
	settings.PathTemplate = "{filename}"
	settings.Concurrent = 1
	settings.ScanHours = 0
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	// Enqueue and mark completed WITH local file present on disk -> dedup skips
	res, err := s.QueueDownloadsWithOptions(source.ID, []string{"file0001"}, "", "", "rename")
	if err != nil || res.Added != 1 {
		t.Fatalf("initial queue: %+v %v", res, err)
	}
	jobs, _ := s.store.Downloads()
	d := jobs[0]
	localFile := filepath.Join(d.Directory, d.RelativePath)
	if err := os.WriteFile(localFile, []byte("downloaded"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='completed',done=size WHERE id=?", d.ID)

	res, err = s.QueueDownloadsWithOptions(source.ID, []string{"file0001"}, "", "", "rename")
	if err != nil || res.Added != 0 || res.Skipped != 1 {
		t.Fatalf("completed existing file should be skipped: %+v %v", res, err)
	}

	// Delete the completed local file -> re-queueing must now succeed!
	if err = os.Remove(localFile); err != nil {
		t.Fatal(err)
	}
	res, err = s.QueueDownloadsWithOptions(source.ID, []string{"file0001"}, "", "", "rename")
	if err != nil || res.Added != 1 {
		t.Fatalf("deleted completed file should be re-queueable: %+v %v", res, err)
	}

	// Test conflictPolicy='skip' when target exists in overrideDir
	overrideDir := t.TempDir()
	existingPath := filepath.Join(overrideDir, folder.Nodes[2].Name)
	if err = os.WriteFile(existingPath, []byte("keep-me"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err = s.QueueDownloadsWithOptions(source.ID, []string{"file0002"}, overrideDir, "{filename}", "skip")
	if err != nil || res.Added != 0 || res.Skipped != 1 {
		t.Fatalf("skip policy did not skip existing disk file: %+v %v", res, err)
	}

	// Test conflictPolicy='overwrite' targets the existing filename and replaces it on publish
	res, err = s.QueueDownloadsWithOptions(source.ID, []string{"file0002"}, overrideDir, "{filename}", "overwrite")
	if err != nil || res.Added != 1 {
		t.Fatalf("overwrite policy queue failed: %+v %v", res, err)
	}
	jobs, _ = s.store.Downloads()
	var ow Download
	for _, j := range jobs {
		if j.NodeID == "file0002" {
			ow = j
		}
	}
	if ow.RelativePath != folder.Nodes[2].Name || ow.ConflictPolicy != "overwrite" {
		t.Fatalf("overwrite relative path wrong: %+v", ow)
	}
	root, err := os.OpenRoot(overrideDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_ = root.WriteFile(ow.Partial, []byte("new-content"), 0600)
	if err = publishDownloadWithPolicy(context.Background(), root, ow.Partial, ow.RelativePath, ow.ConflictPolicy); err != nil {
		t.Fatalf("overwrite publish failed: %v", err)
	}
	got, _ := os.ReadFile(existingPath)
	if string(got) != "new-content" {
		t.Fatalf("overwrite did not replace content: %q", string(got))
	}
}

func TestDiskFreeSpaceCheckAndVerifyProgress(t *testing.T) {
	s, d := retryFixture(t)
	s.SetDiskSpaceChecker(func(dir string) (uint64, error) {
		return 100, nil // smaller than d.Size (1234)
	})
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return fakeProvider{}, nil
	}
	s.pump()
	await(t, func() bool { job, _ := s.store.Download(d.ID); return job.Status == "failed" })
	job, _ := s.store.Download(d.ID)
	if job.ErrorKind != "local" || !strings.Contains(job.Error, "空间不足") {
		t.Fatalf("expected disk space local error, got %+v", job)
	}

	// Now allow enough space and verify VerifyProgress propagation
	s.SetDiskSpaceChecker(func(dir string) (uint64, error) {
		return 1024 * 1024 * 1024, nil
	})
	verifyingHit := make(chan struct{})
	releaseVerify := make(chan struct{})
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		return verifyProgressProvider{hit: verifyingHit, release: releaseVerify}, nil
	}
	if err := s.DownloadAction(d.ID, "retry_now"); err != nil {
		t.Fatal(err)
	}
	s.pump()
	<-verifyingHit
	payload := s.buildDownloadProgressPayload()
	if payload.Active != 1 || payload.Items[0].Status != "verifying" || payload.Items[0].VerifyDone != 512 || payload.Items[0].VerifyTotal != 1234 {
		close(releaseVerify)
		t.Fatalf("verify progress not propagated: %+v", payload)
	}
	close(releaseVerify)
	await(t, func() bool { job, _ := s.store.Download(d.ID); return job.Status == "completed" })
}

type verifyProgressProvider struct {
	hit     chan struct{}
	release chan struct{}
}

func (v verifyProgressProvider) Scan(context.Context) (cloud.Folder, error) {
	return cloud.Folder{}, nil
}
func (v verifyProgressProvider) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	_ = root.WriteFile(partial, make([]byte, n.Size), 0600)
	progress(n.Size, false)
	if vp := cloud.DownloadVerifyProgress(options); vp != nil {
		vp(512, n.Size)
	}
	close(v.hit)
	<-v.release
	return "SHA256", nil
}

func TestPriorityBatchControlsRemoveScrubAndUpdateSync(t *testing.T) {
	s, source, _ := watchService(t)
	settings := defaultSettings()
	settings.DownloadDir = t.TempDir()
	settings.Concurrent = 1
	settings.ScanHours = 0
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueDownloadsWithOptions(source.ID, []string{"file0001", "file0002"}, "", "", "rename"); err != nil {
		t.Fatal(err)
	}
	jobs, _ := s.store.Downloads()
	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(jobs))
	}
	// Make job 2 higher priority than job 1
	var j1, j2 Download
	for _, j := range jobs {
		if j.NodeID == "file0001" {
			j1 = j
		} else {
			j2 = j
		}
	}
	if err := s.SetDownloadPriority(j2.ID, 10); err != nil {
		t.Fatal(err)
	}
	pending, err := s.store.PendingDownloads(time.Now().Unix(), 10)
	if err != nil || len(pending) != 2 || pending[0].ID != j2.ID {
		t.Fatalf("priority ordering failed: %+v %v", pending, err)
	}

	// PauseAll -> ResumeAll
	if err = s.PauseAll(); err != nil {
		t.Fatal(err)
	}
	if err = s.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	j1Reload, _ := s.store.Download(j1.ID)
	if j1Reload.Status != "queued" {
		t.Fatalf("ResumeAll did not requeue: %+v", j1Reload)
	}

	// BatchDownloadAction pause + RetryAllFailed + ClearDownloads
	if err = s.BatchDownloadAction([]string{j1.ID, j2.ID}, "pause"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.store.DB.Exec("UPDATE downloads SET status='failed',error='boom' WHERE id=?", j1.ID)
	if err = s.RetryAllFailed(); err != nil {
		t.Fatal(err)
	}
	j1Reload, _ = s.store.Download(j1.ID)
	if j1Reload.Status != "queued" {
		t.Fatalf("RetryAllFailed did not queue: %+v", j1Reload)
	}

	// UpdateSource syncs downloads.source_url / source_name AND auto-rescans on MEGA key change!
	var rescanHits atomic.Int32
	s.scanSlots = make(chan struct{}, 2)
	s.newProvider = func(cfg cloud.ClientConfig) (cloud.Provider, error) {
		rescanHits.Add(1)
		return fakeProvider{folder: sampleFolder()}, nil
	}
	newLink := "https://mega.nz/folder/" + source.ID + "#BBBBBBBBBBBBBBBBBBBBBA"
	if err = s.UpdateSource(source.ID, "改名来源", newLink, true); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return rescanHits.Load() >= 1 })
	j1Reload, _ = s.store.Download(j1.ID)
	if j1Reload.SourceName != "改名来源" || j1Reload.SourceURL != newLink {
		t.Fatalf("UpdateSource did not sync download metadata: %+v", j1Reload)
	}

	// RemoveSource cancels pending downloads and scrubs password!
	_, _ = s.store.DB.Exec("UPDATE downloads SET password='encrypted-secret' WHERE source_id=?", source.ID)
	if err = s.RemoveSource(source.ID); err != nil {
		t.Fatal(err)
	}
	j1Reload, _ = s.store.Download(j1.ID)
	if j1Reload.Status != "canceled" || j1Reload.Password != "" {
		t.Fatalf("RemoveSource did not cancel/scrub password: %+v", j1Reload)
	}

	// ClearDownloads removes canceled rows
	cleared, err := s.ClearDownloads([]string{"canceled"})
	if err != nil || cleared != 2 {
		t.Fatalf("ClearDownloads=%d err=%v", cleared, err)
	}
}

func TestPathTemplateNewVariables(t *testing.T) {
	mod := time.Date(2025, 3, 15, 8, 0, 0, 0, time.UTC).Unix()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	e := Entry{
		Name:       "movie.mkv",
		Category:   "video",
		Modified:   mod,
		SourceName: "影库",
		SourceID:   "gd_1",
		Provider:   cloud.ProviderGDrive,
	}
	got, err := renderDownloadPath("{provider}/{category}/{modified_year}/{modified_month}/{modified_date}/{filename}", e, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	want := "Google Drive/video/2025/03/2025-03-15/movie.mkv"
	if filepath.ToSlash(got) != want {
		t.Fatalf("got=%q want=%q", filepath.ToSlash(got), want)
	}
}
