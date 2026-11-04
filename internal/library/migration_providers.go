// SPDX-License-Identifier: AGPL-3.0-only
package library

import "database/sql"

func migrateProviders(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	additions := map[string][]struct{ name, definition string }{
		"sources":    {{"provider", "TEXT NOT NULL DEFAULT 'mega'"}, {"password", "TEXT NOT NULL DEFAULT ''"}},
		"entries":    {{"version", "TEXT NOT NULL DEFAULT ''"}, {"remote_data", "TEXT NOT NULL DEFAULT ''"}},
		"downloads":  {{"provider", "TEXT NOT NULL DEFAULT 'mega'"}, {"source_url", "TEXT NOT NULL DEFAULT ''"}, {"password", "TEXT NOT NULL DEFAULT ''"}, {"version", "TEXT NOT NULL DEFAULT ''"}, {"remote_data", "TEXT NOT NULL DEFAULT ''"}, {"verification", "TEXT NOT NULL DEFAULT ''"}},
		"watch_seen": {{"version", "TEXT NOT NULL DEFAULT ''"}},
	}
	for table, columns := range additions {
		rows, e := tx.Query("PRAGMA table_info(" + table + ")")
		if e != nil {
			return e
		}
		exists := map[string]bool{}
		for rows.Next() {
			var cid, notnull, pk int
			var name, kind string
			var def any
			if e = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); e != nil {
				rows.Close()
				return e
			}
			exists[name] = true
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		for _, column := range columns {
			if !exists[column.name] {
				if _, e = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column.name + " " + column.definition); e != nil {
					return e
				}
			}
		}
	}
	if version < 4 {
		_, err = tx.Exec(`UPDATE entries SET version=key WHERE source_id IN (SELECT id FROM sources WHERE provider='mega');
UPDATE watch_seen SET version=key;
UPDATE downloads SET version=key,source_url=coalesce((SELECT url FROM sources WHERE id=downloads.source_id),''),verification=CASE WHEN status='completed' THEN 'MEGA MAC' ELSE '' END WHERE provider='mega';`)
		if err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err = tx.Exec("PRAGMA user_version=4"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
