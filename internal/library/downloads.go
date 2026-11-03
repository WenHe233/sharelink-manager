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

func scanDownload(row scanner) (Download, error) {
	var d Download
	err := row.Scan(&d.ID, &d.SourceID, &d.SourceName, &d.NodeID, &d.Name, &d.Path, &d.Directory, &d.RelativePath, &d.Partial, &d.Size, &d.Done, &d.Status, &d.Error, &d.Created, &d.Updated, &d.Key, &d.FolderID, &d.Provider, &d.SourceURL, &d.Password, &d.Version, &d.RemoteData, &d.Verification)
	return d, err
}
func (s *Store) Downloads() ([]Download, error) {
	rows, err := s.DB.Query("SELECT " + downloadColumns + " FROM downloads ORDER BY created DESC,rowid DESC")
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
	return scanDownload(s.DB.QueryRow("SELECT "+downloadColumns+" FROM downloads WHERE id=?", id))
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
	return s.queueLocked(ids, "", nil)
}

func (s *Service) queueLocked(ids []int64, directory string, finalize func(*sql.Tx, QueueResult) error) (QueueResult, error) {
	result := QueueResult{}
	settings, err := s.store.Settings()
	if err != nil {
		return result, err
	}
	if directory != "" {
		settings.DownloadDir = directory
	}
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
	for _, e := range files {
		var duplicate int
		err = tx.QueryRow("SELECT count(*) FROM downloads WHERE source_id=? AND node_id=? AND version=? AND size=? AND directory=? COLLATE NOCASE AND status NOT IN ('canceled')", e.SourceID, e.NodeID, e.Version, e.Size, settings.DownloadDir).Scan(&duplicate)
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
		parts := []string{SafeName(e.SourceName) + " [" + e.SourceID + "]"}
		// Resolve each parent from node IDs: a slash in a remote filename is not a local directory.
		parents := []string{}
		parent := e.ParentID
		for depth := 0; depth < 256; depth++ {
			var name, next string
			err = tx.QueryRow("SELECT name,parent_id FROM entries WHERE source_id=? AND node_id=? AND directory=1", e.SourceID, parent).Scan(&name, &next)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return result, err
			}
			component := SafeName(name)
			// Keep original directory names unless two sibling names map to the
			// same Windows filename (case, reserved characters or truncation).
			siblings, queryErr := tx.Query("SELECT node_id,name FROM entries WHERE source_id=? AND parent_id=? AND directory=1", e.SourceID, next)
			if queryErr != nil {
				return result, queryErr
			}
			for siblings.Next() {
				var siblingID, siblingName string
				if queryErr = siblings.Scan(&siblingID, &siblingName); queryErr != nil {
					break
				}
				if siblingID != parent && strings.EqualFold(SafeName(siblingName), component) {
					component += " [" + parent + "]"
					break
				}
			}
			if queryErr == nil {
				queryErr = siblings.Err()
			}
			siblings.Close()
			if queryErr != nil {
				return result, queryErr
			}
			parents = append(parents, component)
			parent = next
		}
		for i := len(parents) - 1; i >= 0; i-- {
			parts = append(parts, parents[i])
		}
		parts = append(parts, SafeName(e.Name))
		relative := filepath.Join(parts...)
		for collision := 0; ; collision++ {
			var reserved int
			if err = tx.QueryRow("SELECT count(*) FROM downloads WHERE directory=? AND relative_path=? COLLATE NOCASE", settings.DownloadDir, relative).Scan(&reserved); err != nil {
				return result, err
			}
			_, statErr := root.Stat(relative)
			if os.IsNotExist(statErr) && reserved == 0 {
				break
			}
			if statErr != nil && !os.IsNotExist(statErr) {
				return result, statErr
			}
			ext := filepath.Ext(parts[len(parts)-1])
			base := strings.TrimSuffix(parts[len(parts)-1], ext)
			relative = filepath.Join(append(parts[:len(parts)-1], fmt.Sprintf("%s (%s-%d)%s", base, e.NodeID, collision+1, ext))...)
			if collision >= 1000 {
				return result, errors.New("下载目录中存在过多同名文件")
			}
		}
		id := newID()
		now := time.Now().Unix()
		partial := filepath.Join(filepath.Dir(relative), ".sharelink-"+id+".part")
		_, err = tx.Exec(`INSERT INTO downloads(`+downloadColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, e.SourceID, e.SourceName, e.NodeID, e.Name, e.Path, settings.DownloadDir, relative, partial, e.Size, 0, "queued", "", now, now, e.Key, folderID, e.Provider, sourceURL, password, e.Version, e.RemoteData, "")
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
			running.cancel()
		} else if d.Status == "queued" {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='paused',error='' WHERE id=?", id)
		}
	case "resume":
		if running != nil {
			return nil
		}
		if d.Status == "completed" {
			return nil
		}
		_, err = s.store.DB.Exec("UPDATE downloads SET status='queued',error='',updated=? WHERE id=?", time.Now().Unix(), id)
		s.wake()
	case "cancel":
		if d.Status == "completed" {
			return nil
		}
		if running != nil {
			running.next = "canceled"
			running.cancel()
		} else {
			_, err = s.store.DB.Exec("UPDATE downloads SET status='canceled',error='' WHERE id=?", id)
		}
	case "remove":
		if running != nil {
			return errors.New("请先暂停该任务，再移除")
		}
		if d.Status == "queued" {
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
		run.cancel()
	}
	_, err := s.store.DB.Exec("UPDATE downloads SET status='paused' WHERE status='queued'")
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
		if d.Status != "queued" {
			continue
		}
		if _, exists := s.running[d.ID]; exists {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		run := &transfer{cancel: cancel, next: "paused"}
		s.running[d.ID] = run
		_, err = s.store.DB.Exec("UPDATE downloads SET status='downloading',error='' WHERE id=?", d.ID)
		if err != nil {
			cancel()
			delete(s.running, d.ID)
			continue
		}
		s.wg.Add(1)
		go s.download(ctx, d, settings.ProxyURL)
	}
}

func (s *Service) download(ctx context.Context, d Download, proxy string) {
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
	if err == nil {
		node := cloud.Node{ID: d.NodeID, Name: d.Name, Path: d.Path, Size: d.Size, Key: d.Key, Version: d.Version, RemoteData: d.RemoteData}
		d.Verification, err = client.Download(ctx, node, root, d.Partial, func(done int64, verifying bool) {
			status := "downloading"
			if verifying {
				status = "verifying"
			}
			now := time.Now()
			speed := int64(0)
			if elapsed := now.Sub(last).Seconds(); elapsed > 0.05 && done >= lastDone {
				speed = int64(float64(done-lastDone) / elapsed)
			}
			s.mu.Lock()
			if run := s.running[d.ID]; run != nil {
				run.speed = speed
			}
			s.mu.Unlock()
			_, _ = s.store.DB.Exec("UPDATE downloads SET done=?,status=?,updated=? WHERE id=?", done, status, now.Unix(), d.ID)
			last, lastDone = now, done
		})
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
	status, message := "completed", ""
	if published {
		status = "completed"
	} else if ctx.Err() != nil {
		status = s.running[d.ID].next
		message = ""
	} else if err != nil {
		status = "failed"
		message = err.Error()
	}
	_, _ = s.store.DB.Exec("UPDATE downloads SET status=?,error=?,updated=? WHERE id=?", status, message, time.Now().Unix(), d.ID)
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
