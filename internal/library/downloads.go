package library

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

const downloadColumns = `id,source_id,source_name,node_id,name,path,directory,relative_path,partial,size,done,status,error,created,updated,key,folder_id,provider,source_url,password,version,remote_data,verification`
const downloadSelectColumns = downloadColumns + `,retry_count,next_retry_at,retry_not_before,error_kind,pause_reason,priority,watch_id,conflict_policy`

const progressDBFlushInterval = 2500 * time.Millisecond

func scanDownload(row scanner) (Download, error) {
	var d Download
	err := row.Scan(
		&d.ID, &d.SourceID, &d.SourceName, &d.NodeID, &d.Name, &d.Path, &d.Directory,
		&d.RelativePath, &d.Partial, &d.Size, &d.Done, &d.Status, &d.Error, &d.Created,
		&d.Updated, &d.Key, &d.FolderID, &d.Provider, &d.SourceURL, &d.Password,
		&d.Version, &d.RemoteData, &d.Verification, &d.RetryCount, &d.NextRetryAt,
		&d.RetryNotBefore, &d.ErrorKind, &d.PauseReason, &d.Priority, &d.WatchID, &d.ConflictPolicy,
	)
	if err == nil && d.ConflictPolicy == "" {
		d.ConflictPolicy = "rename"
	}
	return d, err
}

func (s *Store) Downloads() ([]Download, error) {
	rows, err := s.readDB().Query("SELECT " + downloadSelectColumns + " FROM downloads ORDER BY created DESC,rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Download{}
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

func (s *Store) Download(id string) (Download, error) {
	return scanDownload(s.readDB().QueryRow("SELECT "+downloadSelectColumns+" FROM downloads WHERE id=?", id))
}

func (s *Store) PendingDownloads(now int64, limit int) ([]Download, error) {
	if limit <= 0 {
		limit = 8
	}
	rows, err := s.readDB().Query(`SELECT `+downloadSelectColumns+` FROM downloads
WHERE status IN ('queued','retry_wait') AND max(next_retry_at,retry_not_before) <= ?
ORDER BY priority DESC, created ASC, rowid ASC LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Download{}
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

func SafeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRightFunc(name, func(r rune) bool { return r == '.' || unicode.IsSpace(r) })
	if name == "" || name == "." || name == ".." {
		name = "未命名"
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CLOCK$" || (len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9') {
		name = "_" + name
	}
	runes := []rune(name)
	if len(runes) > 120 {
		name = string(runes[:100]) + "_" + string(runes[len(runes)-15:])
	}
	return name
}

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func normalizeConflictPolicy(policy string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(policy))
	if p == "" {
		return "rename", nil
	}
	switch p {
	case "rename", "skip", "overwrite":
		return p, nil
	default:
		return "", errors.New("无效的文件冲突策略，仅支持 rename、skip 或 overwrite")
	}
}

func formatBytesSimple(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	v := float64(b)
	for _, u := range units {
		v /= 1024
		if v < 1024 || u == units[len(units)-1] {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return fmt.Sprintf("%d B", b)
}

func (s *Service) resolveEntriesByIDs(ids []int64) ([]Entry, error) {
	files := []Entry{}
	seen := map[int64]bool{}
	for _, id := range ids {
		entry, err := s.store.Entry(id)
		if err != nil {
			return nil, errors.New("选中的文件已不在索引中，请刷新列表")
		}
		children := []Entry{entry}
		if entry.Directory {
			children, err = s.store.Descendants(entry)
			if err != nil {
				return nil, err
			}
		}
		for _, e := range children {
			if !seen[e.ID] {
				seen[e.ID] = true
				files = append(files, e)
			}
		}
	}
	if len(files) == 0 && len(ids) > 0 {
		return nil, errors.New("所选文件夹内没有文件")
	}
	return files, nil
}

func (s *Service) resolveEntriesByNodeIDs(sourceID string, nodeIDs []string) ([]Entry, error) {
	source, err := s.store.Source(sourceID)
	if err != nil {
		return nil, errors.New("分享来源不存在")
	}
	files := []Entry{}
	seen := map[int64]bool{}
	for _, nodeID := range nodeIDs {
		nodeID = strings.TrimSpace(nodeID)
		var children []Entry
		if nodeID == "" || (source.RootID != "" && nodeID == source.RootID) {
			if source.RootID == "" {
				return nil, errors.New("请先完成来源扫描")
			}
			children, err = s.store.Descendants(Entry{SourceID: sourceID, NodeID: source.RootID, Directory: true})
			if err != nil {
				return nil, err
			}
		} else {
			entry, scanErr := scanEntry(s.store.readDB().QueryRow("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.source_id=? AND e.node_id=?", sourceID, nodeID))
			if scanErr != nil {
				return nil, errors.New("选中的文件已不在索引中，请刷新列表")
			}
			if entry.Directory {
				children, err = s.store.Descendants(entry)
				if err != nil {
					return nil, err
				}
			} else {
				children = []Entry{entry}
			}
		}
		for _, e := range children {
			if !seen[e.ID] {
				seen[e.ID] = true
				files = append(files, e)
			}
		}
	}
	if len(files) == 0 && len(nodeIDs) > 0 {
		return nil, errors.New("所选文件夹内没有文件")
	}
	return files, nil
}

func (s *Service) Queue(ids []int64) (QueueResult, error) {
	if len(ids) == 0 {
		return QueueResult{}, errors.New("请先选择文件或文件夹")
	}
	if s.ctx.Err() != nil {
		return QueueResult{}, errors.New("软件正在退出")
	}
	settings, err := s.store.Settings()
	if err != nil {
		return QueueResult{}, err
	}
	files, err := s.resolveEntriesByIDs(ids)
	if err != nil {
		return QueueResult{}, err
	}
	return s.queuePrepared(files, settings.DownloadDir, settings.PathTemplate, "rename", nil, nil, false)
}

func (s *Service) QueueDownloadsWithOptions(sourceID string, nodeIDs []string, overrideDir, overrideTemplate, conflictPolicy string) (QueueResult, error) {
	if strings.TrimSpace(sourceID) == "" || len(nodeIDs) == 0 {
		return QueueResult{}, errors.New("请先选择文件或文件夹")
	}
	if s.ctx.Err() != nil {
		return QueueResult{}, errors.New("软件正在退出")
	}
	policy, err := normalizeConflictPolicy(conflictPolicy)
	if err != nil {
		return QueueResult{}, err
	}
	settings, err := s.store.Settings()
	if err != nil {
		return QueueResult{}, err
	}
	downloadDir := settings.DownloadDir
	if strings.TrimSpace(overrideDir) != "" {
		downloadDir = overrideDir
	}
	pathTemplate := settings.PathTemplate
	if strings.TrimSpace(overrideTemplate) != "" {
		pathTemplate = overrideTemplate
	}
	files, err := s.resolveEntriesByNodeIDs(sourceID, nodeIDs)
	if err != nil {
		return QueueResult{}, err
	}
	return s.queuePrepared(files, downloadDir, pathTemplate, policy, nil, nil, false)
}

// queueLocked is retained for internal watch processing and direct unit tests that already hold s.mu.
func (s *Service) queueLocked(ids []int64, watch *Watch, finalize func(*sql.Tx, QueueResult) error) (QueueResult, error) {
	if s.ctx.Err() != nil {
		return QueueResult{}, errors.New("软件正在退出")
	}
	settings, err := s.store.Settings()
	if err != nil {
		return QueueResult{}, err
	}
	downloadDir := settings.DownloadDir
	pathTemplate := settings.PathTemplate
	if watch != nil {
		downloadDir = watch.DownloadDir
		if watch.PathTemplate != "" {
			pathTemplate = watch.PathTemplate
		}
	}
	files, err := s.resolveEntriesByIDs(ids)
	if err != nil {
		return QueueResult{}, err
	}
	return s.queuePrepared(files, downloadDir, pathTemplate, "rename", watch, finalize, true)
}

func (s *Service) queuePrepared(files []Entry, downloadDir, pathTemplate, conflictPolicy string, watch *Watch, finalize func(*sql.Tx, QueueResult) error, alreadyLocked bool) (QueueResult, error) {
	result := QueueResult{}
	if s.ctx.Err() != nil {
		return result, errors.New("软件正在退出")
	}
	pathTemplate = normalizePathTemplate(pathTemplate)
	if err := validatePathTemplate(pathTemplate); err != nil {
		return result, err
	}
	downloadDir = filepath.Clean(strings.TrimSpace(downloadDir))
	if !filepath.IsAbs(downloadDir) {
		return result, errors.New("请先设置下载目录")
	}
	if err := os.MkdirAll(downloadDir, 0700); err != nil {
		return result, fmt.Errorf("无法创建下载目录：%w", err)
	}
	root, err := os.OpenRoot(downloadDir)
	if err != nil {
		return result, err
	}
	defer root.Close()

	if !alreadyLocked {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil {
			return result, errors.New("软件正在退出")
		}
	}

	tx, err := s.store.DB.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	parentCache := newParentPathCache()
	type sourceMeta struct {
		folderID, sourceURL, password string
	}
	sourceCache := map[string]sourceMeta{}
	now := s.currentTime()
	watchID := ""
	if watch != nil {
		watchID = watch.ID
	}

	for _, e := range files {
		parents, pathErr := parentCache.parentsFor(tx, e)
		if pathErr != nil {
			return result, pathErr
		}
		target, pathErr := renderDownloadPath(pathTemplate, e, parents, watch, now)
		if pathErr != nil {
			return result, pathErr
		}

		// Queue dedup: skip active/queued/paused/failed duplicates AND completed downloads whose file still exists on disk.
		// If a completed download's local file was deleted by the user, allow re-queueing!
		dupRows, dupErr := tx.Query(
			`SELECT status, relative_path FROM downloads
WHERE source_id=? AND node_id=? AND version=? AND size=? AND directory=? COLLATE NOCASE
  AND (target_path=? COLLATE NOCASE OR (target_path='' AND ?))
  AND status NOT IN ('canceled')`,
			e.SourceID, e.NodeID, e.Version, e.Size, downloadDir, target, pathTemplate == DefaultPathTemplate,
		)
		if dupErr != nil {
			return result, dupErr
		}
		duplicated := false
		for dupRows.Next() {
			var st, relPath string
			if scanErr := dupRows.Scan(&st, &relPath); scanErr != nil {
				dupRows.Close()
				return result, scanErr
			}
			if st != "completed" {
				duplicated = true
				break
			}
			// Completed download: verify local file still exists before skipping!
			if _, statErr := root.Stat(relPath); statErr == nil {
				duplicated = true
				break
			}
		}
		if err = dupRows.Err(); err != nil {
			dupRows.Close()
			return result, err
		}
		dupRows.Close()
		if duplicated {
			result.Skipped++
			continue
		}

		meta, ok := sourceCache[e.SourceID]
		if !ok {
			if err = tx.QueryRow("SELECT id,url,password FROM sources WHERE id=?", e.SourceID).Scan(&meta.folderID, &meta.sourceURL, &meta.password); err != nil {
				return result, err
			}
			sourceCache[e.SourceID] = meta
		}

		// Skip conflict policy: if target already exists on disk, skip without enqueueing.
		if conflictPolicy == "skip" {
			if _, statErr := root.Stat(target); statErr == nil {
				result.Skipped++
				continue
			} else if !os.IsNotExist(statErr) {
				return result, statErr
			}
		}

		relative := target
		for collision := 0; ; collision++ {
			var reserved int
			if conflictPolicy == "overwrite" {
				// Overwrite still avoids colliding with another in-flight/pending download reserving the exact path.
				if err = tx.QueryRow("SELECT count(*) FROM downloads WHERE directory=? COLLATE NOCASE AND relative_path=? COLLATE NOCASE AND status NOT IN ('completed','canceled')", downloadDir, relative).Scan(&reserved); err != nil {
					return result, err
				}
				if reserved == 0 {
					break
				}
			} else {
				if err = tx.QueryRow("SELECT count(*) FROM downloads WHERE directory=? COLLATE NOCASE AND relative_path=? COLLATE NOCASE AND status NOT IN ('completed','canceled')", downloadDir, relative).Scan(&reserved); err != nil {
					return result, err
				}
				// Also avoid reusing a completed download's path if that file is still on disk (handled by root.Stat).
				_, statErr := root.Stat(relative)
				if os.IsNotExist(statErr) && reserved == 0 {
					break
				}
				if statErr != nil && !os.IsNotExist(statErr) {
					return result, statErr
				}
			}
			ext := filepath.Ext(target)
			base := strings.TrimSuffix(filepath.Base(target), ext)
			relative = filepath.Join(filepath.Dir(target), fmt.Sprintf("%s (%s-%d)%s", base, SafeName(e.NodeID), collision+1, ext))
			if collision >= 1000 {
				return result, errors.New("下载目录中存在过多同名文件")
			}
		}

		id := newID()
		created := now.Unix()
		partial := filepath.Join(filepath.Dir(relative), ".sharelink-"+id+".part")
		_, err = tx.Exec(
			`INSERT INTO downloads(`+downloadColumns+`,target_path,priority,watch_id,conflict_policy) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, e.SourceID, e.SourceName, e.NodeID, e.Name, e.Path, downloadDir, relative, partial,
			e.Size, 0, "queued", "", created, created, e.Key, meta.folderID, e.Provider, meta.sourceURL,
			meta.password, e.Version, e.RemoteData, "", target, 0, watchID, conflictPolicy,
		)
		if err != nil {
			return result, err
		}
		result.Added++
	}

	if finalize != nil {
		if err = finalize(tx, result); err != nil {
			return QueueResult{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return QueueResult{}, err
	}
	if result.Added > 0 {
		s.wake()
		s.emit("downloads:changed", nil)
	}
	return result, nil
}

// cleanCorruptPartialIfNeeded removes corrupt (.part for integrity failure) or oversized partial files
// and returns true if done should be reset to 0.
func cleanCorruptPartialIfNeeded(d Download) bool {
	if d.Directory == "" || d.Partial == "" {
		return d.ErrorKind == "integrity"
	}
	needDelete := d.ErrorKind == "integrity"
	root, err := os.OpenRoot(d.Directory)
	if err != nil {
		return needDelete
	}
	defer root.Close()
	if !needDelete {
		if info, statErr := root.Stat(d.Partial); statErr == nil && info.Size() > d.Size {
			needDelete = true
		}
	}
	if needDelete {
		_ = root.Remove(d.Partial)
		return true
	}
	return false
}

func (s *Service) DownloadAction(id, action string) error {
	err := s.downloadActionInternal(id, action, true)
	return err
}

func (s *Service) downloadActionInternal(id, action string, emitEvent bool) error {
	s.mu.Lock()
	d, err := s.store.Download(id)
	if err != nil {
		s.mu.Unlock()
		return errors.New("下载任务不存在")
	}
	running := s.running[id]
	switch action {
	case "pause":
		if running != nil {
			running.next = "paused"
			running.pauseReason = "manual"
			_, err = s.store.DB.Exec("UPDATE downloads SET pause_reason='manual' WHERE id=?", id)
			running.cancel()
		} else if d.Status == "queued" || d.Status == "retry_wait" || d.Status == "paused" {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='paused',pause_reason='manual' WHERE id=?", id)
		}
		s.mu.Unlock()
	case "resume":
		if running != nil || d.Status == "completed" || d.Status == "queued" || d.Status == "retry_wait" {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		resetDone := cleanCorruptPartialIfNeeded(d)
		s.mu.Lock()
		// Reload in case status changed while cleaning partial file.
		d, err = s.store.Download(id)
		if err != nil {
			s.mu.Unlock()
			return errors.New("下载任务不存在")
		}
		if s.running[id] != nil || d.Status == "completed" || d.Status == "queued" || d.Status == "retry_wait" {
			s.mu.Unlock()
			return nil
		}
		count, due := d.RetryCount, max(d.NextRetryAt, d.RetryNotBefore)
		if d.Status == "failed" || d.Status == "canceled" {
			count, due = 0, d.RetryNotBefore
		}
		status := "queued"
		message, kind := "", ""
		if due > s.currentTime().Unix() {
			status = "retry_wait"
			message, kind = d.Error, d.ErrorKind
		} else {
			due = 0
		}
		if resetDone {
			_, err = s.store.DB.Exec("UPDATE downloads SET status=?,error=?,error_kind=?,pause_reason='',retry_count=?,next_retry_at=?,done=0,updated=? WHERE id=?", status, message, kind, count, due, s.currentTime().Unix(), id)
		} else {
			_, err = s.store.DB.Exec("UPDATE downloads SET status=?,error=?,error_kind=?,pause_reason='',retry_count=?,next_retry_at=?,updated=? WHERE id=?", status, message, kind, count, due, s.currentTime().Unix(), id)
		}
		s.mu.Unlock()
		s.wake()
	case "retry_now":
		if running != nil || d.Status == "completed" {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		resetDone := cleanCorruptPartialIfNeeded(d)
		s.mu.Lock()
		if s.running[id] != nil {
			s.mu.Unlock()
			return nil
		}
		if resetDone {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='queued',error='',error_kind='',pause_reason='',retry_count=0,next_retry_at=0,retry_not_before=0,done=0,updated=? WHERE id=?", s.currentTime().Unix(), id)
		} else {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='queued',error='',error_kind='',pause_reason='',retry_count=0,next_retry_at=0,retry_not_before=0,updated=? WHERE id=?", s.currentTime().Unix(), id)
		}
		s.mu.Unlock()
		s.wake()
	case "cancel":
		if d.Status == "completed" {
			s.mu.Unlock()
			return nil
		}
		if running != nil {
			running.next = "canceled"
			running.pauseReason = ""
			_, err = s.store.DB.Exec("UPDATE downloads SET status='canceled',pause_reason='',next_retry_at=0 WHERE id=?", id)
			running.cancel()
		} else {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='canceled',error='',error_kind='',pause_reason='',next_retry_at=0 WHERE id=?", id)
		}
		s.mu.Unlock()
	case "remove", "force_remove":
		force := action == "force_remove"
		if running != nil {
			if !force && running.next != "canceled" {
				s.mu.Unlock()
				return errors.New("请先暂停或取消该任务，再移除")
			}
			if force {
				running.next = "canceled"
				running.pauseReason = ""
				running.cancel()
			}
			waitCh := running.doneCh
			s.mu.Unlock()
			if waitCh != nil {
				timer := time.NewTimer(5 * time.Second)
				select {
				case <-waitCh:
				case <-timer.C:
				}
				timer.Stop()
			}
			s.mu.Lock()
			if s.running[id] != nil && !force {
				s.mu.Unlock()
				return errors.New("任务正在停止，请稍后再试")
			}
			d, err = s.store.Download(id)
			if err != nil {
				s.mu.Unlock()
				return nil
			}
		}
		// One-step remove is allowed for queued, retry_wait, paused, failed, canceled, completed!
		s.mu.Unlock()
		if d.Status != "completed" && d.Directory != "" && d.Partial != "" {
			root, openErr := os.OpenRoot(d.Directory)
			if openErr == nil {
				removeErr := root.Remove(d.Partial)
				root.Close()
				if removeErr != nil && !os.IsNotExist(removeErr) && !force {
					return removeErr
				}
			} else if !os.IsNotExist(openErr) && !force {
				return openErr
			}
		}
		s.mu.Lock()
		_, err = s.store.DB.Exec("DELETE FROM downloads WHERE id=?", id)
		s.mu.Unlock()
	default:
		s.mu.Unlock()
		return errors.New("未知的任务操作")
	}
	if err == nil && emitEvent {
		s.emit("downloads:changed", nil)
	}
	return err
}

func (s *Service) BatchDownloadAction(ids []string, action string) error {
	if len(ids) == 0 {
		return nil
	}
	var firstErr error
	for _, id := range ids {
		if err := s.downloadActionInternal(id, action, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.emit("downloads:changed", nil)
	return firstErr
}

func (s *Service) SetDownloadPriority(id string, priority int) error {
	if priority < -100 {
		priority = -100
	}
	if priority > 100 {
		priority = 100
	}
	s.mu.Lock()
	res, err := s.store.DB.Exec("UPDATE downloads SET priority=?,updated=? WHERE id=?", priority, s.currentTime().Unix(), id)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("下载任务不存在")
	}
	s.wake()
	s.emit("downloads:changed", nil)
	return nil
}

func (s *Service) PauseAll() error {
	s.mu.Lock()
	for _, run := range s.running {
		run.next = "paused"
		run.pauseReason = "manual"
		run.cancel()
	}
	_, err := s.store.DB.Exec("UPDATE downloads SET pause_reason='manual' WHERE status IN ('queued','retry_wait','downloading','verifying'); UPDATE downloads SET status='paused' WHERE status IN ('queued','retry_wait')")
	s.mu.Unlock()
	if err == nil {
		s.emit("downloads:changed", nil)
	}
	return err
}

func (s *Service) ResumeAll() error {
	now := s.currentTime().Unix()
	s.mu.Lock()
	_, err := s.store.DB.Exec(`UPDATE downloads
SET status=CASE WHEN max(next_retry_at,retry_not_before)>? THEN 'retry_wait' ELSE 'queued' END,
    pause_reason='',
    next_retry_at=CASE WHEN max(next_retry_at,retry_not_before)>? THEN max(next_retry_at,retry_not_before) ELSE 0 END,
    updated=?
WHERE status='paused'`, now, now, now)
	s.mu.Unlock()
	if err == nil {
		s.wake()
		s.emit("downloads:changed", nil)
	}
	return err
}

func (s *Service) RetryAllFailed() error {
	rows, err := s.store.readDB().Query("SELECT " + downloadSelectColumns + " FROM downloads WHERE status='failed'")
	if err != nil {
		return err
	}
	var failed []Download
	for rows.Next() {
		d, scanErr := scanDownload(rows)
		if scanErr == nil {
			failed = append(failed, d)
		}
	}
	rows.Close()
	if len(failed) == 0 {
		return nil
	}
	resetIDs := map[string]bool{}
	for _, d := range failed {
		if cleanCorruptPartialIfNeeded(d) {
			resetIDs[d.ID] = true
		}
	}
	now := s.currentTime().Unix()
	s.mu.Lock()
	tx, err := s.store.DB.Begin()
	if err == nil {
		for _, d := range failed {
			status := "queued"
			due := int64(0)
			if d.RetryNotBefore > now {
				status = "retry_wait"
				due = d.RetryNotBefore
			}
			if resetIDs[d.ID] {
				_, err = tx.Exec("UPDATE downloads SET status=?,error='',error_kind='',pause_reason='',retry_count=0,next_retry_at=?,done=0,updated=? WHERE id=? AND status='failed'", status, due, now, d.ID)
			} else {
				_, err = tx.Exec("UPDATE downloads SET status=?,error='',error_kind='',pause_reason='',retry_count=0,next_retry_at=?,updated=? WHERE id=? AND status='failed'", status, due, now, d.ID)
			}
			if err != nil {
				break
			}
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	s.mu.Unlock()
	if err == nil {
		s.wake()
		s.emit("downloads:changed", nil)
	}
	return err
}

func (s *Service) ClearDownloads(statuses []string) (int64, error) {
	if len(statuses) == 0 {
		statuses = []string{"completed", "canceled"}
	}
	allowed := map[string]bool{"completed": true, "failed": true, "canceled": true}
	clean := []string{}
	seen := map[string]bool{}
	for _, st := range statuses {
		st = strings.TrimSpace(strings.ToLower(st))
		if !allowed[st] {
			return 0, fmt.Errorf("不能批量清理状态为 %q 的任务", st)
		}
		if !seen[st] {
			seen[st] = true
			clean = append(clean, st)
		}
	}
	placeholders := strings.Repeat("?,", len(clean))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(clean))
	for i, st := range clean {
		args[i] = st
	}

	// Best-effort remove .part files for non-completed rows being cleared.
	if rows, err := s.store.readDB().Query("SELECT directory,partial FROM downloads WHERE status<>'completed' AND status IN ("+placeholders+")", args...); err == nil {
		type partTarget struct{ dir, partial string }
		var parts []partTarget
		for rows.Next() {
			var p partTarget
			if scanErr := rows.Scan(&p.dir, &p.partial); scanErr == nil && p.dir != "" && p.partial != "" {
				parts = append(parts, p)
			}
		}
		rows.Close()
		for _, p := range parts {
			if root, openErr := os.OpenRoot(p.dir); openErr == nil {
				_ = root.Remove(p.partial)
				root.Close()
			}
		}
	}

	s.mu.Lock()
	res, err := s.store.DB.Exec("DELETE FROM downloads WHERE status IN ("+placeholders+")", args...)
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.emit("downloads:changed", nil)
	}
	return n, nil
}

func (s *Service) pump() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	settings, err := s.store.RawSettings()
	if err != nil {
		return
	}
	slots := settings.Concurrent - len(s.running)
	if slots <= 0 {
		return
	}
	jobs, err := s.store.PendingDownloads(s.currentTime().Unix(), slots+len(s.running)+4)
	if err != nil {
		return
	}
	started := false
	for _, d := range jobs {
		if len(s.running) >= settings.Concurrent {
			break
		}
		if _, exists := s.running[d.ID]; exists {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		run := &transfer{
			cancel:      cancel,
			doneCh:      make(chan struct{}),
			next:        "paused",
			pauseReason: "shutdown",
			sourceID:    d.SourceID,
			status:      "downloading",
			done:        d.Done,
			size:        d.Size,
		}
		s.running[d.ID] = run
		_, err = s.store.DB.Exec("UPDATE downloads SET status='downloading',error='',error_kind='',pause_reason='',next_retry_at=0 WHERE id=?", d.ID)
		if err != nil {
			cancel()
			close(run.doneCh)
			delete(s.running, d.ID)
			continue
		}
		started = true
		s.wg.Add(1)
		if s.limiter == nil {
			s.limiter = cloud.NewBandwidthLimiter(settings.DownloadLimitKiBps * 1024)
		}
		go s.download(ctx, run, d, settings.ProxyURL, settings.GoogleDriveAPIKey, s.limiter)
	}
	if started {
		s.emit("downloads:changed", nil)
	}
}

func (s *Service) download(ctx context.Context, run *transfer, d Download, proxy, apiKey string, limiter *cloud.BandwidthLimiter) {
	defer s.wg.Done()
	defer close(run.doneCh)

	sourceID := d.SourceID
	if sourceID == "" {
		sourceID = d.FolderID
	}
	client, err := s.providerWithAPIKey(Source{ID: sourceID, URL: d.SourceURL, Provider: d.Provider, Password: d.Password}, proxy, apiKey)
	var root *os.Root
	if err == nil {
		root, err = os.OpenRoot(d.Directory)
		if err != nil {
			err = cloud.LocalError(err, fmt.Sprintf("无法打开下载目录（%s）", d.Directory))
		}
	}
	if root != nil {
		defer root.Close()
	}
	if err == nil {
		if mkErr := root.MkdirAll(filepath.Dir(d.RelativePath), 0700); mkErr != nil {
			err = cloud.LocalError(mkErr, "无法创建本地下载子目录")
		}
	}
	if err == nil && d.Size > 0 {
		s.mu.Lock()
		diskCheck := s.diskFreeSpace
		s.mu.Unlock()
		if diskCheck != nil {
			var existingPart int64
			if info, statErr := root.Stat(d.Partial); statErr == nil && info.Mode().IsRegular() && info.Size() <= d.Size {
				existingPart = info.Size()
			}
			needed := d.Size - existingPart
			if needed > 0 {
				if free, freeErr := diskCheck(d.Directory); freeErr == nil && free < uint64(needed) {
					err = &cloud.TransferError{
						Kind:    "local",
						Message: fmt.Sprintf("磁盘剩余空间不足（需要 %s，可用 %s）", formatBytesSimple(needed), formatBytesSimple(int64(free))),
					}
				}
			}
		}
	}

	lastSample := time.Now()
	lastDone := d.Done
	lastDBFlush := time.Now()
	lastDBStatus := "downloading"

	if err == nil {
		node := cloud.Node{ID: d.NodeID, Name: d.Name, Path: d.Path, Size: d.Size, Key: d.Key, Version: d.Version, RemoteData: d.RemoteData}
		d.Verification, err = client.Download(ctx, node, root, d.Partial, func(done int64, verifying bool) {
			status := "downloading"
			if verifying {
				status = "verifying"
			}
			now := time.Now()
			speed := int64(0)
			if elapsed := now.Sub(lastSample).Seconds(); elapsed > 0.05 && done >= lastDone && !verifying {
				speed = int64(float64(done-lastDone) / elapsed)
				lastSample, lastDone = now, done
			} else if verifying {
				lastSample, lastDone = now, done
			}

			// Fast in-memory buffer update under s.mu (ZERO SQLite writes under lock!).
			s.mu.Lock()
			if active := s.running[d.ID]; active == run {
				active.done = done
				active.status = status
				if speed > 0 || verifying {
					active.speed = speed
				}
				active.lastSample = now
			}
			s.mu.Unlock()

			// Flush to writeDB only on status transition or every ~2.5s (OUTSIDE s.mu!).
			if status != lastDBStatus || now.Sub(lastDBFlush) >= progressDBFlushInterval {
				lastDBFlush = now
				lastDBStatus = status
				if ctx.Err() == nil {
					_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,status=?,updated=? WHERE id=?", done, status, now.Unix(), d.ID)
				} else {
					_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,updated=? WHERE id=?", done, now.Unix(), d.ID)
				}
			}
		}, cloud.DownloadOptions{
			Limiter: limiter,
			VerifyProgress: func(done, total int64) {
				now := time.Now()
				s.mu.Lock()
				if active := s.running[d.ID]; active == run {
					active.status = "verifying"
					active.verifyDone = done
					active.verifyTotal = total
					active.lastSample = now
				}
				s.mu.Unlock()
			},
		})
	}
	if root != nil {
		if info, statErr := root.Stat(d.Partial); statErr == nil && info.Mode().IsRegular() && info.Size() <= d.Size {
			_, _ = s.store.DB.Exec("UPDATE downloads SET done=? WHERE id=?", info.Size(), d.ID)
		}
	}
	published := false
	if err == nil && ctx.Err() == nil {
		err = publishDownloadWithPolicy(ctx, root, d.Partial, d.RelativePath, d.ConflictPolicy)
		published = err == nil
		if published {
			_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,verification=? WHERE id=?", d.Size, d.Verification, d.ID)
		}
	}

	s.mu.Lock()
	status := s.finishDownloadLocked(d, err, published, ctx.Err() != nil)
	delete(s.running, d.ID)
	s.mu.Unlock()

	if status == "completed" {
		_ = s.store.ActivityWithDownload(d.SourceID, d.SourceName, d.ID, "download", "下载完成："+d.Name)
		s.emit("activities:changed", nil)
		s.notify(NotificationEvent{Kind: "complete", Title: "下载完成", Body: d.Name})
	} else if status == "failed" && err != nil {
		_ = s.store.ActivityWithDownload(d.SourceID, d.SourceName, d.ID, "error", "下载失败："+d.Name+" — "+err.Error())
		s.emit("activities:changed", nil)
		kind, retryable, _ := cloud.Failure(err)
		if !retryable && kind != "unknown" {
			s.notify(NotificationEvent{Kind: "error", Title: "下载失败", Body: d.Name + "：" + err.Error(), IsError: true})
		}
	}
	s.emit("downloads:changed", nil)
	s.wake()
}

func publishDownload(ctx context.Context, root *os.Root, partial, target string) error {
	return publishDownloadWithPolicy(ctx, root, partial, target, "rename")
}

func publishDownloadWithPolicy(ctx context.Context, root *os.Root, partial, target, policy string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if policy == "overwrite" {
		_ = root.Remove(target)
	}
	// NTFS can publish the verified file atomically without overwriting a target.
	err := root.Link(partial, target)
	if err == nil {
		_ = root.Remove(partial)
		return nil
	}
	if os.IsExist(err) {
		return &cloud.TransferError{
			Kind:    "local",
			Message: fmt.Sprintf("目标文件已存在（%s），请移除本条任务后重新加入下载以使用新的文件名", target),
			Cause:   err,
		}
	}
	// Removable FAT/exFAT drives cannot create hard links. Exclusive creation
	// provides the same no-overwrite guarantee, with a streamed copy fallback.
	flags := os.O_CREATE | os.O_EXCL | os.O_WRONLY
	if policy == "overwrite" {
		flags = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	}
	destination, err := root.OpenFile(target, flags, 0600)
	if err != nil {
		return cloud.LocalError(err, "创建最终目标文件失败")
	}
	success := false
	defer func() {
		destination.Close()
		if !success {
			_ = root.Remove(target)
		}
	}()
	source, err := root.Open(partial)
	if err != nil {
		return cloud.LocalError(err, "读取已校验的临时文件失败")
	}
	defer source.Close()
	buffer := make([]byte, 256*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			if _, err = destination.Write(buffer[:n]); err != nil {
				return cloud.LocalError(err, "写入最终目标文件失败")
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return cloud.LocalError(readErr, "读取临时文件数据失败")
		}
	}
	if err = destination.Sync(); err != nil {
		return cloud.LocalError(err, "落盘保存最终目标文件失败")
	}
	if err = destination.Close(); err != nil {
		return cloud.LocalError(err, "关闭最终目标文件失败")
	}
	success = true
	source.Close()
	_ = root.Remove(partial)
	return nil
}
