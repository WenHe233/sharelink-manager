package library

import "database/sql"

func migrateDownloadRules(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for table, columns := range map[string][]struct{ name, definition string }{
		"watches":   {{"name", "TEXT NOT NULL DEFAULT ''"}, {"pattern", "TEXT NOT NULL DEFAULT ''"}, {"use_regex", "INTEGER NOT NULL DEFAULT 0"}, {"match_target", "TEXT NOT NULL DEFAULT 'name'"}, {"path_template", "TEXT NOT NULL DEFAULT ''"}},
		"downloads": {{"target_path", "TEXT NOT NULL DEFAULT ''"}},
	} {
		rows, err := tx.Query("PRAGMA table_info(" + table + ")")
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
		for _, column := range columns {
			if !exists[column.name] {
				if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return err
				}
			}
		}
	}
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 5 {
		if _, err = tx.Exec("PRAGMA user_version=5"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
