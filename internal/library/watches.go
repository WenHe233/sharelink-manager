package library

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

const watchColumns = `w.id,w.source_id,s.name,w.node_id,w.path,w.download_dir,w.interval_minutes,w.enabled,w.include_existing,w.initialized,w.last_check,w.last_attempt,w.last_added,w.total_added,w.error,w.name,w.pattern,w.use_regex,w.match_target,w.path_template,w.exclude_pattern,w.min_size,w.max_size,w.categories`

func scanWatch(row scanner) (Watch, error) {
	var w Watch
	var rawCategories string
	err := row.Scan(&w.ID, &w.SourceID, &w.SourceName, &w.NodeID, &w.Path, &w.DownloadDir, &w.IntervalMinutes, &w.Enabled, &w.IncludeExisting, &w.Initialized, &w.LastCheck, &w.LastAttempt, &w.LastAdded, &w.TotalAdded, &w.Error, &w.Name, &w.Pattern, &w.UseRegex, &w.MatchTarget, &w.PathTemplate, &w.ExcludePattern, &w.MinSize, &w.MaxSize, &rawCategories)
	if err == nil {
		w.Categories = []string{}
		if rawCategories != "" {
			_ = json.Unmarshal([]byte(rawCategories), &w.Categories)
		}
		if w.Categories == nil {
			w.Categories = []string{}
		}
	}
	return w, err
}

func (s *Store) Watches() ([]Watch, error) {
	rows, err := s.readDB().Query("SELECT " + watchColumns + " FROM watches w JOIN sources s ON s.id=w.source_id ORDER BY w.rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Watch{}
	for rows.Next() {
		w, err := scanWatch(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}
func (s *Store) Watch(id string) (Watch, error) {
	return scanWatch(s.readDB().QueryRow("SELECT "+watchColumns+" FROM watches w JOIN sources s ON s.id=w.source_id WHERE w.id=?", id))
}

func (s *Service) ListDirectories(sourceID, parentID string) ([]Directory, error) {
	source, err := s.store.Source(sourceID)
	if err != nil {
		return nil, err
	}
	if parentID == "" {
		parentID = source.RootID
	}
	rows, err := s.store.DB.Query("SELECT e.node_id,e.name,e.path,e.parent_id,EXISTS(SELECT 1 FROM entries child WHERE child.source_id=e.source_id AND child.parent_id=e.node_id AND child.directory=1) FROM entries e WHERE e.source_id=? AND e.parent_id=? AND e.directory=1 ORDER BY e.name COLLATE NOCASE", sourceID, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Directory{}
	for rows.Next() {
		var d Directory
		if err = rows.Scan(&d.ID, &d.Name, &d.Path, &d.ParentID, &d.HasChildren); err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

func (s *Service) SaveWatch(w Watch) (Watch, error) {
	s.mu.Lock()
	result, err := s.saveWatchLocked(w)
	s.mu.Unlock()
	if err == nil && result.Enabled {
		_ = s.Scan(result.SourceID)
	}
	return result, err
}

func (s *Service) saveWatchLocked(w Watch) (Watch, error) {
	w.Name = strings.TrimSpace(w.Name)
	if len([]rune(w.Name)) > 120 {
		return Watch{}, errors.New("监控名称不能超过 120 个字符")
	}
	w.Pattern = strings.TrimSpace(w.Pattern)
	if w.MatchTarget == "" {
		w.MatchTarget = "name"
	}
	if _, err := watchMatcher(w); err != nil {
		return Watch{}, err
	}
	w.PathTemplate = strings.TrimSpace(w.PathTemplate)
	if w.PathTemplate != "" {
		w.PathTemplate = normalizePathTemplate(w.PathTemplate)
		if err := validatePathTemplate(w.PathTemplate); err != nil {
			return Watch{}, err
		}
	}
	source, err := s.store.Source(w.SourceID)
	if err != nil {
		return Watch{}, errors.New("分享来源不存在")
	}
	if source.RootID == "" {
		return Watch{}, errors.New("请先完成来源扫描")
	}
	if w.NodeID == "" {
		w.NodeID = source.RootID
	}
	w.Path = "/"
	if w.NodeID != source.RootID {
		if err = s.store.DB.QueryRow("SELECT path FROM entries WHERE source_id=? AND node_id=? AND directory=1", w.SourceID, w.NodeID).Scan(&w.Path); err != nil {
			return Watch{}, errors.New("监控目录不存在")
		}
	}
	if w.IntervalMinutes < 1 || w.IntervalMinutes > 10080 {
		return Watch{}, errors.New("检查间隔需要在 1 至 10080 分钟之间")
	}
	w.DownloadDir = strings.TrimSpace(w.DownloadDir)
	if w.DownloadDir == "" {
		settings, err := s.store.Settings()
		if err != nil {
			return Watch{}, err
		}
		w.DownloadDir = settings.DownloadDir
	}
	if !filepath.IsAbs(w.DownloadDir) {
		return Watch{}, errors.New("请选择完整的下载目录路径")
	}
	w.DownloadDir = filepath.Clean(w.DownloadDir)
	if err = os.MkdirAll(w.DownloadDir, 0700); err != nil {
		return Watch{}, err
	}
	probe, err := os.CreateTemp(w.DownloadDir, ".sharelink-watch-check-*")
	if err != nil {
		return Watch{}, errors.New("下载目录不可写")
	}
	probe.Close()
	_ = os.Remove(probe.Name())
	var duplicates int
	if err = s.store.DB.QueryRow("SELECT count(*) FROM watches WHERE source_id=? AND node_id=? AND download_dir=? COLLATE NOCASE AND id<>?", w.SourceID, w.NodeID, w.DownloadDir, w.ID).Scan(&duplicates); err != nil {
		return Watch{}, err
	}
	if duplicates > 0 {
		return Watch{}, errors.New("该目录已有相同保存位置的监控")
	}
	if w.ID == "" {
		w.ID = newID()
		_, err = s.store.DB.Exec("INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,name,pattern,use_regex,match_target,path_template) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", w.ID, w.SourceID, w.NodeID, w.Path, w.DownloadDir, w.IntervalMinutes, w.Enabled, w.IncludeExisting, w.Name, w.Pattern, w.UseRegex, w.MatchTarget, w.PathTemplate)
	} else {
		old, readErr := s.store.Watch(w.ID)
		if readErr != nil {
			return Watch{}, errors.New("监控规则不存在")
		}
		reset := old.SourceID != w.SourceID || old.NodeID != w.NodeID || old.Pattern != w.Pattern || old.UseRegex != w.UseRegex || old.MatchTarget != w.MatchTarget
		tx, beginErr := s.store.DB.Begin()
		if beginErr != nil {
			return Watch{}, beginErr
		}
		defer tx.Rollback()
		_, err = tx.Exec("UPDATE watches SET source_id=?,node_id=?,path=?,download_dir=?,interval_minutes=?,enabled=?,include_existing=?,name=?,pattern=?,use_regex=?,match_target=?,path_template=?,error='' WHERE id=?", w.SourceID, w.NodeID, w.Path, w.DownloadDir, w.IntervalMinutes, w.Enabled, w.IncludeExisting, w.Name, w.Pattern, w.UseRegex, w.MatchTarget, w.PathTemplate, w.ID)
		if err == nil && reset {
			_, err = tx.Exec("DELETE FROM watch_seen WHERE watch_id=?", w.ID)
			if err == nil {
				_, err = tx.Exec("UPDATE watches SET initialized=0,last_check=0,last_attempt=0,last_added=0 WHERE id=?", w.ID)
			}
		}
		if err != nil {
			return Watch{}, err
		}
		err = tx.Commit()
	}
	if err != nil {
		return Watch{}, err
	}
	return s.store.Watch(w.ID)
}

func (s *Service) WatchAction(id, action string) error {
	s.mu.Lock()
	w, err := s.store.Watch(id)
	if err != nil {
		s.mu.Unlock()
		return errors.New("监控规则不存在")
	}
	switch action {
	case "pause":
		_, err = s.store.DB.Exec("UPDATE watches SET enabled=0 WHERE id=?", id)
	case "resume":
		_, err = s.store.DB.Exec("UPDATE watches SET enabled=1,error='' WHERE id=?", id)
	case "remove":
		_, err = s.store.DB.Exec("DELETE FROM watches WHERE id=?", id)
	case "scan":
		if !w.Enabled {
			err = errors.New("请先启用此监控")
		}
	default:
		err = errors.New("未知的监控操作")
	}
	s.mu.Unlock()
	if err == nil && (action == "resume" || action == "scan") {
		return s.Scan(w.SourceID)
	}
	return err
}

func (s *Store) watchedFiles(w Watch) ([]Entry, error) {
	return s.Descendants(Entry{SourceID: w.SourceID, NodeID: w.NodeID, Directory: true})
}

// Called with Service.mu held after an index transaction has succeeded.
func (s *Service) processWatchesLocked(sourceID string, folder cloud.Folder) {
	watches, err := s.store.Watches()
	if err != nil {
		return
	}
	fresh := map[string]cloud.Node{folder.ID: {ID: folder.ID, Directory: true, Path: "/"}}
	for _, node := range folder.Nodes {
		fresh[node.ID] = node
	}
	for _, w := range watches {
		if w.SourceID != sourceID || !w.Enabled {
			continue
		}
		node, readable := fresh[w.NodeID]
		if !readable || !node.Directory {
			_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE id=?", "监控目录已移除或暂时无法读取", w.ID)
			continue
		}
		if err = s.processWatchLocked(w, node.Path, fresh); err != nil {
			_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE id=?", err.Error(), w.ID)
			_ = s.store.Activity(sourceID, w.SourceName, "error", "自动下载失败："+err.Error())
		}
	}
}

func (s *Service) processWatchLocked(w Watch, path string, fresh map[string]cloud.Node) error {
	match, err := watchMatcher(w)
	if err != nil {
		return err
	}
	w.Path = path
	files, err := s.store.watchedFiles(w)
	if err != nil {
		return err
	}
	type version struct {
		version string
		size    int64
	}
	seen := map[string]version{}
	rows, err := s.store.DB.Query("SELECT node_id,version,size FROM watch_seen WHERE watch_id=?", w.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var v version
		if err = rows.Scan(&id, &v.version, &v.size); err != nil {
			rows.Close()
			return err
		}
		seen[id] = v
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	ids := []int64{}
	readable := []Entry{}
	for _, file := range files {
		if _, ok := fresh[file.NodeID]; !ok {
			continue
		}
		readable = append(readable, file)
		previous, exists := seen[file.NodeID]
		if match(file) && (w.Initialized || w.IncludeExisting) && (!exists || previous.version != file.Version || previous.size != file.Size) {
			ids = append(ids, file.ID)
		}
	}
	result, err := s.queueLocked(ids, &w, func(tx *sql.Tx, r QueueResult) error {
		stmt, err := tx.Prepare("INSERT INTO watch_seen(watch_id,node_id,key,size,version) VALUES(?,?,?,?,?) ON CONFLICT(watch_id,node_id) DO UPDATE SET key=excluded.key,size=excluded.size,version=excluded.version")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, file := range readable {
			if _, err = stmt.Exec(w.ID, file.NodeID, file.Key, file.Size, file.Version); err != nil {
				return err
			}
		}
		_, err = tx.Exec("UPDATE watches SET initialized=1,last_check=?,last_added=?,total_added=total_added+?,error='',path=? WHERE id=?", time.Now().Unix(), r.Added, r.Added, path, w.ID)
		return err
	})
	if err != nil {
		return err
	}
	if result.Added > 0 {
		_ = s.store.Activity(w.SourceID, w.SourceName, "watch", fmt.Sprintf("目录监控：%s，已加入 %d 个下载任务", path, result.Added))
	}
	return nil
}
