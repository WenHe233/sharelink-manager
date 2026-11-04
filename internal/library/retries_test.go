package library

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func retryFixture(t *testing.T) (*Service, Download) {
	t.Helper()
	s, _, _ := watchService(t)
	settings := defaultSettings()
	settings.DownloadDir, settings.ScanHours, settings.ScanOnStartup, settings.Concurrent = t.TempDir(), 0, false, 1
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	files, _ := s.store.Search(SearchOptions{Query: "中文"})
	if _, err := s.Queue([]int64{files.Entries[0].ID}); err != nil {
		t.Fatal(err)
	}
	jobs, _ := s.store.Downloads()
	t.Cleanup(func() { s.cancel(); s.wg.Wait() })
	return s, jobs[0]
}

func TestRetryBudgetDeadlinesAndPermanentErrors(t *testing.T) {
	s, d := retryFixture(t)
	now := time.Unix(2000000000, 0)
	s.clock = func() time.Time { return now }
	original := d
	for i, delay := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
		if status := s.finishDownloadLocked(d, &cloud.TransferError{Kind: "network", Message: "network unavailable"}, false, false); status != "retry_wait" {
			t.Fatal(status)
		}
		d, _ = s.store.Download(d.ID)
		if d.RetryCount != i+1 || d.NextRetryAt != now.Add(delay).Unix() || d.Partial != original.Partial || d.RelativePath != original.RelativePath {
			t.Fatal(d)
		}
		now = now.Add(delay)
	}
	if s.finishDownloadLocked(d, &cloud.TransferError{Kind: "server", Message: "busy"}, false, false) != "failed" {
		t.Fatal("retry budget exceeded")
	}
	d, _ = s.store.Download(d.ID)
	if d.RetryCount != 5 || d.NextRetryAt != 0 {
		t.Fatal(d)
	}
	if retryBackoff(19) != 15*time.Minute {
		t.Fatal("backoff cap")
	}
	if err := s.DownloadAction(d.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	d, _ = s.store.Download(d.ID)
	if d.RetryCount != 0 || d.Status != "queued" {
		t.Fatal("manual retry did not reset budget")
	}
	for _, kind := range []string{"auth", "missing", "changed", "integrity", "local", "protocol"} {
		if s.finishDownloadLocked(d, &cloud.TransferError{Kind: kind, Message: kind}, false, false) != "failed" {
			t.Fatal("permanent error retried", kind)
		}
	}
}

func TestServerCooldownSurvivesPauseCancelAndManualRetry(t *testing.T) {
	s, d := retryFixture(t)
	now := time.Unix(2000000000, 0)
	s.clock = func() time.Time { return now }
	deadline := now.Add(time.Hour).Unix()
	s.finishDownloadLocked(d, &cloud.TransferError{Kind: "quota", Message: "quota", NotBefore: deadline}, false, false)
	for _, action := range []string{"pause", "resume", "cancel", "resume"} {
		if err := s.DownloadAction(d.ID, action); err != nil {
			t.Fatal(err)
		}
		d, _ = s.store.Download(d.ID)
		if d.RetryNotBefore != deadline {
			t.Fatal("cooldown lost")
		}
		if action == "resume" && (d.Status != "retry_wait" || d.NextRetryAt != deadline) {
			t.Fatal("manual action bypassed cooldown", d)
		}
		if action == "resume" && d.RetryCount > 0 && (d.Error != "quota" || d.ErrorKind != "quota") {
			t.Fatal("resuming a waiting task lost the failure reason", d)
		}
	}
	if err := s.PauseAll(); err != nil {
		t.Fatal(err)
	}
	d, _ = s.store.Download(d.ID)
	if d.Status != "paused" || d.PauseReason != "manual" {
		t.Fatal("pause-all missed waiting retry")
	}
	d.RetryCount, d.RetryNotBefore = 0, 0
	s.finishDownloadLocked(d, &cloud.TransferError{Kind: "quota", Message: "quota"}, false, false)
	d, _ = s.store.Download(d.ID)
	if d.NextRetryAt != now.Add(30*time.Minute).Unix() {
		t.Fatal("missing quota fallback")
	}
}

func TestDisablingRetryDoesNotResurrectHistoricalFailures(t *testing.T) {
	s, d := retryFixture(t)
	s.finishDownloadLocked(d, &cloud.TransferError{Kind: "network", Message: "offline"}, false, false)
	settings, _ := s.GetSettings()
	settings.AutoRetry = false
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	d, _ = s.store.Download(d.ID)
	if d.Status != "failed" || d.NextRetryAt != 0 || d.Error != "offline" {
		t.Fatal(d)
	}
	settings.AutoRetry = true
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	s.pump()
	d, _ = s.store.Download(d.ID)
	if d.Status != "failed" {
		t.Fatal("enabling retry resurrected a failure")
	}
	settings.RetryLimit = 0
	if err := s.SaveSettings(settings); err == nil {
		t.Fatal("accepted invalid retry limit")
	}
	settings.RetryLimit, settings.DownloadLimitKiBps = 5, -1
	if err := s.SaveSettings(settings); err == nil {
		t.Fatal("accepted negative bandwidth")
	}
}

type retryProvider struct {
	calls     *atomic.Int32
	failFirst bool
}

func (p retryProvider) Scan(context.Context) (cloud.Folder, error) {
	return cloud.Folder{}, errors.New("unused")
}
func (p retryProvider) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	if p.calls.Add(1) == 1 && p.failFirst {
		return "", &cloud.TransferError{Kind: "network", Message: "offline"}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := root.WriteFile(partial, make([]byte, n.Size), 0600); err != nil {
		return "", err
	}
	progress(n.Size, true)
	return "test", nil
}

func useRetryProvider(t *testing.T, s *Service, d Download, fail bool) *atomic.Int32 {
	t.Helper()
	calls := &atomic.Int32{}
	_, err := s.store.DB.Exec("UPDATE downloads SET provider='onedrive_share',source_url='https://example.sharepoint.com/:f:/test' WHERE id=?", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.newOneDrive = func(cloud.Link, string, string) (cloud.Provider, error) { return retryProvider{calls, fail}, nil }
	return calls
}

func TestRetryReleasesSlotAndKeepsTaskIdentity(t *testing.T) {
	s, d := retryFixture(t)
	clock := &atomic.Int64{}
	clock.Store(2000000000)
	s.clock = func() time.Time { return time.Unix(clock.Load(), 0) }
	calls := useRetryProvider(t, s, d, true)
	s.pump()
	await(t, func() bool { job, _ := s.store.Download(d.ID); return job.Status == "retry_wait" })
	s.mu.Lock()
	running := len(s.running)
	s.mu.Unlock()
	if running != 0 {
		t.Fatal("retry occupied a transfer slot")
	}
	if delay, ok := s.nextRetryDelay(); !ok || delay != 30*time.Second {
		t.Fatal(delay, ok)
	}
	s.pump()
	if calls.Load() != 1 {
		t.Fatal("retry ran before its deadline")
	}
	clock.Add(30)
	s.pump()
	await(t, func() bool { job, _ := s.store.Download(d.ID); return job.Status == "completed" })
	jobs, _ := s.store.Downloads()
	if calls.Load() != 2 || len(jobs) != 1 || jobs[0].ID != d.ID || jobs[0].Partial != d.Partial {
		t.Fatal("retry changed task identity")
	}
}

func TestRetryTimerRunsWithoutFrontend(t *testing.T) {
	s, d := retryFixture(t)
	useRetryProvider(t, s, d, false)
	_, err := s.store.DB.Exec("UPDATE downloads SET status='retry_wait',next_retry_at=?,retry_count=1 WHERE id=?", time.Now().Add(time.Second).Unix(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.wg.Add(1)
	go s.loop()
	await(t, func() bool { job, _ := s.store.Download(d.ID); return job.Status == "completed" })
}

func TestStartupRecoveryPreservesManualDecisions(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(map[bool]string{false: "paused", true: "resume"}[resume], func(t *testing.T) {
			s, d := retryFixture(t)
			settings, _ := s.GetSettings()
			settings.ResumeOnStartup = resume
			if err := s.SaveSettings(settings); err != nil {
				t.Fatal(err)
			}
			for _, scenario := range []struct {
				status, reason string
				due            int64
				want           string
			}{
				{"downloading", "", 0, "queued"}, {"queued", "", 0, "queued"},
				{"retry_wait", "", time.Now().Add(time.Hour).Unix(), "retry_wait"},
				{"paused", "manual", 0, "paused"}, {"downloading", "manual", 0, "paused"},
				{"canceled", "", 0, "canceled"}, {"failed", "", 0, "failed"},
			} {
				_, err := s.store.DB.Exec("UPDATE downloads SET status=?,pause_reason=?,next_retry_at=?,retry_count=2 WHERE id=?", scenario.status, scenario.reason, scenario.due, d.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.store.recoverDownloads(); err != nil {
					t.Fatal(err)
				}
				job, _ := s.store.Download(d.ID)
				want := scenario.want
				if !resume && (want == "queued" || want == "retry_wait") {
					want = "paused"
				}
				if job.Status != want || job.NextRetryAt != scenario.due || job.RetryCount != 2 {
					t.Fatalf("%+v -> %+v", scenario, job)
				}
			}
		})
	}
}

func TestTransferMigrationDefaultsAndGracefulShutdown(t *testing.T) {
	s, d := retryFixture(t)
	_, err := s.store.DB.Exec(`DELETE FROM settings; INSERT INTO settings(id,value) VALUES(1,'{"theme":"dark","concurrent":1,"scanHours":0,"scanOnStartup":false}');
DROP INDEX downloads_retry; ALTER TABLE downloads DROP COLUMN retry_count; ALTER TABLE downloads DROP COLUMN next_retry_at;
ALTER TABLE downloads DROP COLUMN retry_not_before; ALTER TABLE downloads DROP COLUMN error_kind; ALTER TABLE downloads DROP COLUMN pause_reason; PRAGMA user_version=5;`)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateTransfers(s.store.DB); err != nil {
		t.Fatal(err)
	}
	settings, err := s.GetSettings()
	if err != nil || !settings.AutoRetry || settings.RetryLimit != 5 || settings.CloseBehavior != "ask" || settings.ResumeOnStartup || settings.DownloadLimitKiBps != 0 {
		t.Fatal(settings, err)
	}
	job, err := s.store.Download(d.ID)
	if err != nil || job.RelativePath != d.RelativePath || job.Partial != d.Partial || job.RetryCount != 0 {
		t.Fatal(job, err)
	}
	s.Close()
	s.Close()
	reopened, err := OpenStore(s.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	job, err = reopened.Download(d.ID)
	if err != nil || job.Status != "paused" || job.PauseReason != "shutdown" {
		t.Fatal(job, err)
	}
}
