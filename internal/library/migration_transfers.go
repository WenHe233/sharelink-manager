package library

import "database/sql"

func migrateTransfers(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("PRAGMA table_info(downloads)")
	if err != nil {
		return err
	}
	exists := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var def any
		if err = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		exists[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"retry_count", "INTEGER NOT NULL DEFAULT 0"}, {"next_retry_at", "INTEGER NOT NULL DEFAULT 0"},
		{"retry_not_before", "INTEGER NOT NULL DEFAULT 0"}, {"error_kind", "TEXT NOT NULL DEFAULT ''"}, {"pause_reason", "TEXT NOT NULL DEFAULT ''"},
	} {
		if !exists[column.name] {
			if _, err = tx.Exec("ALTER TABLE downloads ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("CREATE INDEX IF NOT EXISTS downloads_retry ON downloads(status,next_retry_at)"); err != nil {
		return err
	}
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 6 {
		if _, err = tx.Exec("PRAGMA user_version=6"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
