package library

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/mega"
)

type Store struct {
	DB  *sql.DB
	Dir string
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "library.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db, Dir: dir}
	_, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS sources (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, url TEXT NOT NULL, root_id TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'pending', error TEXT NOT NULL DEFAULT '', files INTEGER NOT NULL DEFAULT 0,
 folders INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL,
 last_scan INTEGER NOT NULL DEFAULT 0, last_attempt INTEGER NOT NULL DEFAULT 0, auto_scan INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS entries (
 id INTEGER PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL, parent_id TEXT NOT NULL, name TEXT NOT NULL, path TEXT NOT NULL,
 directory INTEGER NOT NULL, size INTEGER NOT NULL, modified INTEGER NOT NULL, first_seen INTEGER NOT NULL,
 changed INTEGER NOT NULL, category TEXT NOT NULL, key TEXT NOT NULL, search_text TEXT NOT NULL,
 UNIQUE(source_id,node_id)
);
CREATE INDEX IF NOT EXISTS entries_parent ON entries(source_id,parent_id);
CREATE INDEX IF NOT EXISTS entries_recent ON entries(first_seen);
CREATE INDEX IF NOT EXISTS entries_category ON entries(category);
CREATE VIRTUAL TABLE IF NOT EXISTS entry_search USING fts5(search_text, content='entries', content_rowid='id', tokenize='trigram');
CREATE TRIGGER IF NOT EXISTS entry_ai AFTER INSERT ON entries BEGIN INSERT INTO entry_search(rowid,search_text) VALUES(new.id,new.search_text); END;
CREATE TRIGGER IF NOT EXISTS entry_ad AFTER DELETE ON entries BEGIN INSERT INTO entry_search(entry_search,rowid,search_text) VALUES('delete',old.id,old.search_text); END;
CREATE TRIGGER IF NOT EXISTS entry_au AFTER UPDATE OF search_text ON entries BEGIN
 INSERT INTO entry_search(entry_search,rowid,search_text) VALUES('delete',old.id,old.search_text);
 INSERT INTO entry_search(rowid,search_text) VALUES(new.id,new.search_text); END;
CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY CHECK(id=1), value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS activities (id INTEGER PRIMARY KEY, source_id TEXT NOT NULL, source_name TEXT NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, time INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS downloads (
 id TEXT PRIMARY KEY, source_id TEXT NOT NULL, source_name TEXT NOT NULL, node_id TEXT NOT NULL, name TEXT NOT NULL,
 path TEXT NOT NULL, directory TEXT NOT NULL, relative_path TEXT NOT NULL, partial TEXT NOT NULL,
 size INTEGER NOT NULL, done INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL, updated INTEGER NOT NULL, key TEXT NOT NULL, folder_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS downloads_status ON downloads(status,created);
CREATE INDEX IF NOT EXISTS downloads_node ON downloads(source_id,node_id);
CREATE TABLE IF NOT EXISTS watches (
 id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL, path TEXT NOT NULL, download_dir TEXT NOT NULL, interval_minutes INTEGER NOT NULL,
 enabled INTEGER NOT NULL, include_existing INTEGER NOT NULL, initialized INTEGER NOT NULL DEFAULT 0,
 last_check INTEGER NOT NULL DEFAULT 0, last_attempt INTEGER NOT NULL DEFAULT 0,
 last_added INTEGER NOT NULL DEFAULT 0, total_added INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
 UNIQUE(source_id,node_id,download_dir)
);
CREATE TABLE IF NOT EXISTS watch_seen (
 watch_id TEXT NOT NULL REFERENCES watches(id) ON DELETE CASCADE, node_id TEXT NOT NULL,
 key TEXT NOT NULL, size INTEGER NOT NULL, PRIMARY KEY(watch_id,node_id)
);`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库失败：%w", err)
	}
	if err = migrateSourceErrors(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateProviders(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateDownloadRules(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateTransfers(db); err != nil {
		db.Close()
		return nil, err
	}
	err = s.recoverDownloads()
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

func errorFingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func defaultSettings() Settings {
	home, _ := os.UserHomeDir()
	return Settings{DownloadDir: filepath.Join(home, "Downloads", "sharelink-manager"), PathTemplate: DefaultPathTemplate, ScanHours: 6, Concurrent: 2, ScanOnStartup: true, Theme: "system", AutoRetry: true, RetryLimit: 5, CloseBehavior: "ask"}
}

func (s *Store) Settings() (Settings, error) {
	var raw string
	err := s.DB.QueryRow("SELECT value FROM settings WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultSettings(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	settings := defaultSettings()
	err = json.Unmarshal([]byte(raw), &settings)
	if settings.RetryLimit == 0 {
		settings.RetryLimit = 5
	}
	if settings.CloseBehavior == "" {
		settings.CloseBehavior = "ask"
	}
	settings.PathTemplate = normalizePathTemplate(settings.PathTemplate)
	if settings.Theme == "" {
		settings.Theme = "system"
	}
	return settings, err
}
func (s *Store) SaveSettings(settings Settings) error {
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("INSERT INTO settings(id,value) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value", string(raw))
	return err
}

const sourceColumns = `id,name,url,root_id,status,error,files,folders,bytes,added,last_scan,last_attempt,auto_scan,(error_key<>'' AND error_key=ignored_error),issues,provider,password`

type scanner interface{ Scan(...any) error }

func scanSource(r scanner) (Source, error) {
	var s Source
	var raw string
	err := r.Scan(&s.ID, &s.Name, &s.URL, &s.RootID, &s.Status, &s.Error, &s.Files, &s.Folders, &s.Bytes, &s.Added, &s.LastScan, &s.LastAttempt, &s.AutoScan, &s.ErrorIgnored, &raw, &s.Provider, &s.Password)
	if err == nil {
		s.HasPassword = s.Password != ""
		s.Issues = []cloud.NodeIssue{}
		err = json.Unmarshal([]byte(raw), &s.Issues)
	}
	return s, err
}
func (s *Store) Sources() ([]Source, error) {
	rows, err := s.DB.Query("SELECT " + sourceColumns + " FROM sources ORDER BY added,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Source{}
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, source)
	}
	return result, rows.Err()
}
func (s *Store) Source(id string) (Source, error) {
	return scanSource(s.DB.QueryRow("SELECT "+sourceColumns+" FROM sources WHERE id=?", id))
}

func category(name string, directory bool) string {
	if directory {
		return "folder"
	}
	ext := strings.ToLower(filepath.Ext(name))
	for kind, list := range map[string]string{"video": ".mp4 .mkv .avi .mov .webm .m4v .wmv .ts .flv", "image": ".jpg .jpeg .png .gif .webp .avif .bmp .svg .heic .psd .tif .tiff", "audio": ".mp3 .flac .wav .aac .m4a .ogg .opus .ape", "document": ".pdf .epub .mobi .txt .md .doc .docx .xls .xlsx .ppt .pptx .csv .srt .ass .azw3", "archive": ".zip .rar .7z .tar .gz .bz2 .xz .iso"} {
		for _, v := range strings.Fields(list) {
			if ext == v {
				return kind
			}
		}
	}
	return "other"
}

func (s *Store) ApplyScan(source Source, folder cloud.Folder) (int, int, int, error) {
	now := time.Now().Unix()
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT node_id,parent_id,name,path,size,key,modified,version,remote_data FROM entries WHERE source_id=?", source.ID)
	if err != nil {
		return 0, 0, 0, err
	}
	type oldNode struct {
		parent, name, path, key, version, remote string
		size, modified                           int64
	}
	old := map[string]oldNode{}
	for rows.Next() {
		var id string
		var n oldNode
		if err = rows.Scan(&id, &n.parent, &n.name, &n.path, &n.size, &n.key, &n.modified, &n.version, &n.remote); err != nil {
			rows.Close()
			return 0, 0, 0, err
		}
		old[id] = n
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, 0, 0, err
	}
	stmt, err := tx.Prepare(`INSERT INTO entries(source_id,node_id,parent_id,name,path,directory,size,modified,first_seen,changed,category,key,search_text,version,remote_data) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(source_id,node_id) DO UPDATE SET parent_id=excluded.parent_id,name=excluded.name,path=excluded.path,directory=excluded.directory,size=excluded.size,modified=excluded.modified,changed=excluded.changed,category=excluded.category,key=excluded.key,search_text=excluded.search_text,version=excluded.version,remote_data=excluded.remote_data`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer stmt.Close()
	added, changed, removed := 0, 0, 0
	var files, folders, bytes int64
	for _, node := range folder.Nodes {
		if node.Version == "" {
			node.Version = node.Key
		}
		if node.Directory {
			folders++
		} else {
			files++
			bytes += node.Size
		}
		previous, exists := old[node.ID]
		delete(old, node.ID)
		if exists && previous.parent == node.Parent && previous.name == node.Name && previous.path == node.Path && previous.size == node.Size && previous.key == node.Key && previous.modified == node.Modified && previous.version == node.Version && previous.remote == node.RemoteData {
			continue
		}
		if exists {
			changed++
		} else {
			added++
		}
		_, err = stmt.Exec(source.ID, node.ID, node.Parent, node.Name, node.Path, node.Directory, node.Size, node.Modified, now, now, category(node.Name, node.Directory), node.Key, strings.ToLower(node.Name+" "+node.Path), node.Version, node.RemoteData)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	retained := make(map[string]bool, len(folder.UnreadableIDs))
	for _, id := range folder.UnreadableIDs {
		retained[id] = true
	}
	for id := range old {
		if retained[id] {
			continue
		}
		if _, err = tx.Exec("DELETE FROM entries WHERE source_id=? AND node_id=?", source.ID, id); err != nil {
			return 0, 0, 0, err
		}
		removed++
	}
	// Retain undecryptable nodes that still exist in the API's complete node list.
	// Other additions and removals remain accurate even if one node stays broken.
	err = tx.QueryRow("SELECT coalesce(sum(CASE WHEN directory=0 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=1 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=0 THEN size ELSE 0 END),0) FROM entries WHERE source_id=?", source.ID).Scan(&files, &folders, &bytes)
	if err != nil {
		return 0, 0, 0, err
	}
	name := source.Name
	if source.RootID == "" && strings.HasPrefix(name, "分享 ") {
		name = folder.Name
	}
	status, warning, kind := "ready", "", "scan"
	errorKey := ""
	legacyWarning := fmt.Sprintf("跳过 %d 个无法解密的节点或其子节点；可读内容已更新，无法读取的节点保留旧索引。", folder.Unreadable)
	if folder.Unreadable > 0 {
		status = "partial"
		kind = "warning"
		warning = legacyWarning
		if len(folder.Issues) > 0 {
			issue := folder.Issues[0]
			kindName := "文件"
			if issue.Directory {
				kindName = "目录"
			}
			location := issue.ParentPath
			if location == "/" {
				location = "根目录"
			}
			warning = fmt.Sprintf("%s 下的%s无法解密（节点 %s）。", location, kindName, issue.NodeID)
			if len(folder.Issues) > 1 {
				warning += fmt.Sprintf("另有 %d 处，见详情。", len(folder.Issues)-1)
			}
		}
		ids := append([]string(nil), folder.UnreadableIDs...)
		sort.Strings(ids)
		errorKey = errorFingerprint("decrypt:" + strings.Join(ids, ","))
	}
	issues := folder.Issues
	if issues == nil {
		issues = []cloud.NodeIssue{}
	}
	issueJSON, err := json.Marshal(issues)
	if err != nil {
		return 0, 0, 0, err
	}
	_, err = tx.Exec("UPDATE sources SET name=?,root_id=?,status=?,error=?,error_key=?,issues=?,ignored_error=CASE WHEN ?='' THEN '' WHEN ignored_error=error_key AND error_key GLOB 'legacy:*' AND (error=? OR error=?) THEN ? ELSE ignored_error END,files=?,folders=?,bytes=?,last_scan=?,last_attempt=? WHERE id=?", name, folder.ID, status, warning, errorKey, string(issueJSON), errorKey, warning, legacyWarning, errorKey, files, folders, bytes, now, now, source.ID)
	if err != nil {
		return 0, 0, 0, err
	}
	message := fmt.Sprintf("扫描完成：新增 %d，更新 %d，移除 %d", added, changed, removed)
	if source.LastScan == 0 {
		message = fmt.Sprintf("首次索引完成：%d 个文件，%d 个文件夹", files, folders)
	}
	if folder.Unreadable > 0 {
		message = fmt.Sprintf("部分索引完成：%d 个文件，%d 个文件夹；跳过 %d 个无法解密的节点。", files, folders, folder.Unreadable)
	}
	_, err = tx.Exec("INSERT INTO activities(source_id,source_name,kind,message,time) VALUES(?,?,?,?,?)", source.ID, name, kind, message, now)
	if err != nil {
		return 0, 0, 0, err
	}
	err = tx.Commit()
	return added, changed, removed, err
}

const entryColumns = `e.id,e.source_id,s.name,e.node_id,e.parent_id,e.name,e.path,e.directory,e.size,e.modified,e.first_seen,e.changed,e.category,e.key,s.url,s.provider,e.version,e.remote_data`

func scanEntry(row scanner) (Entry, error) {
	var e Entry
	var sourceURL string
	err := row.Scan(&e.ID, &e.SourceID, &e.SourceName, &e.NodeID, &e.ParentID, &e.Name, &e.Path, &e.Directory, &e.Size, &e.Modified, &e.FirstSeen, &e.Changed, &e.Category, &e.Key, &sourceURL, &e.Provider, &e.Version, &e.RemoteData)
	e.URL = sourceURL
	if e.Provider != cloud.OneDrive {
		e.URL = mega.NodeURL(sourceURL, e.NodeID, e.Directory)
	}
	return e, err
}
func (s *Store) Entry(id int64) (Entry, error) {
	return scanEntry(s.DB.QueryRow("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.id=?", id))
}

func (s *Store) Search(o SearchOptions) (SearchResult, error) {
	where := []string{"1=1"}
	args := []any{}
	if o.SourceID != "" {
		where = append(where, "e.source_id=?")
		args = append(args, o.SourceID)
	}
	if o.ParentID != "" {
		where = append(where, "e.parent_id=?")
		args = append(args, o.ParentID)
	}
	if o.ScopeNodeID != "" {
		if o.SourceID == "" {
			return SearchResult{}, errors.New("目录搜索需要指定来源")
		}
		where = append(where, `e.node_id IN (WITH RECURSIVE branch(node_id) AS (SELECT ? UNION SELECT n.node_id FROM entries n JOIN branch b ON n.parent_id=b.node_id WHERE n.source_id=?) SELECT node_id FROM branch) AND e.node_id<>?`)
		args = append(args, o.ScopeNodeID, o.SourceID, o.ScopeNodeID)
	}
	if o.Category != "" {
		where = append(where, "e.category=?")
		args = append(args, o.Category)
	}
	query := strings.TrimSpace(strings.ToLower(o.Query))
	if len(query) > 500 {
		return SearchResult{}, errors.New("搜索文字过长")
	}
	for _, term := range strings.Fields(query) {
		// FTS trigram handles larger substrings; instr preserves one- and two-character Chinese searches.
		if len([]rune(term)) >= 3 && !strings.ContainsAny(term, "\x00") {
			where = append(where, "e.id IN (SELECT rowid FROM entry_search WHERE entry_search MATCH ?)")
			args = append(args, `"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
		} else {
			where = append(where, "instr(e.search_text,?)>0")
			args = append(args, term)
		}
	}
	clause := strings.Join(where, " AND ")
	result := SearchResult{Entries: []Entry{}}
	if err := s.DB.QueryRow("SELECT count(*) FROM entries e WHERE "+clause, args...).Scan(&result.Total); err != nil {
		return result, err
	}
	order := "e.directory DESC,e.name COLLATE NOCASE,e.id"
	switch o.Sort {
	case "newest":
		order = "e.first_seen DESC,e.id DESC"
	case "size":
		order = "e.size DESC,e.id"
	case "modified":
		order = "e.modified DESC,e.id"
	case "name-desc":
		order = "e.directory DESC,e.name COLLATE NOCASE DESC,e.id"
	}
	if o.Limit <= 0 || o.Limit > 200 {
		o.Limit = 100
	}
	if o.Offset < 0 {
		o.Offset = 0
	}
	args = append(args, o.Limit, o.Offset)
	rows, err := s.DB.Query("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE "+clause+" ORDER BY "+order+" LIMIT ? OFFSET ?", args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return result, err
		}
		result.Entries = append(result.Entries, e)
	}
	return result, rows.Err()
}

func (s *Store) Descendants(entry Entry) ([]Entry, error) {
	rows, err := s.DB.Query(`WITH RECURSIVE tree(node_id) AS (SELECT ? UNION SELECT e.node_id FROM entries e JOIN tree t ON e.parent_id=t.node_id WHERE e.source_id=?) SELECT `+entryColumns+` FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.source_id=? AND e.directory=0 AND e.node_id IN (SELECT node_id FROM tree) ORDER BY e.path`, entry.NodeID, entry.SourceID, entry.SourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

func (s *Store) Stats() (Stats, error) {
	var result Stats
	err := s.DB.QueryRow("SELECT coalesce(sum(files),0),coalesce(sum(folders),0),coalesce(sum(bytes),0),count(*),coalesce(max(last_scan),0) FROM sources").Scan(&result.Files, &result.Folders, &result.Bytes, &result.Sources, &result.LastScan)
	if err != nil {
		return result, err
	}
	err = s.DB.QueryRow("SELECT count(*) FROM downloads WHERE status='completed'").Scan(&result.Completed)
	return result, err
}
func (s *Store) Activity(sourceID, sourceName, kind, message string) error {
	_, err := s.DB.Exec("INSERT INTO activities(source_id,source_name,kind,message,time) VALUES(?,?,?,?,?)", sourceID, sourceName, kind, message, time.Now().Unix())
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("DELETE FROM activities WHERE id NOT IN (SELECT id FROM activities ORDER BY id DESC LIMIT 2000)")
	return err
}
func (s *Store) Activities() ([]Activity, error) {
	rows, err := s.DB.Query("SELECT id,source_id,source_name,kind,message,time FROM activities ORDER BY id DESC LIMIT 100")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Activity{}
	for rows.Next() {
		var a Activity
		if err = rows.Scan(&a.ID, &a.SourceID, &a.SourceName, &a.Kind, &a.Message, &a.Time); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
