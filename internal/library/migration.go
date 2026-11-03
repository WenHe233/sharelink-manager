package library

import (
	"database/sql"
)

func migrateSourceErrors(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(sources)")
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notnull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !columns["error_key"] {
		if _, err = tx.Exec("ALTER TABLE sources ADD COLUMN error_key TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if !columns["ignored_error"] {
		if _, err = tx.Exec("ALTER TABLE sources ADD COLUMN ignored_error TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if !columns["issues"] {
		if _, err = tx.Exec("ALTER TABLE sources ADD COLUMN issues TEXT NOT NULL DEFAULT '[]'"); err != nil {
			return err
		}
	}
	// Keep errors from version 1.0 visible and dismissible before the next scan.
	if _, err = tx.Exec("UPDATE sources SET error_key='legacy:'||error WHERE error<>'' AND (error_key='' OR error_key=error);"); err != nil {
		return err
	}
	return tx.Commit()
}
