package library

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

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
	rows, err := s.store.readDB().Query("SELECT e.node_id,e.name,e.path,e.parent_id,EXISTS(SELECT 1 FROM entries child WHERE child.source_id=e.source_id AND child.parent_id=e.node_id AND child.directory=1) FROM entries e WHERE e.source_id=? AND e.parent_id=? AND e.directory=1 ORDER BY e.name COLLATE NOCASE", sourceID, parentID)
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

func (s *Service) prepareWatchDir(rawDir string) (string, error) {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		settings, err := s.store.Settings()
		if err != nil {
			return "", err
		}
		dir = settings.DownloadDir
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("请选择完整的下载目录路径")
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	probe, err := os.CreateTemp(dir, ".sharelink-watch-check-*")
	if err != nil {
		return "", errors.New("下载目录不可写")
	}
	probe.Close()
	_ = os.Remove(probe.Name())
	return dir, nil
}

func (s *Service) SaveWatch(w Watch) (Watch, error) {
	// Perform filesystem writability probe OUTSIDE Service.mu.
	dir, err := s.prepareWatchDir(w.DownloadDir)
	if err != nil {
		return Watch{}, err
	}
	w.DownloadDir = dir

	s.mu.Lock()
	result, err := s.saveWatchPrevalidatedLocked(w)
	s.mu.Unlock()
	if err == nil {
		s.emit("watches:changed", nil)
		if result.Enabled {
			_ = s.triggerWatchScan(result)
		}
	}
	return result, err
}

// saveWatchLocked is kept for direct unit tests; probes disk if called directly.
func (s *Service) saveWatchLocked(w Watch) (Watch, error) {
	dir, err := s.prepareWatchDir(w.DownloadDir)
	if err != nil {
		return Watch{}, err
	}
	w.DownloadDir = dir
	return s.saveWatchPrevalidatedLocked(w)
}

func categoriesEqual(a, b []string) bool {
	ca := append([]string(nil), a...)
	cb := append([]string(nil), b...)
	sort.Strings(ca)
	sort.Strings(cb)
	return slices.Equal(ca, cb)
}

func (s *Service) saveWatchPrevalidatedLocked(w Watch) (Watch, error) {
	w.Name = strings.TrimSpace(w.Name)
	if len([]rune(w.Name)) > 120 {
		return Watch{}, errors.New("监控名称不能超过 120 个字符")
	}
	w.Pattern = strings.TrimSpace(w.Pattern)
	w.ExcludePattern = strings.TrimSpace(w.ExcludePattern)
	if w.MatchTarget == "" {
		w.MatchTarget = "name"
	}
	cleanCats, err := normalizeWatchCategories(w.Categories)
	if err != nil {
		return Watch{}, err
	}
	w.Categories = cleanCats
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
		if err = s.store.readDB().QueryRow("SELECT path FROM entries WHERE source_id=? AND node_id=? AND directory=1", w.SourceID, w.NodeID).Scan(&w.Path); err != nil {
			return Watch{}, errors.New("监控目录不存在")
		}
	}
	if w.IntervalMinutes < 1 || w.IntervalMinutes > 10080 {
		return Watch{}, errors.New("检查间隔需要在 1 至 10080 分钟之间")
	}
	catJSON, err := json.Marshal(w.Categories)
	if err != nil {
		return Watch{}, err
	}

	if w.ID == "" {
		w.ID = newID()
		_, err = s.store.DB.Exec(
			`INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,name,pattern,use_regex,match_target,path_template,exclude_pattern,min_size,max_size,categories) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			w.ID, w.SourceID, w.NodeID, w.Path, w.DownloadDir, w.IntervalMinutes, w.Enabled, w.IncludeExisting,
			w.Name, w.Pattern, w.UseRegex, w.MatchTarget, w.PathTemplate, w.ExcludePattern, w.MinSize, w.MaxSize, string(catJSON),
		)
	} else {
		old, readErr := s.store.Watch(w.ID)
		if readErr != nil {
			return Watch{}, errors.New("监控规则不存在")
		}
		reset := old.SourceID != w.SourceID ||
			old.NodeID != w.NodeID ||
			old.Pattern != w.Pattern ||
			old.ExcludePattern != w.ExcludePattern ||
			old.UseRegex != w.UseRegex ||
			old.MatchTarget != w.MatchTarget ||
			old.MinSize != w.MinSize ||
			old.MaxSize != w.MaxSize ||
			!categoriesEqual(old.Categories, w.Categories)
		tx, beginErr := s.store.DB.Begin()
		if beginErr != nil {
			return Watch{}, beginErr
		}
		defer tx.Rollback()
		_, err = tx.Exec(
			`UPDATE watches SET source_id=?,node_id=?,path=?,download_dir=?,interval_minutes=?,enabled=?,include_existing=?,name=?,pattern=?,use_regex=?,match_target=?,path_template=?,exclude_pattern=?,min_size=?,max_size=?,categories=?,error='' WHERE id=?`,
			w.SourceID, w.NodeID, w.Path, w.DownloadDir, w.IntervalMinutes, w.Enabled, w.IncludeExisting,
			w.Name, w.Pattern, w.UseRegex, w.MatchTarget, w.PathTemplate, w.ExcludePattern, w.MinSize, w.MaxSize, string(catJSON), w.ID,
		)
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
	return s.watchActionInternal(id, action, true)
}

func (s *Service) watchActionInternal(id, action string, emitEvent bool) error {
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
	if err == nil && emitEvent {
		s.emit("watches:changed", nil)
	}
	if err == nil && (action == "resume" || action == "scan") {
		w.Enabled = true
		return s.triggerWatchScan(w)
	}
	return err
}

func (s *Service) BatchWatchAction(ids []string, action string) error {
	if len(ids) == 0 {
		return nil
	}
	var firstErr error
	for _, id := range ids {
		if err := s.watchActionInternal(id, action, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.emit("watches:changed", nil)
	return firstErr
}

func (s *Service) DuplicateWatch(id string) (Watch, error) {
	orig, err := s.store.Watch(id)
	if err != nil {
		return Watch{}, errors.New("监控规则不存在")
	}
	clone := orig
	clone.ID = ""
	if clone.Name != "" {
		clone.Name = clone.Name + " (副本)"
		if runes := []rune(clone.Name); len(runes) > 120 {
			clone.Name = string(runes[:120])
		}
	} else {
		clone.Name = "副本"
	}
	clone.Enabled = false
	clone.Initialized = false
	clone.LastCheck = 0
	clone.LastAttempt = 0
	clone.LastAdded = 0
	clone.TotalAdded = 0
	clone.Error = ""
	return s.SaveWatch(clone)
}

func (s *Service) CheckAllWatches() error {
	watches, err := s.store.Watches()
	if err != nil {
		return err
	}
	triggeredFull := map[string]bool{}
	var firstErr error
	for _, w := range watches {
		if !w.Enabled {
			continue
		}
		source, sErr := s.store.Source(w.SourceID)
		if sErr != nil {
			continue
		}
		spec, ok := cloud.DefaultRegistry.Spec(source.Provider)
		if ok && spec.SupportsSubtree && w.NodeID != "" && source.RootID != "" && w.NodeID != source.RootID {
			if err := s.scanWatchSubtree(source, w); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if triggeredFull[w.SourceID] {
			continue
		}
		triggeredFull[w.SourceID] = true
		if err := s.Scan(w.SourceID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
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
	type seenMeta struct {
		key     string
		version string
		size    int64
	}
	seen := map[string]seenMeta{}
	rows, err := s.store.readDB().Query("SELECT node_id,key,version,size FROM watch_seen WHERE watch_id=?", w.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var v seenMeta
		if err = rows.Scan(&id, &v.key, &v.version, &v.size); err != nil {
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
	toUpsert := []Entry{}
	present := make(map[string]bool, len(files))
	for _, file := range files {
		if _, ok := fresh[file.NodeID]; !ok {
			continue
		}
		present[file.NodeID] = true
		previous, exists := seen[file.NodeID]
		changed := !exists || previous.version != file.Version || previous.size != file.Size || previous.key != file.Key
		if changed {
			toUpsert = append(toUpsert, file)
		}
		if match(file) && (w.Initialized || w.IncludeExisting) && (!exists || previous.version != file.Version || previous.size != file.Size) {
			ids = append(ids, file.ID)
		}
	}

	// Prune watch_seen entries for deleted nodes.
	toDelete := []string{}
	for nodeID := range seen {
		if !present[nodeID] {
			toDelete = append(toDelete, nodeID)
		}
	}

	result, err := s.queueLocked(ids, &w, func(tx *sql.Tx, r QueueResult) error {
		if len(toUpsert) > 0 {
			stmt, err := tx.Prepare("INSERT INTO watch_seen(watch_id,node_id,key,size,version) VALUES(?,?,?,?,?) ON CONFLICT(watch_id,node_id) DO UPDATE SET key=excluded.key,size=excluded.size,version=excluded.version")
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, file := range toUpsert {
				if _, err = stmt.Exec(w.ID, file.NodeID, file.Key, file.Size, file.Version); err != nil {
					return err
				}
			}
		}
		if len(toDelete) > 0 {
			delStmt, err := tx.Prepare("DELETE FROM watch_seen WHERE watch_id=? AND node_id=?")
			if err != nil {
				return err
			}
			defer delStmt.Close()
			for _, nodeID := range toDelete {
				if _, err = delStmt.Exec(w.ID, nodeID); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec("UPDATE watches SET initialized=1,last_check=?,last_added=?,total_added=total_added+?,error='',path=? WHERE id=?", s.currentTime().Unix(), r.Added, r.Added, path, w.ID)
		return err
	})
	if err != nil {
		return err
	}
	if result.Added > 0 {
		msg := fmt.Sprintf("目录监控：%s，已加入 %d 个下载任务", path, result.Added)
		_ = s.store.Activity(w.SourceID, w.SourceName, "watch", msg)
		label := w.Name
		if label == "" {
			label = w.SourceName
		}
		s.notify(NotificationEvent{
			Kind:  "watch",
			Title: "目录监控发现新文件",
			Body:  fmt.Sprintf("%s：已加入 %d 个下载任务", label, result.Added),
		})
	}
	return nil
}
