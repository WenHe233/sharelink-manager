// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	_ "github.com/WenHe233/sharelink-manager/internal/cloud/providers"
)

const CurrentSchemaVersion = 7

func checkSchemaVersion(db *sql.DB) (int, error) {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("无法读取数据库版本：%w", err)
	}
	if version > CurrentSchemaVersion {
		return version, fmt.Errorf("数据库版本（v%d）高于当前程序支持的版本（v%d），请升级 sharelink-manager 后再打开资料库", version, CurrentSchemaVersion)
	}
	return version, nil
}

func tableColumnsTx(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var def any
		if err = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func addMissingColumnsTx(tx *sql.Tx, table string, defs []struct{ name, definition string }) error {
	cols, err := tableColumnsTx(tx, table)
	if err != nil {
		return err
	}
	for _, col := range defs {
		if !cols[col.name] {
			if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// migrateV7 atomically upgrades the schema to v7, including the strict SQLite
// 12-step safe rebuild of `watches` (dropping UNIQUE(source_id,node_id,download_dir)
// without cascading deletes to `watch_seen`), canonical_key backfill, and bottom-up
// O(N) folder descendant rollup backfill.
func migrateV7(db *sql.DB) error {
	version, err := checkSchemaVersion(db)
	if err != nil {
		return err
	}
	if version >= CurrentSchemaVersion {
		return nil
	}

	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Step 1 (outside transaction): disable foreign keys so DROP TABLE watches
	// cannot cascade-delete watch_seen rows.
	if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return fmt.Errorf("升级数据库 v7 失败（关闭外键检查）：%w", err)
	}
	fkRestored := false
	defer func() {
		if !fkRestored {
			_, _ = conn.ExecContext(ctx, "PRAGMA foreign_keys=ON")
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. sources additions + canonical_key backfill
	if err = addMissingColumnsTx(tx, "sources", []struct{ name, definition string }{
		{"canonical_key", "TEXT NOT NULL DEFAULT ''"},
		{"failure_kind", "TEXT NOT NULL DEFAULT ''"},
		{"consecutive_failures", "INTEGER NOT NULL DEFAULT 0"},
		{"next_auto_scan_at", "INTEGER NOT NULL DEFAULT 0"},
		{"tags", "TEXT NOT NULL DEFAULT '[]'"},
		{"notes", "TEXT NOT NULL DEFAULT ''"},
		{"pinned", "INTEGER NOT NULL DEFAULT 0"},
	}); err != nil {
		return fmt.Errorf("升级 sources 表失败：%w", err)
	}
	if _, err = tx.Exec("CREATE INDEX IF NOT EXISTS idx_sources_canonical_key ON sources(canonical_key)"); err != nil {
		return err
	}
	if err = backfillCanonicalKeysTx(tx); err != nil {
		return fmt.Errorf("回填来源规范标识失败：%w", err)
	}

	// 2. entries additions + dedup indexes + descendant rollup backfill
	if err = addMissingColumnsTx(tx, "entries", []struct{ name, definition string }{
		{"descendant_files", "INTEGER NOT NULL DEFAULT 0"},
		{"descendant_size", "INTEGER NOT NULL DEFAULT 0"},
		{"hash", "TEXT NOT NULL DEFAULT ''"},
		{"url", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return fmt.Errorf("升级 entries 表失败：%w", err)
	}
	if _, err = tx.Exec(`
CREATE INDEX IF NOT EXISTS idx_entries_hash ON entries(hash) WHERE hash <> '';
CREATE INDEX IF NOT EXISTS idx_entries_size_name ON entries(size, name COLLATE NOCASE) WHERE directory=0 AND size>0;
`); err != nil {
		return err
	}
	if err = backfillAllFolderRollupsTx(tx); err != nil {
		return fmt.Errorf("回填目录统计失败：%w", err)
	}

	// 3. watches 12-step safe table rebuild (drops UNIQUE(source_id, node_id, download_dir))
	if err = rebuildWatchesTableTx(tx); err != nil {
		return fmt.Errorf("重建 watches 表失败：%w", err)
	}

	// 4. downloads additions + target/queue indexes
	if err = addMissingColumnsTx(tx, "downloads", []struct{ name, definition string }{
		{"priority", "INTEGER NOT NULL DEFAULT 0"},
		{"watch_id", "TEXT NOT NULL DEFAULT ''"},
		{"conflict_policy", "TEXT NOT NULL DEFAULT 'rename'"},
	}); err != nil {
		return fmt.Errorf("升级 downloads 表失败：%w", err)
	}
	if _, err = tx.Exec(`
CREATE INDEX IF NOT EXISTS idx_downloads_target ON downloads(directory COLLATE NOCASE, relative_path COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_downloads_queue ON downloads(status, priority DESC, created ASC);
`); err != nil {
		return err
	}

	// 5. activities structured download_id + indexes
	if err = addMissingColumnsTx(tx, "activities", []struct{ name, definition string }{
		{"download_id", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return fmt.Errorf("升级 activities 表失败：%w", err)
	}
	if _, err = tx.Exec(`
CREATE INDEX IF NOT EXISTS idx_activities_kind_time ON activities(kind, time DESC);
CREATE INDEX IF NOT EXISTS idx_activities_source_time ON activities(source_id, time DESC);
`); err != nil {
		return err
	}

	if _, err = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", CurrentSchemaVersion)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("提交数据库 v7 升级失败：%w", err)
	}

	// Step 11 (outside transaction): verify referential integrity across entire DB.
	fkRows, err := conn.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("数据库外键完整性检查失败：%w", err)
	}
	var violations []string
	for fkRows.Next() {
		var tbl, parent string
		var rowid, fkid sql.NullInt64
		if scanErr := fkRows.Scan(&tbl, &rowid, &parent, &fkid); scanErr == nil {
			violations = append(violations, fmt.Sprintf("%s(rowid=%d)->%s", tbl, rowid.Int64, parent))
		}
	}
	fkErr := fkRows.Err()
	fkRows.Close()
	if fkErr != nil {
		return fkErr
	}
	if len(violations) > 0 {
		return fmt.Errorf("数据库升级后外键校验失败：%s", strings.Join(violations, "; "))
	}

	// Step 12: re-enable foreign key enforcement.
	if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		return fmt.Errorf("恢复外键检查失败：%w", err)
	}
	fkRestored = true
	return nil
}

func backfillCanonicalKeysTx(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id, provider, url FROM sources WHERE canonical_key=''")
	if err != nil {
		return err
	}
	type srcRow struct {
		id, provider, rawURL string
	}
	var pending []srcRow
	for rows.Next() {
		var r srcRow
		if err = rows.Scan(&r.id, &r.provider, &r.rawURL); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(pending) == 0 {
		return nil
	}
	stmt, err := tx.Prepare("UPDATE sources SET canonical_key=? WHERE id=?")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range pending {
		key := cloud.DefaultRegistry.CanonicalKey(r.provider, r.rawURL)
		if _, err = stmt.Exec(key, r.id); err != nil {
			return err
		}
	}
	return nil
}

func rebuildWatchesTableTx(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "watches")
	if err != nil {
		return err
	}
	_, err = tx.Exec(`CREATE TABLE watches_new (
 id TEXT PRIMARY KEY,
 source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL,
 path TEXT NOT NULL,
 download_dir TEXT NOT NULL,
 interval_minutes INTEGER NOT NULL,
 enabled INTEGER NOT NULL,
 include_existing INTEGER NOT NULL,
 initialized INTEGER NOT NULL DEFAULT 0,
 last_check INTEGER NOT NULL DEFAULT 0,
 last_attempt INTEGER NOT NULL DEFAULT 0,
 last_added INTEGER NOT NULL DEFAULT 0,
 total_added INTEGER NOT NULL DEFAULT 0,
 error TEXT NOT NULL DEFAULT '',
 name TEXT NOT NULL DEFAULT '',
 pattern TEXT NOT NULL DEFAULT '',
 use_regex INTEGER NOT NULL DEFAULT 0,
 match_target TEXT NOT NULL DEFAULT 'name',
 path_template TEXT NOT NULL DEFAULT '',
 exclude_pattern TEXT NOT NULL DEFAULT '',
 min_size INTEGER NOT NULL DEFAULT 0,
 max_size INTEGER NOT NULL DEFAULT 0,
 categories TEXT NOT NULL DEFAULT '[]'
)`)
	if err != nil {
		return err
	}

	colExpr := func(name, fallback string) string {
		if cols[name] {
			return name
		}
		return fallback
	}
	copySQL := fmt.Sprintf(`INSERT INTO watches_new(
 id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,
 initialized,last_check,last_attempt,last_added,total_added,error,
 name,pattern,use_regex,match_target,path_template,
 exclude_pattern,min_size,max_size,categories
) SELECT
 id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,
 initialized,last_check,last_attempt,last_added,total_added,error,
 %s,%s,%s,%s,%s,
 %s,%s,%s,%s
 FROM watches`,
		colExpr("name", "''"),
		colExpr("pattern", "''"),
		colExpr("use_regex", "0"),
		colExpr("match_target", "'name'"),
		colExpr("path_template", "''"),
		colExpr("exclude_pattern", "''"),
		colExpr("min_size", "0"),
		colExpr("max_size", "0"),
		colExpr("categories", "'[]'"),
	)
	if _, err = tx.Exec(copySQL); err != nil {
		return err
	}
	if _, err = tx.Exec("DROP TABLE watches"); err != nil {
		return err
	}
	if _, err = tx.Exec("ALTER TABLE watches_new RENAME TO watches"); err != nil {
		return err
	}
	_, err = tx.Exec("CREATE INDEX IF NOT EXISTS idx_watches_source ON watches(source_id)")
	return err
}

func backfillAllFolderRollupsTx(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id FROM sources")
	if err != nil {
		return err
	}
	var sourceIDs []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		sourceIDs = append(sourceIDs, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, sourceID := range sourceIDs {
		if err = recomputeFolderRollupsTx(tx, sourceID); err != nil {
			return err
		}
	}
	return nil
}

// recomputeFolderRollupsTx computes descendant_files and descendant_size bottom-up
// in O(N) time for all directory entries belonging to sourceID and writes only
// rows whose rollup values changed.
func recomputeFolderRollupsTx(tx *sql.Tx, sourceID string) error {
	rows, err := tx.Query("SELECT node_id, parent_id, directory, size, descendant_files, descendant_size FROM entries WHERE source_id=?", sourceID)
	if err != nil {
		return err
	}
	type nodeMeta struct {
		dir      bool
		size     int64
		oldFiles int64
		oldSize  int64
	}
	nodes := map[string]nodeMeta{}
	children := map[string][]string{}
	for rows.Next() {
		var id, parent string
		var m nodeMeta
		if err = rows.Scan(&id, &parent, &m.dir, &m.size, &m.oldFiles, &m.oldSize); err != nil {
			rows.Close()
			return err
		}
		nodes[id] = m
		children[parent] = append(children[parent], id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(nodes) == 0 {
		return nil
	}

	// Post-order DFS with cycle protection (0=unvisited, 1=visiting, 2=done).
	state := make(map[string]uint8, len(nodes))
	subFiles := make(map[string]int64, len(nodes))
	subSize := make(map[string]int64, len(nodes))

	var compute func(id string) (int64, int64)
	compute = func(id string) (int64, int64) {
		switch state[id] {
		case 2:
			return subFiles[id], subSize[id]
		case 1:
			return 0, 0
		}
		state[id] = 1
		var files, size int64
		for _, childID := range children[id] {
			cm := nodes[childID]
			if !cm.dir {
				files++
				size += cm.size
			} else {
				cf, cs := compute(childID)
				files += cf
				size += cs
			}
		}
		subFiles[id] = files
		subSize[id] = size
		state[id] = 2
		return files, size
	}

	for id, m := range nodes {
		if m.dir {
			compute(id)
		}
	}

	var stmt *sql.Stmt
	defer func() {
		if stmt != nil {
			_ = stmt.Close()
		}
	}()
	for id, m := range nodes {
		if !m.dir {
			continue
		}
		f, sz := subFiles[id], subSize[id]
		if f == m.oldFiles && sz == m.oldSize {
			continue
		}
		if stmt == nil {
			stmt, err = tx.Prepare("UPDATE entries SET descendant_files=?, descendant_size=? WHERE source_id=? AND node_id=?")
			if err != nil {
				return err
			}
		}
		if _, err = stmt.Exec(f, sz, sourceID, id); err != nil {
			return err
		}
	}
	return nil
}
