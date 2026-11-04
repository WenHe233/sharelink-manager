package library

import (
	"errors"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

func (s *Service) currentTime() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func retryBackoff(completed int) time.Duration {
	return min(15*time.Minute, 30*time.Second*time.Duration(1<<min(max(completed, 0), 5)))
}

func (s *Store) recoverDownloads() error {
	settings, err := s.Settings()
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE sources SET status=CASE WHEN last_scan>0 THEN 'ready' ELSE 'pending' END WHERE status='scanning';
UPDATE downloads SET status='paused',pause_reason=CASE WHEN pause_reason='manual' THEN 'manual' ELSE 'shutdown' END WHERE status IN ('queued','downloading','verifying','retry_wait');`); err != nil {
		return err
	}
	if !settings.AutoRetry {
		if _, err = tx.Exec("UPDATE downloads SET status='failed',next_retry_at=0,pause_reason='' WHERE status='paused' AND pause_reason='shutdown' AND next_retry_at>0 AND retry_count>0"); err != nil {
			return err
		}
	}
	if settings.ResumeOnStartup {
		_, err = tx.Exec("UPDATE downloads SET status=CASE WHEN next_retry_at>0 OR retry_not_before>? THEN 'retry_wait' ELSE 'queued' END,pause_reason='' WHERE status='paused' AND pause_reason='shutdown'", time.Now().Unix())
	} else {
		_, err = tx.Exec("UPDATE downloads SET error=CASE WHEN error='' THEN '上次退出时任务尚未完成，点击继续恢复' ELSE error END WHERE status='paused' AND pause_reason='shutdown'")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// All callers hold Service.mu. A retry keeps its task ID and partial file.
func (s *Service) finishDownloadLocked(d Download, transferErr error, published, canceled bool) string {
	status, message, kind, reason := "completed", "", "", ""
	next, notBefore, attempts := int64(0), d.RetryNotBefore, d.RetryCount
	if !published && canceled {
		status = "paused"
		reason = "shutdown"
		if run := s.running[d.ID]; run != nil {
			status, reason = run.next, run.pauseReason
		}
	} else if !published && transferErr != nil {
		status, message = "failed", transferErr.Error()
		var retryable bool
		var requested int64
		kind, retryable, requested = cloud.Failure(transferErr)
		notBefore = max(notBefore, requested)
		settings, err := s.store.Settings()
		if err == nil && retryable && settings.AutoRetry && attempts < settings.RetryLimit {
			next = max(s.currentTime().Add(retryBackoff(attempts)).Unix(), notBefore)
			if kind == "quota" && requested == 0 {
				next = max(next, s.currentTime().Add(30*time.Minute).Unix())
			}
			attempts++
			status = "retry_wait"
		}
	}
	_, _ = s.store.DB.Exec("UPDATE downloads SET status=?,error=?,error_kind=?,retry_count=?,next_retry_at=?,retry_not_before=?,pause_reason=?,updated=? WHERE id=?", status, message, kind, attempts, next, notBefore, reason, s.currentTime().Unix(), d.ID)
	return status
}

func (s *Service) nextRetryDelay() (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.store.Settings()
	if err != nil || len(s.running) >= settings.Concurrent {
		return 0, false
	}
	var due int64
	if err = s.store.DB.QueryRow("SELECT coalesce(min(max(next_retry_at,retry_not_before)),0) FROM downloads WHERE status='retry_wait'").Scan(&due); err != nil || due == 0 {
		return 0, false
	}
	return max(time.Second, time.Unix(due, 0).Sub(s.currentTime())), true
}

func (s *Service) SetCloseBehavior(behavior string) error {
	if behavior != "ask" && behavior != "tray" && behavior != "exit" {
		return errors.New("无效的关闭窗口行为")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.store.Settings()
	if err != nil {
		return err
	}
	settings.CloseBehavior = behavior
	return s.store.SaveSettings(settings)
}
