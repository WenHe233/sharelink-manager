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
	"github.com/WenHe233/sharelink-manager/internal/mega"
)

const downloadColumns = `id,source_id,source_name,node_id,name,path,directory,relative_path,partial,size,done,status,error,created,updated,key,folder_id,provider,source_url,password,version,remote_data,verification`
const downloadSelectColumns = downloadColumns + `,retry_count,next_retry_at,retry_not_before,error_kind,pause_reason,priority,watch_id,conflict_policy`

func scanDownload(row scanner) (Download, error) {
	var d Download
	err := row.Scan(&d.ID, &d.SourceID, &d.SourceName, &d.NodeID, &d.Name, &d.Path, &d.Directory, &d.RelativePath, &d.Partial, &d.Size, &d.Done, &d.Status, &d.Error, &d.Created, &d.Updated, &d.Key, &d.FolderID, &d.Provider, &d.SourceURL, &d.Password, &d.Version, &d.RemoteData, &d.Verification, &d.RetryCount, &d.NextRetryAt, &d.RetryNotBefore, &d.ErrorKind, &d.PauseReason, &d.Priority, &d.WatchID, &d.ConflictPolicy)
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

func (s *Service) Queue(ids []int64) (QueueResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) == 0 {
		return QueueResult{}, errors.New("请先选择文件或文件夹")
	}
	return s.queueLocked(ids, nil, nil)
}

func (s *Service) queueLocked(ids []int64, watch *Watch, finalize func(*sql.Tx, QueueResult) error) (QueueResult, error) {
	result := QueueResult{}
	if s.ctx.Err() != nil {
		return result, errors.New("软件正在退出")
	}
	settings, err := s.store.Settings()
	if err != nil {
		return result, err
	}
	if watch != nil {
		settings.DownloadDir = watch.DownloadDir
		if watch.PathTemplate != "" {
			settings.PathTemplate = watch.PathTemplate
		}
	}
	settings.PathTemplate = normalizePathTemplate(settings.PathTemplate)
	if err = validatePathTemplate(settings.PathTemplate); err != nil {
		return result, err
	}
	settings.DownloadDir = filepath.Clean(settings.DownloadDir)
	if !filepath.IsAbs(settings.DownloadDir) {
		return result, errors.New("请先设置下载目录")
	}
	if err = os.MkdirAll(settings.DownloadDir, 0700); err != nil {
		return result, fmt.Errorf("无法创建下载目录：%w", err)
	}
	root, err := os.OpenRoot(settings.DownloadDir)
	if err != nil {
		return result, err
	}
	defer root.Close()
	files := []Entry{}
	seen := map[int64]bool{}
	for _, id := range ids {
		entry, err := s.store.Entry(id)
		if err != nil {
			return result, errors.New("选中的文件已不在索引中，请刷新列表")
		}
		children := []Entry{entry}
		if entry.Directory {
			children, err = s.store.Descendants(entry)
			if err != nil {
				return result, err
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
		return result, errors.New("所选文件夹内没有文件")
	}
	tx, err := s.store.DB.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	now := time.Now()
	for _, e := range files {
		parents, pathErr := downloadParents(tx, e)
		if pathErr != nil {
			return result, pathErr
		}
		target, pathErr := renderDownloadPath(settings.PathTemplate, e, parents, watch, now)
		if pathErr != nil {
			return result, pathErr
		}
		var duplicate int
		err = tx.QueryRow("SELECT count(*) FROM downloads WHERE source_id=? AND node_id=? AND version=? AND size=? AND directory=? COLLATE NOCASE AND (target_path=? COLLATE NOCASE OR (target_path='' AND ?)) AND status NOT IN ('canceled')", e.SourceID, e.NodeID, e.Version, e.Size, settings.DownloadDir, target, settings.PathTemplate == DefaultPathTemplate).Scan(&duplicate)
		if err != nil {
			return result, err
		}
		if duplicate > 0 {
			result.Skipped++
			continue
		}
		var folderID, sourceURL, password string
		// Public folder handle is the source primary key.
		if err = tx.QueryRow("SELECT id,url,password FROM sources WHERE id=?", e.SourceID).Scan(&folderID, &sourceURL, &password); err != nil {
			return result, err
		}
		relative := target
		for collision := 0; ; collision++ {
			var reserved int
			if err = tx.QueryRow("SELECT count(*) FROM downloads WHERE directory=? COLLATE NOCASE AND relative_path=? COLLATE NOCASE", settings.DownloadDir, relative).Scan(&reserved); err != nil {
				return result, err
			}
			_, statErr := root.Stat(relative)
			if os.IsNotExist(statErr) && reserved == 0 {
				break
			}
			if statErr != nil && !os.IsNotExist(statErr) {
				return result, statErr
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
		_, err = tx.Exec(`INSERT INTO downloads(`+downloadColumns+`,target_path) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, e.SourceID, e.SourceName, e.NodeID, e.Name, e.Path, settings.DownloadDir, relative, partial, e.Size, 0, "queued", "", created, created, e.Key, folderID, e.Provider, sourceURL, password, e.Version, e.RemoteData, "", target)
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
	s.wake()
	return result, nil
}

func (s *Service) DownloadAction(id, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.store.Download(id)
	if err != nil {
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
	case "resume":
		if running != nil {
			return nil
		}
		if d.Status == "completed" {
			return nil
		}
		if d.Status == "queued" || d.Status == "retry_wait" {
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
		_, err = s.store.DB.Exec("UPDATE downloads SET status=?,error=?,error_kind=?,pause_reason='',retry_count=?,next_retry_at=?,updated=? WHERE id=?", status, message, kind, count, due, s.currentTime().Unix(), id)
		s.wake()
	case "cancel":
		if d.Status == "completed" {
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
	case "remove":
		if running != nil {
			return errors.New("请先暂停该任务，再移除")
		}
		if d.Status == "queued" || d.Status == "retry_wait" {
			return errors.New("请先暂停该任务，再移除")
		}
		if d.Status != "completed" {
			root, openErr := os.OpenRoot(d.Directory)
			if openErr == nil {
				removeErr := root.Remove(d.Partial)
				root.Close()
				if removeErr != nil && !os.IsNotExist(removeErr) {
					return removeErr
				}
			} else if !os.IsNotExist(openErr) {
				return openErr
			}
		}
		_, err = s.store.DB.Exec("DELETE FROM downloads WHERE id=?", id)
	default:
		return errors.New("未知的任务操作")
	}
	return err
}

func (s *Service) PauseAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, run := range s.running {
		run.next = "paused"
		run.pauseReason = "manual"
		run.cancel()
	}
	_, err := s.store.DB.Exec("UPDATE downloads SET pause_reason='manual' WHERE status IN ('queued','retry_wait','downloading','verifying'); UPDATE downloads SET status='paused' WHERE status IN ('queued','retry_wait')")
	return err
}

func (s *Service) pump() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		return
	}
	jobs, err := s.store.Downloads()
	if err != nil {
		return
	}
	for i := len(jobs) - 1; i >= 0 && len(s.running) < settings.Concurrent; i-- {
		d := jobs[i]
		if d.Status != "queued" && d.Status != "retry_wait" {
			continue
		}
		if max(d.NextRetryAt, d.RetryNotBefore) > s.currentTime().Unix() {
			continue
		}
		if _, exists := s.running[d.ID]; exists {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		run := &transfer{cancel: cancel, next: "paused", pauseReason: "shutdown"}
		s.running[d.ID] = run
		_, err = s.store.DB.Exec("UPDATE downloads SET status='downloading',error='',error_kind='',pause_reason='',next_retry_at=0 WHERE id=?", d.ID)
		if err != nil {
			cancel()
			delete(s.running, d.ID)
			continue
		}
		s.wg.Add(1)
		if s.limiter == nil {
			s.limiter = cloud.NewBandwidthLimiter(settings.DownloadLimitKiBps * 1024)
		}
		go s.download(ctx, d, settings.ProxyURL, s.limiter)
	}
}

func (s *Service) download(ctx context.Context, d Download, proxy string, limiter *cloud.BandwidthLimiter) {
	defer s.wg.Done()
	var err error
	var client cloud.Provider
	if d.Provider == cloud.Mega || d.Provider == "" {
		var legacy *mega.Client
		legacy, err = s.newClient(proxy)
		if err == nil {
			client = &megaProvider{client: legacy, link: mega.Link{ID: d.FolderID}}
		}
	} else {
		client, err = s.provider(Source{ID: d.SourceID, URL: d.SourceURL, Provider: d.Provider, Password: d.Password}, proxy)
	}
	var root *os.Root
	if err == nil {
		root, err = os.OpenRoot(d.Directory)
	}
	if root != nil {
		defer root.Close()
	}
	if err == nil {
		err = root.MkdirAll(filepath.Dir(d.RelativePath), 0700)
	}
	last := time.Now()
	lastDone := d.Done
	firstProgress := true
	if err == nil {
		node := cloud.Node{ID: d.NodeID, Name: d.Name, Path: d.Path, Size: d.Size, Key: d.Key, Version: d.Version, RemoteData: d.RemoteData}
		d.Verification, err = client.Download(ctx, node, root, d.Partial, func(done int64, verifying bool) {
			status := "downloading"
			if verifying {
				status = "verifying"
			}
			now := time.Now()
			if !firstProgress && !verifying && done != d.Size && done >= lastDone && now.Sub(last) < 250*time.Millisecond {
				return
			}
			firstProgress = false
			speed := int64(0)
			if elapsed := now.Sub(last).Seconds(); elapsed > 0.05 && done >= lastDone && !verifying {
				speed = int64(float64(done-lastDone) / elapsed)
			}
			s.mu.Lock()
			if run := s.running[d.ID]; run != nil {
				run.speed = speed
				run.lastSample = now
			}
			if ctx.Err() == nil {
				_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,status=?,updated=? WHERE id=?", done, status, now.Unix(), d.ID)
			} else {
				_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,updated=? WHERE id=?", done, now.Unix(), d.ID)
			}
			s.mu.Unlock()
			last, lastDone = now, done
		}, cloud.DownloadOptions{Limiter: limiter})
	}
	if root != nil {
		if info, statErr := root.Stat(d.Partial); statErr == nil && info.Mode().IsRegular() && info.Size() <= d.Size {
			_, _ = s.store.DB.Exec("UPDATE downloads SET done=? WHERE id=?", info.Size(), d.ID)
		}
	}
	published := false
	if err == nil && ctx.Err() == nil {
		err = publishDownload(ctx, root, d.Partial, d.RelativePath)
		published = err == nil
		if published {
			_, _ = s.store.DB.Exec("UPDATE downloads SET verification=? WHERE id=?", d.Verification, d.ID)
		}
	}
	s.mu.Lock()
	status := s.finishDownloadLocked(d, err, published, ctx.Err() != nil)
	delete(s.running, d.ID)
	s.mu.Unlock()
	if status == "completed" {
		_ = s.store.Activity(d.SourceID, d.SourceName, "download", "下载完成："+d.Name)
	}
	s.wake()
}

func publishDownload(ctx context.Context, root *os.Root, partial, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// NTFS can publish the verified file atomically without overwriting a target.
	err := root.Link(partial, target)
	if err == nil {
		_ = root.Remove(partial)
		return nil
	}
	if os.IsExist(err) {
		return errors.New("目标文件已存在，请移除本条任务后重新加入下载以使用新的文件名")
	}
	// Removable FAT/exFAT drives cannot create hard links. Exclusive creation
	// provides the same no-overwrite guarantee, with a streamed copy fallback.
	destination, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("保存最终文件失败：%w", err)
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
		return err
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
				return err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if err = destination.Sync(); err != nil {
		return err
	}
	if err = destination.Close(); err != nil {
		return err
	}
	success = true
	source.Close()
	_ = root.Remove(partial)
	return nil
}
