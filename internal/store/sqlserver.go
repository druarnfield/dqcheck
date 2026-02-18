package store

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

type sqlServerStore struct {
	db     *sql.DB
	schema string
}

func newSQLServerStore(db *sql.DB, schema string) (*sqlServerStore, error) {
	s := &sqlServerStore{db: db, schema: schema}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *sqlServerStore) migrate() error {
	// Create schema if it doesn't exist
	schemaSQL := fmt.Sprintf(`
		IF NOT EXISTS (SELECT 1 FROM sys.schemas WHERE name = '%s')
		BEGIN
			EXEC('CREATE SCHEMA [%s]')
		END`, s.schema, s.schema)

	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("creating schema [%s]: %w", s.schema, err)
	}

	// Create results table if it doesn't exist
	tableSQL := fmt.Sprintf(`
		IF OBJECT_ID('[%[1]s].[check_results]', 'U') IS NULL
		BEGIN
			CREATE TABLE [%[1]s].[check_results] (
				id          BIGINT IDENTITY(1,1) PRIMARY KEY,
				check_name  NVARCHAR(255) NOT NULL,
				run_at      DATETIME2 NOT NULL DEFAULT SYSUTCDATETIME(),
				duration_ms BIGINT NOT NULL DEFAULT 0,
				status      NVARCHAR(10) NOT NULL,
				severity    NVARCHAR(20) NOT NULL DEFAULT 'medium',
				row_count   INT NOT NULL DEFAULT 0,
				error_rows  NVARCHAR(MAX),
				value       FLOAT,
				expected    FLOAT,
				operator    NVARCHAR(5),
				message     NVARCHAR(MAX)
			);

			CREATE NONCLUSTERED INDEX IX_check_results_name_run
				ON [%[1]s].[check_results] (check_name, run_at DESC);

			CREATE NONCLUSTERED INDEX IX_check_results_status
				ON [%[1]s].[check_results] (status, run_at DESC);
		END`, s.schema)

	if _, err := s.db.Exec(tableSQL); err != nil {
		return fmt.Errorf("creating table [%s].[check_results]: %w", s.schema, err)
	}

	slog.Info("sql server results store ready", "schema", s.schema)
	return nil
}

func (s *sqlServerStore) Save(r *Result) error {
	query := fmt.Sprintf(`
		INSERT INTO [%s].[check_results]
			(check_name, run_at, duration_ms, status, severity, row_count, error_rows, value, expected, operator, message)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10, @p11)`,
		s.schema)

	_, err := s.db.Exec(query,
		r.CheckName, r.RunAt, r.DurationMs, r.Status, r.Severity,
		r.RowCount, nullString(r.ErrorRows), r.Value, r.Expected,
		nullString(r.Operator), nullString(r.Message),
	)
	return err
}

func (s *sqlServerStore) DeleteBefore(t time.Time) (int64, error) {
	query := fmt.Sprintf(`DELETE FROM [%s].[check_results] WHERE run_at < @p1`, s.schema)
	res, err := s.db.Exec(query, t)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *sqlServerStore) Close() error {
	// Don't close the db — it's owned by the runner's connection pool
	return nil
}

// nullString returns nil for empty strings so SQL Server stores NULL instead of ''.
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
