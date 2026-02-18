package store

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type localStore struct {
	db *sql.DB
}

func newLocalStore(path string) (*localStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite db: %w", err)
	}

	if err := migrateLocal(db); err != nil {
		db.Close()
		return nil, err
	}

	return &localStore{db: db}, nil
}

func migrateLocal(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS check_results (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			check_name  TEXT NOT NULL,
			run_at      DATETIME NOT NULL DEFAULT (datetime('now')),
			duration_ms INTEGER NOT NULL DEFAULT 0,
			status      TEXT NOT NULL,
			severity    TEXT NOT NULL DEFAULT 'medium',
			row_count   INTEGER NOT NULL DEFAULT 0,
			error_rows  TEXT,
			value       REAL,
			expected    REAL,
			operator    TEXT,
			message     TEXT
		);

		CREATE INDEX IF NOT EXISTS idx_check_results_name_run
			ON check_results(check_name, run_at DESC);

		CREATE INDEX IF NOT EXISTS idx_check_results_status
			ON check_results(status, run_at DESC);
	`)
	if err != nil {
		return fmt.Errorf("running sqlite migrations: %w", err)
	}
	return nil
}

func (s *localStore) Save(r *Result) error {
	_, err := s.db.Exec(`
		INSERT INTO check_results 
			(check_name, run_at, duration_ms, status, severity, row_count, error_rows, value, expected, operator, message)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.CheckName, r.RunAt, r.DurationMs, r.Status, r.Severity,
		r.RowCount, r.ErrorRows, r.Value, r.Expected, r.Operator, r.Message,
	)
	return err
}

func (s *localStore) DeleteBefore(t time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM check_results WHERE run_at < ?`, t)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *localStore) Close() error {
	return s.db.Close()
}
