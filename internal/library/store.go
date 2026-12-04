package library

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	_ "github.com/WenHe233/sharelink-manager/internal/cloud/providers"
	"github.com/WenHe233/sharelink-manager/internal/secrets"
)

const proxyPasswordMask = "******"

type Store struct {
	DB     *sql.DB // write pool (MaxOpenConns=1)
	ReadDB *sql.DB // read-only pool (mode=ro, PRAGMA query_only=ON, MaxOpenConns=4)
	Dir    string
}

func (s *Store) readDB() *sql.DB {
	if s.ReadDB != nil {
		return s.ReadDB
	}
	return s.DB
}

func readOnlySQLiteDSN(dbPath string) (string, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slashed,
		RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)",
	}
	return u.String(), nil
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "library.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库参数失败：%w", err)
	}
	version, err := checkSchemaVersion(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{DB: db, Dir: dir}
	if version < CurrentSchemaVersion {
		_, err = db.Exec(`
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
		if err = migrateV7(db); err != nil {
			db.Close()
			return nil, err
		}
	}

	roDSN, err := readOnlySQLiteDSN(dbPath)
	if err != nil {
		db.Close()
		return nil, err
	}
	readDB, err := sql.Open("sqlite", roDSN)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("打开只读数据库连接池失败：%w", err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err = readDB.Ping(); err != nil {
		readDB.Close()
		db.Close()
		return nil, fmt.Errorf("连接只读数据库失败：%w", err)
	}
	s.ReadDB = readDB

	if err = s.recoverDownloads(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	var firstErr error
	if s.ReadDB != nil {
		if err := s.ReadDB.Close(); err != nil {
			firstErr = err
		}
	}
	if s.DB != nil {
		if err := s.DB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func errorFingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func defaultSettings() Settings {
	home, _ := os.UserHomeDir()
	return Settings{
		DownloadDir:           filepath.Join(home, "Downloads", "sharelink-manager"),
		PathTemplate:          DefaultPathTemplate,
		ScanHours:             6,
		Concurrent:            2,
		ScanOnStartup:         true,
		Theme:                 "system",
		Density:               "compact",
		SkipSingleFileConfirm: false,
		NotifyOnComplete:      true,
		NotifyOnWatch:         true,
		NotifyOnError:         true,
		LaunchAtStartup:       false,
		AutoRetry:             true,
		RetryLimit:            5,
		CloseBehavior:         "ask",
	}
}

type storedSettings struct {
	Settings
	ProxyURLEncrypted string `json:"proxyUrlEncrypted,omitempty"`
}

func hasProxyCredentials(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	return err == nil && u.User != nil
}

// MaskProxyURL hides credentials in a proxy URL while keeping scheme, user, host, and port visible.
func MaskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User == nil {
		return trimmed
	}
	user := u.User.Username()
	var userinfo string
	if _, hasPass := u.User.Password(); hasPass {
		userinfo = url.User(user).String() + ":" + proxyPasswordMask
	} else {
		userinfo = proxyPasswordMask
	}
	clone := *u
	clone.User = nil
	withoutUser := clone.String()
	prefix := u.Scheme + "://"
	if strings.HasPrefix(withoutUser, prefix) {
		return prefix + userinfo + "@" + strings.TrimPrefix(withoutUser, prefix)
	}
	return withoutUser
}

func normalizeLoadedSettings(settings *Settings) {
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
	if settings.Density != "compact" && settings.Density != "comfortable" {
		settings.Density = "compact"
	}
}

// RawSettings returns persisted settings including the decrypted ProxyURL for internal network usage.
func (s *Store) RawSettings() (Settings, error) {
	var raw string
	err := s.readDB().QueryRow("SELECT value FROM settings WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultSettings(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	stored := storedSettings{Settings: defaultSettings()}
	if err = json.Unmarshal([]byte(raw), &stored); err != nil {
		return Settings{}, err
	}
	if stored.ProxyURLEncrypted != "" {
		decrypted, decErr := secrets.Unprotect(stored.ProxyURLEncrypted)
		if decErr != nil {
			// Keep loading settings usable even if DPAPI context changed; user can re-enter proxy.
			stored.Settings.ProxyURL = ""
		} else {
			stored.Settings.ProxyURL = decrypted
		}
	}
	normalizeLoadedSettings(&stored.Settings)
	return stored.Settings, nil
}

// Settings returns UI-safe settings with any ProxyURL credentials masked.
func (s *Store) Settings() (Settings, error) {
	settings, err := s.RawSettings()
	if err != nil {
		return Settings{}, err
	}
	settings.ProxyURL = MaskProxyURL(settings.ProxyURL)
	return settings, nil
}

func (s *Store) marshalSettingsForStorage(settings Settings) (string, Settings, error) {
	existing, err := s.RawSettings()
	if err == nil && hasProxyCredentials(existing.ProxyURL) {
		if strings.TrimSpace(settings.ProxyURL) == MaskProxyURL(existing.ProxyURL) {
			settings.ProxyURL = existing.ProxyURL
		}
	}
	normalizeLoadedSettings(&settings)
	stored := storedSettings{Settings: settings}
	if hasProxyCredentials(settings.ProxyURL) {
		encrypted, encErr := secrets.Protect(strings.TrimSpace(settings.ProxyURL))
		if encErr != nil {
			return "", settings, fmt.Errorf("无法加密保存代理凭据：%w", encErr)
		}
		stored.ProxyURLEncrypted = encrypted
		stored.Settings.ProxyURL = ""
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return "", settings, err
	}
	return string(raw), settings, nil
}

func (s *Store) SaveSettings(settings Settings) error {
	raw, _, err := s.marshalSettingsForStorage(settings)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("INSERT INTO settings(id,value) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value", raw)
	return err
}

const sourceColumns = `id,name,url,root_id,status,error,files,folders,bytes,added,last_scan,last_attempt,auto_scan,(error_key<>'' AND error_key=ignored_error),issues,provider,password,canonical_key,failure_kind,consecutive_failures,next_auto_scan_at,tags,notes,pinned`

type scanner interface{ Scan(...any) error }

func scanSource(r scanner) (Source, error) {
	var s Source
	var rawIssues, rawTags string
	err := r.Scan(
		&s.ID, &s.Name, &s.URL, &s.RootID, &s.Status, &s.Error,
		&s.Files, &s.Folders, &s.Bytes, &s.Added, &s.LastScan, &s.LastAttempt,
		&s.AutoScan, &s.ErrorIgnored, &rawIssues, &s.Provider, &s.Password,
		&s.CanonicalKey, &s.FailureKind, &s.ConsecutiveFailures, &s.NextAutoScanAt,
		&rawTags, &s.Notes, &s.Pinned,
	)
	if err == nil {
		s.HasPassword = s.Password != ""
		s.Issues = []cloud.NodeIssue{}
		if rawIssues != "" {
			err = json.Unmarshal([]byte(rawIssues), &s.Issues)
		}
	}
	if err == nil {
		s.Tags = []string{}
		if rawTags != "" {
			_ = json.Unmarshal([]byte(rawTags), &s.Tags)
		}
		if s.Tags == nil {
			s.Tags = []string{}
		}
	}
	return s, err
}

func (s *Store) Sources() ([]Source, error) {
	rows, err := s.readDB().Query("SELECT " + sourceColumns + " FROM sources ORDER BY pinned DESC,added,id")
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
	return scanSource(s.readDB().QueryRow("SELECT "+sourceColumns+" FROM sources WHERE id=?", id))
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

	var existsCount int
	if err = tx.QueryRow("SELECT count(*) FROM sources WHERE id=?", source.ID).Scan(&existsCount); err != nil {
		return 0, 0, 0, err
	}
	if existsCount == 0 {
		return 0, 0, 0, sql.ErrNoRows
	}

	rows, err := tx.Query("SELECT node_id,parent_id,name,path,size,key,modified,version,remote_data,hash,url FROM entries WHERE source_id=?", source.ID)
	if err != nil {
		return 0, 0, 0, err
	}
	type oldNode struct {
		parent, name, path, key, version, remote, hash, url string
		size, modified                                      int64
	}
	old := map[string]oldNode{}
	for rows.Next() {
		var id string
		var n oldNode
		if err = rows.Scan(&id, &n.parent, &n.name, &n.path, &n.size, &n.key, &n.modified, &n.version, &n.remote, &n.hash, &n.url); err != nil {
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
	stmt, err := tx.Prepare(`INSERT INTO entries(source_id,node_id,parent_id,name,path,directory,size,modified,first_seen,changed,category,key,search_text,version,remote_data,hash,url) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(source_id,node_id) DO UPDATE SET parent_id=excluded.parent_id,name=excluded.name,path=excluded.path,directory=excluded.directory,size=excluded.size,modified=excluded.modified,changed=excluded.changed,category=excluded.category,key=excluded.key,search_text=excluded.search_text,version=excluded.version,remote_data=excluded.remote_data,hash=excluded.hash,url=excluded.url`)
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
		if exists && previous.parent == node.Parent && previous.name == node.Name && previous.path == node.Path && previous.size == node.Size && previous.key == node.Key && previous.modified == node.Modified && previous.version == node.Version && previous.remote == node.RemoteData && previous.hash == node.Hash && previous.url == node.URL {
			continue
		}
		if exists {
			changed++
		} else {
			added++
		}
		_, err = stmt.Exec(source.ID, node.ID, node.Parent, node.Name, node.Path, node.Directory, node.Size, node.Modified, now, now, category(node.Name, node.Directory), node.Key, strings.ToLower(node.Name+" "+node.Path), node.Version, node.RemoteData, node.Hash, node.URL)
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
	if err = recomputeFolderRollupsTx(tx, source.ID); err != nil {
		return 0, 0, 0, err
	}
	// Retain undecryptable nodes that still exist in the API's complete node list.
	// Other additions and removals remain accurate even if one node stays broken.
	err = tx.QueryRow("SELECT coalesce(sum(CASE WHEN directory=0 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=1 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=0 THEN size ELSE 0 END),0) FROM entries WHERE source_id=?", source.ID).Scan(&files, &folders, &bytes)
	if err != nil {
		return 0, 0, 0, err
	}
	name := source.Name
	if source.RootID == "" && strings.HasPrefix(name, "分享 ") && strings.TrimSpace(folder.Name) != "" {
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
	_, err = tx.Exec(`UPDATE sources SET name=?,root_id=?,status=?,error=?,error_key=?,issues=?,
ignored_error=CASE WHEN ?='' THEN '' WHEN ignored_error=error_key AND error_key GLOB 'legacy:*' AND (error=? OR error=?) THEN ? ELSE ignored_error END,
failure_kind='',consecutive_failures=0,next_auto_scan_at=0,
files=?,folders=?,bytes=?,last_scan=?,last_attempt=? WHERE id=?`,
		name, folder.ID, status, warning, errorKey, string(issueJSON),
		errorKey, warning, legacyWarning, errorKey,
		files, folders, bytes, now, now, source.ID,
	)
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
	_, err = tx.Exec("INSERT INTO activities(source_id,source_name,download_id,kind,message,time) VALUES(?,?,?,?,?,?)", source.ID, name, "", kind, message, now)
	if err != nil {
		return 0, 0, 0, err
	}
	err = tx.Commit()
	return added, changed, removed, err
}

// ApplySubtreeScan updates only the indexed entries within rootNodeID's subtree
// (used by Watch scans when a provider implements cloud.SubtreeScanner) and
// recomputes folder descendant rollups and source totals atomically.
func (s *Store) ApplySubtreeScan(source Source, rootNodeID string, sub cloud.ScanResult) (int, int, int, error) {
	now := time.Now().Unix()
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()

	var existsCount int
	if err = tx.QueryRow("SELECT count(*) FROM sources WHERE id=?", source.ID).Scan(&existsCount); err != nil {
		return 0, 0, 0, err
	}
	if existsCount == 0 {
		return 0, 0, 0, sql.ErrNoRows
	}

	rows, err := tx.Query(`WITH RECURSIVE branch(node_id) AS (
 SELECT ?
 UNION
 SELECT n.node_id FROM branch b CROSS JOIN entries n ON n.source_id=? AND n.parent_id=b.node_id WHERE n.directory=1
)
SELECT e.node_id,e.parent_id,e.name,e.path,e.size,e.key,e.modified,e.version,e.remote_data,e.hash,e.url
FROM branch b
CROSS JOIN entries e ON e.source_id=? AND e.parent_id=b.node_id
WHERE e.node_id<>?`,
		rootNodeID, source.ID, source.ID, rootNodeID,
	)
	if err != nil {
		return 0, 0, 0, err
	}
	type oldNode struct {
		parent, name, path, key, version, remote, hash, url string
		size, modified                                      int64
	}
	old := map[string]oldNode{}
	for rows.Next() {
		var id string
		var n oldNode
		if err = rows.Scan(&id, &n.parent, &n.name, &n.path, &n.size, &n.key, &n.modified, &n.version, &n.remote, &n.hash, &n.url); err != nil {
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

	stmt, err := tx.Prepare(`INSERT INTO entries(source_id,node_id,parent_id,name,path,directory,size,modified,first_seen,changed,category,key,search_text,version,remote_data,hash,url) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(source_id,node_id) DO UPDATE SET parent_id=excluded.parent_id,name=excluded.name,path=excluded.path,directory=excluded.directory,size=excluded.size,modified=excluded.modified,changed=excluded.changed,category=excluded.category,key=excluded.key,search_text=excluded.search_text,version=excluded.version,remote_data=excluded.remote_data,hash=excluded.hash,url=excluded.url`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer stmt.Close()

	added, changed, removed := 0, 0, 0
	for _, node := range sub.Nodes {
		if node.ID == rootNodeID {
			continue
		}
		if node.Version == "" {
			node.Version = node.Key
		}
		previous, exists := old[node.ID]
		delete(old, node.ID)
		if exists && previous.parent == node.Parent && previous.name == node.Name && previous.path == node.Path && previous.size == node.Size && previous.key == node.Key && previous.modified == node.Modified && previous.version == node.Version && previous.remote == node.RemoteData && previous.hash == node.Hash && previous.url == node.URL {
			continue
		}
		if exists {
			changed++
		} else {
			added++
		}
		if _, err = stmt.Exec(source.ID, node.ID, node.Parent, node.Name, node.Path, node.Directory, node.Size, node.Modified, now, now, category(node.Name, node.Directory), node.Key, strings.ToLower(node.Name+" "+node.Path), node.Version, node.RemoteData, node.Hash, node.URL); err != nil {
			return 0, 0, 0, err
		}
	}

	retained := make(map[string]bool, len(sub.UnreadableIDs))
	for _, id := range sub.UnreadableIDs {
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

	if err = recomputeFolderRollupsTx(tx, source.ID); err != nil {
		return 0, 0, 0, err
	}
	var files, folders, totalBytes int64
	if err = tx.QueryRow("SELECT coalesce(sum(CASE WHEN directory=0 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=1 THEN 1 ELSE 0 END),0),coalesce(sum(CASE WHEN directory=0 THEN size ELSE 0 END),0) FROM entries WHERE source_id=?", source.ID).Scan(&files, &folders, &totalBytes); err != nil {
		return 0, 0, 0, err
	}
	if _, err = tx.Exec("UPDATE sources SET files=?,folders=?,bytes=?,last_attempt=? WHERE id=?", files, folders, totalBytes, now, source.ID); err != nil {
		return 0, 0, 0, err
	}
	return added, changed, removed, tx.Commit()
}

const entryColumns = `e.id,e.source_id,s.name,e.node_id,e.parent_id,e.name,e.path,e.directory,e.size,e.descendant_files,e.descendant_size,e.modified,e.first_seen,e.changed,e.category,e.hash,e.url,e.key,s.url,s.provider,e.version,e.remote_data`

func scanEntry(row scanner) (Entry, error) {
	var e Entry
	var sourceURL string
	err := row.Scan(
		&e.ID, &e.SourceID, &e.SourceName, &e.NodeID, &e.ParentID,
		&e.Name, &e.Path, &e.Directory, &e.Size, &e.DescendantFiles, &e.DescendantSize,
		&e.Modified, &e.FirstSeen, &e.Changed, &e.Category, &e.Hash, &e.URL,
		&e.Key, &sourceURL, &e.Provider, &e.Version, &e.RemoteData,
	)
	if err == nil && strings.TrimSpace(e.URL) == "" {
		e.URL = cloud.DefaultRegistry.NodeURL(e.Provider, sourceURL, cloud.Node{
			ID:        e.NodeID,
			Name:      e.Name,
			Path:      e.Path,
			Directory: e.Directory,
		})
	}
	return e, err
}

func (s *Store) Entry(id int64) (Entry, error) {
	return scanEntry(s.readDB().QueryRow("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.id=?", id))
}

func escapeLikePattern(raw string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(raw)
}

func downloadStatusRank(status string) int {
	switch status {
	case "completed":
		return 6
	case "downloading", "verifying":
		return 5
	case "queued", "retry_wait":
		return 4
	case "paused":
		return 3
	case "failed":
		return 2
	case "canceled":
		return 1
	default:
		return 0
	}
}

func (s *Store) attachDownloadStatus(entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	type pair struct{ sourceID, nodeID string }
	bySource := map[string][]string{}
	seenPair := map[pair]bool{}
	for _, e := range entries {
		if e.Directory {
			continue
		}
		p := pair{e.SourceID, e.NodeID}
		if seenPair[p] {
			continue
		}
		seenPair[p] = true
		bySource[e.SourceID] = append(bySource[e.SourceID], e.NodeID)
	}
	if len(bySource) == 0 {
		return nil
	}

	type dlInfo struct {
		id      string
		status  string
		updated int64
		rank    int
	}
	best := map[pair]dlInfo{}
	for sourceID, nodeIDs := range bySource {
		placeholders := strings.Repeat("?,", len(nodeIDs))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(nodeIDs)+1)
		args = append(args, sourceID)
		for _, nid := range nodeIDs {
			args = append(args, nid)
		}
		rows, err := s.readDB().Query("SELECT id,node_id,status,updated FROM downloads WHERE source_id=? AND node_id IN ("+placeholders+")", args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, nodeID, status string
			var updated int64
			if err = rows.Scan(&id, &nodeID, &status, &updated); err != nil {
				rows.Close()
				return err
			}
			p := pair{sourceID, nodeID}
			rank := downloadStatusRank(status)
			prev, exists := best[p]
			if !exists || rank > prev.rank || (rank == prev.rank && updated > prev.updated) {
				best[p] = dlInfo{id: id, status: status, updated: updated, rank: rank}
			}
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	for i := range entries {
		if entries[i].Directory {
			continue
		}
		if info, ok := best[pair{entries[i].SourceID, entries[i].NodeID}]; ok {
			entries[i].DownloadStatus = info.status
			entries[i].DownloadID = info.id
		}
	}
	return nil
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
	useSubtree := false
	if o.ScopeNodeID != "" {
		if o.SourceID == "" {
			return SearchResult{}, errors.New("目录搜索需要指定来源")
		}
		var rootID string
		_ = s.readDB().QueryRow("SELECT root_id FROM sources WHERE id=?", o.SourceID).Scan(&rootID)
		if rootID == "" || o.ScopeNodeID != rootID {
			useSubtree = true
		}
		where = append(where, "e.node_id<>?")
		args = append(args, o.ScopeNodeID)
	}
	if o.Category != "" {
		where = append(where, "e.category=?")
		args = append(args, o.Category)
	}
	if extRaw := strings.TrimSpace(o.Ext); extRaw != "" {
		parts := strings.FieldsFunc(extRaw, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t'
		})
		var extClauses []string
		for _, p := range parts {
			p = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(p), "."))
			if p == "" {
				continue
			}
			extClauses = append(extClauses, `lower(e.name) LIKE ? ESCAPE '\'`)
			args = append(args, "%."+escapeLikePattern(p))
		}
		if len(extClauses) > 0 {
			where = append(where, "e.directory=0 AND ("+strings.Join(extClauses, " OR ")+")")
		}
	}
	if excludeRaw := strings.TrimSpace(strings.ToLower(o.Exclude)); excludeRaw != "" {
		if len(excludeRaw) > 500 {
			return SearchResult{}, errors.New("排除词过长")
		}
		for _, term := range strings.Fields(excludeRaw) {
			where = append(where, "instr(e.search_text,?)=0")
			args = append(args, term)
		}
	}
	if o.MinSize > 0 {
		where = append(where, "e.directory=0 AND e.size>=?")
		args = append(args, o.MinSize)
	}
	if o.MaxSize > 0 {
		where = append(where, "e.directory=0 AND e.size<=?")
		args = append(args, o.MaxSize)
	}
	if o.RecentDays > 0 {
		cutoff := time.Now().AddDate(0, 0, -o.RecentDays).Unix()
		where = append(where, "e.first_seen>=?")
		args = append(args, cutoff)
	}
	if o.OnlyUndownloaded {
		where = append(where, "e.directory=0 AND NOT EXISTS (SELECT 1 FROM downloads d WHERE d.source_id=e.source_id AND d.node_id=e.node_id AND d.status='completed')")
	}
	if prov := strings.TrimSpace(o.Provider); prov != "" {
		if spec, ok := cloud.DefaultRegistry.Spec(prov); ok {
			prov = spec.ID
		}
		where = append(where, "s.provider=?")
		args = append(args, prov)
	}
	if tag := strings.TrimSpace(o.Tag); tag != "" {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(s.tags) WHERE lower(value)=lower(?))")
		args = append(args, tag)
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
	ctePrefix := ""
	fromClause := "FROM entries e JOIN sources s ON s.id=e.source_id"
	var cteArgs []any
	if useSubtree {
		ctePrefix = `WITH RECURSIVE branch(node_id) AS (SELECT ? UNION SELECT n.node_id FROM branch b CROSS JOIN entries n ON n.source_id=? AND n.parent_id=b.node_id WHERE n.directory=1) `
		fromClause = "FROM branch b CROSS JOIN entries e ON e.source_id=? AND e.parent_id=b.node_id JOIN sources s ON s.id=e.source_id"
		cteArgs = []any{o.ScopeNodeID, o.SourceID, o.SourceID}
	}
	countArgs := make([]any, 0, len(cteArgs)+len(args))
	countArgs = append(countArgs, cteArgs...)
	countArgs = append(countArgs, args...)
	result := SearchResult{Entries: []Entry{}}
	if err := s.readDB().QueryRow(ctePrefix+"SELECT count(*) "+fromClause+" WHERE "+clause, countArgs...).Scan(&result.Total); err != nil {
		return result, err
	}
	order := "e.directory DESC,e.name COLLATE NOCASE,e.id"
	switch o.Sort {
	case "newest":
		order = "e.first_seen DESC,e.id DESC"
	case "size":
		order = "CASE WHEN e.directory=1 THEN e.descendant_size ELSE e.size END DESC,e.id"
	case "size_asc", "size-asc":
		order = "CASE WHEN e.directory=1 THEN e.descendant_size ELSE e.size END ASC,e.id"
	case "modified":
		order = "e.modified DESC,e.id"
	case "changed":
		order = "e.changed DESC,e.id DESC"
	case "name-desc":
		order = "e.directory DESC,e.name COLLATE NOCASE DESC,e.id"
	}
	if o.Limit <= 0 || o.Limit > 200 {
		o.Limit = 100
	}
	if o.Offset < 0 {
		o.Offset = 0
	}
	rowArgs := make([]any, 0, len(countArgs)+2)
	rowArgs = append(rowArgs, countArgs...)
	rowArgs = append(rowArgs, o.Limit, o.Offset)
	rows, err := s.readDB().Query(ctePrefix+"SELECT "+entryColumns+" "+fromClause+" WHERE "+clause+" ORDER BY "+order+" LIMIT ? OFFSET ?", rowArgs...)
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
	if err = rows.Err(); err != nil {
		return result, err
	}
	if err = s.attachDownloadStatus(result.Entries); err != nil {
		return result, err
	}
	return result, nil
}

// FindDuplicates discovers cross-source (and intra-source) duplicate files first
// by non-empty content hash, then by matching (size > 0, lower(name)) for remaining files.
func (s *Store) FindDuplicates(minSize int64) ([]DuplicateGroup, error) {
	if minSize <= 0 {
		minSize = 1
	}
	groups := []DuplicateGroup{}
	groupedEntryIDs := map[int64]bool{}

	// 1. Exact hash duplicates
	hashRows, err := s.readDB().Query(`
SELECT `+entryColumns+`
FROM entries e JOIN sources s ON s.id=e.source_id
WHERE e.directory=0 AND e.size>=? AND e.hash<>''
  AND e.hash IN (SELECT hash FROM entries WHERE directory=0 AND size>=? AND hash<>'' GROUP BY hash HAVING count(*)>1)
ORDER BY e.hash, e.size DESC, e.source_id, e.path`, minSize, minSize)
	if err != nil {
		return nil, err
	}
	byHash := map[string][]Entry{}
	var hashOrder []string
	for hashRows.Next() {
		e, scanErr := scanEntry(hashRows)
		if scanErr != nil {
			hashRows.Close()
			return nil, scanErr
		}
		if _, ok := byHash[e.Hash]; !ok {
			hashOrder = append(hashOrder, e.Hash)
		}
		byHash[e.Hash] = append(byHash[e.Hash], e)
		groupedEntryIDs[e.ID] = true
	}
	if err = hashRows.Err(); err != nil {
		hashRows.Close()
		return nil, err
	}
	hashRows.Close()

	for _, h := range hashOrder {
		items := byHash[h]
		if len(items) < 2 {
			continue
		}
		_ = s.attachDownloadStatus(items)
		groups = append(groups, DuplicateGroup{
			Key:        "hash:" + h,
			MatchKind:  "hash",
			Name:       items[0].Name,
			Size:       items[0].Size,
			Hash:       h,
			WastedSize: int64(len(items)-1) * items[0].Size,
			Entries:    items,
		})
	}

	// 2. Fallback (size > 0, lower(name)) duplicates for entries not already grouped by hash
	nameRows, err := s.readDB().Query(`
SELECT `+entryColumns+`
FROM entries e JOIN sources s ON s.id=e.source_id
WHERE e.directory=0 AND e.size>=?
  AND EXISTS (
    SELECT 1 FROM entries e2
    WHERE e2.directory=0 AND e2.size=e.size AND lower(e2.name)=lower(e.name) AND e2.id<>e.id
  )
ORDER BY e.size DESC, lower(e.name), e.source_id, e.path`, minSize)
	if err != nil {
		return nil, err
	}
	type nameKey struct {
		size int64
		name string
	}
	byName := map[nameKey][]Entry{}
	var nameOrder []nameKey
	for nameRows.Next() {
		e, scanErr := scanEntry(nameRows)
		if scanErr != nil {
			nameRows.Close()
			return nil, scanErr
		}
		if groupedEntryIDs[e.ID] {
			continue
		}
		k := nameKey{size: e.Size, name: strings.ToLower(e.Name)}
		if _, ok := byName[k]; !ok {
			nameOrder = append(nameOrder, k)
		}
		byName[k] = append(byName[k], e)
	}
	if err = nameRows.Err(); err != nil {
		nameRows.Close()
		return nil, err
	}
	nameRows.Close()

	for _, k := range nameOrder {
		items := byName[k]
		if len(items) < 2 {
			continue
		}
		_ = s.attachDownloadStatus(items)
		groups = append(groups, DuplicateGroup{
			Key:        fmt.Sprintf("name:%d:%s", k.size, k.name),
			MatchKind:  "name_size",
			Name:       items[0].Name,
			Size:       items[0].Size,
			WastedSize: int64(len(items)-1) * items[0].Size,
			Entries:    items,
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].WastedSize != groups[j].WastedSize {
			return groups[i].WastedSize > groups[j].WastedSize
		}
		if groups[i].Size != groups[j].Size {
			return groups[i].Size > groups[j].Size
		}
		return strings.ToLower(groups[i].Name) < strings.ToLower(groups[j].Name)
	})
	return groups, nil
}

func (s *Store) ListDownloads(filter DownloadFilter) (DownloadPage, error) {
	page := DownloadPage{Items: []Download{}}
	// Global tab counts
	if err := s.readDB().QueryRow(`SELECT
 coalesce(sum(CASE WHEN status IN ('queued','downloading','verifying','paused','retry_wait') THEN 1 ELSE 0 END),0),
 coalesce(sum(CASE WHEN status='completed' THEN 1 ELSE 0 END),0),
 coalesce(sum(CASE WHEN status='failed' THEN 1 ELSE 0 END),0)
FROM downloads`).Scan(&page.Active, &page.Completed, &page.Failed); err != nil {
		return page, err
	}

	where := []string{"1=1"}
	args := []any{}
	switch strings.ToLower(strings.TrimSpace(filter.Status)) {
	case "", "all":
	case "active":
		where = append(where, "status IN ('queued','downloading','verifying','paused','retry_wait')")
	default:
		where = append(where, "status=?")
		args = append(args, strings.ToLower(strings.TrimSpace(filter.Status)))
	}
	if filter.SourceID != "" {
		where = append(where, "source_id=?")
		args = append(args, filter.SourceID)
	}
	if filter.WatchID != "" {
		where = append(where, "watch_id=?")
		args = append(args, filter.WatchID)
	}
	if q := strings.TrimSpace(strings.ToLower(filter.Query)); q != "" {
		where = append(where, "(instr(lower(name),?)>0 OR instr(lower(path),?)>0 OR instr(lower(source_name),?)>0)")
		args = append(args, q, q, q)
	}
	clause := strings.Join(where, " AND ")
	if err := s.readDB().QueryRow("SELECT count(*) FROM downloads WHERE "+clause, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := s.readDB().Query("SELECT "+downloadSelectColumns+" FROM downloads WHERE "+clause+" ORDER BY CASE WHEN status IN ('downloading','verifying') THEN 0 WHEN status IN ('queued','retry_wait') THEN 1 ELSE 2 END, priority DESC, created DESC, rowid DESC LIMIT ? OFFSET ?", args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		d, scanErr := scanDownload(rows)
		if scanErr != nil {
			return page, scanErr
		}
		page.Items = append(page.Items, d)
	}
	return page, rows.Err()
}

func (s *Store) ListActivities(filter ActivityFilter) (ActivityPage, error) {
	page := ActivityPage{Items: []Activity{}}
	where := []string{"1=1"}
	args := []any{}
	if kind := strings.TrimSpace(strings.ToLower(filter.Kind)); kind != "" && kind != "all" {
		where = append(where, "kind=?")
		args = append(args, kind)
	}
	if filter.SourceID != "" {
		where = append(where, "source_id=?")
		args = append(args, filter.SourceID)
	}
	if q := strings.TrimSpace(strings.ToLower(filter.Query)); q != "" {
		where = append(where, "(instr(lower(message),?)>0 OR instr(lower(source_name),?)>0)")
		args = append(args, q, q)
	}
	clause := strings.Join(where, " AND ")
	if err := s.readDB().QueryRow("SELECT count(*) FROM activities WHERE "+clause, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := s.readDB().Query("SELECT id,source_id,source_name,download_id,kind,message,time FROM activities WHERE "+clause+" ORDER BY id DESC LIMIT ? OFFSET ?", args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Activity
		if err = rows.Scan(&a.ID, &a.SourceID, &a.SourceName, &a.DownloadID, &a.Kind, &a.Message, &a.Time); err != nil {
			return page, err
		}
		page.Items = append(page.Items, a)
	}
	return page, rows.Err()
}

func (s *Store) Descendants(entry Entry) ([]Entry, error) {
	var rows *sql.Rows
	var err error
	if !entry.Directory {
		rows, err = s.readDB().Query("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.source_id=? AND e.node_id=? AND e.directory=0 ORDER BY e.path", entry.SourceID, entry.NodeID)
	} else {
		skipSubtree := entry.NodeID == ""
		if !skipSubtree {
			var rootID string
			if scanErr := s.readDB().QueryRow("SELECT root_id FROM sources WHERE id=?", entry.SourceID).Scan(&rootID); scanErr == nil && rootID != "" && entry.NodeID == rootID {
				skipSubtree = true
			}
		}
		if skipSubtree {
			rows, err = s.readDB().Query("SELECT "+entryColumns+" FROM entries e JOIN sources s ON s.id=e.source_id WHERE e.source_id=? AND e.directory=0 ORDER BY e.path", entry.SourceID)
		} else {
			rows, err = s.readDB().Query(`WITH RECURSIVE branch(node_id) AS (
 SELECT ?
 UNION
 SELECT n.node_id FROM branch b CROSS JOIN entries n ON n.source_id=? AND n.parent_id=b.node_id WHERE n.directory=1
)
SELECT `+entryColumns+`
FROM branch b
CROSS JOIN entries e ON e.source_id=? AND e.parent_id=b.node_id
JOIN sources s ON s.id=e.source_id
WHERE e.directory=0
ORDER BY e.path`, entry.NodeID, entry.SourceID, entry.SourceID)
		}
	}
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
	err := s.readDB().QueryRow("SELECT coalesce(sum(files),0),coalesce(sum(folders),0),coalesce(sum(bytes),0),count(*),coalesce(max(last_scan),0) FROM sources").Scan(&result.Files, &result.Folders, &result.Bytes, &result.Sources, &result.LastScan)
	if err != nil {
		return result, err
	}
	err = s.readDB().QueryRow("SELECT count(*) FROM downloads WHERE status='completed'").Scan(&result.Completed)
	return result, err
}

func (s *Store) Activity(sourceID, sourceName, kind, message string) error {
	return s.ActivityWithDownload(sourceID, sourceName, "", kind, message)
}

func (s *Store) ActivityWithDownload(sourceID, sourceName, downloadID, kind, message string) error {
	_, err := s.DB.Exec("INSERT INTO activities(source_id,source_name,download_id,kind,message,time) VALUES(?,?,?,?,?,?)", sourceID, sourceName, downloadID, kind, message, time.Now().Unix())
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("DELETE FROM activities WHERE id NOT IN (SELECT id FROM activities ORDER BY id DESC LIMIT 2000)")
	return err
}

func (s *Store) Activities() ([]Activity, error) {
	rows, err := s.readDB().Query("SELECT id,source_id,source_name,download_id,kind,message,time FROM activities ORDER BY id DESC LIMIT 100")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Activity{}
	for rows.Next() {
		var a Activity
		if err = rows.Scan(&a.ID, &a.SourceID, &a.SourceName, &a.DownloadID, &a.Kind, &a.Message, &a.Time); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
