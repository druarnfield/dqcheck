package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/dru/dqcheck/internal/alert"
	"github.com/dru/dqcheck/internal/config"
	"github.com/dru/dqcheck/internal/store"
)

// Runner manages database connections and executes checks.
type Runner struct {
	cfg     *config.Config
	store   store.Store
	alerter *alert.Alerter
	secrets map[string]string
	pools   map[string]*sql.DB
	mu      sync.RWMutex
}

func New(cfg *config.Config, st store.Store, alerter *alert.Alerter, sec map[string]string) *Runner {
	return &Runner{
		cfg:     cfg,
		store:   st,
		alerter: alerter,
		secrets: sec,
		pools:   make(map[string]*sql.DB),
	}
}

// getPool returns a connection pool for the named connection, creating one if needed.
func (r *Runner) getPool(name string) (*sql.DB, error) {
	r.mu.RLock()
	if db, ok := r.pools[name]; ok {
		r.mu.RUnlock()
		return db, nil
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	// Double-check after acquiring write lock
	if db, ok := r.pools[name]; ok {
		return db, nil
	}

	connStr, err := r.cfg.ConnString(name, r.secrets)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlserver", connStr)
	if err != nil {
		return nil, fmt.Errorf("opening connection %q: %w", name, err)
	}

	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("pinging %q: %w", name, err)
	}

	r.pools[name] = db
	slog.Info("connected to database", "connection", name)
	return db, nil
}

// Run executes a single check and stores the result.
func (r *Runner) Run(check config.Check) {
	log := slog.With("check", check.Name, "type", check.Type, "connection", check.Connection)
	log.Info("running check")

	start := time.Now()
	result := &store.Result{
		CheckName: check.Name,
		RunAt:     start,
		Severity:  check.Severity,
	}

	db, err := r.getPool(check.Connection)
	if err != nil {
		result.Status = "error"
		result.Message = err.Error()
		result.DurationMs = time.Since(start).Milliseconds()
		r.saveAndAlert(log, check, result)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(check.Timeout)*time.Second)
	defer cancel()

	switch check.Type {
	case "rows":
		r.runRowsCheck(ctx, db, check, result)
	case "value":
		r.runValueCheck(ctx, db, check, result)
	}

	result.DurationMs = time.Since(start).Milliseconds()
	r.saveAndAlert(log, check, result)
}

func (r *Runner) runRowsCheck(ctx context.Context, db *sql.DB, check config.Check, result *store.Result) {
	rows, err := db.QueryContext(ctx, check.Query)
	if err != nil {
		result.Status = "error"
		result.Message = err.Error()
		return
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		result.Status = "error"
		result.Message = err.Error()
		return
	}

	var errorRows []map[string]any
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			result.Status = "error"
			result.Message = err.Error()
			return
		}

		row := make(map[string]any, len(cols))
		for i, col := range cols {
			val := values[i]
			// Convert byte slices to strings for JSON readability
			if b, ok := val.([]byte); ok {
				val = string(b)
			}
			row[col] = val
		}
		errorRows = append(errorRows, row)
	}

	if err := rows.Err(); err != nil {
		result.Status = "error"
		result.Message = err.Error()
		return
	}

	result.RowCount = len(errorRows)

	if len(errorRows) == 0 {
		result.Status = "pass"
		return
	}

	result.Status = "fail"
	if data, err := json.Marshal(errorRows); err == nil {
		result.ErrorRows = string(data)
	}
}

func (r *Runner) runValueCheck(ctx context.Context, db *sql.DB, check config.Check, result *store.Result) {
	var actual float64
	err := db.QueryRowContext(ctx, check.Query).Scan(&actual)
	if err != nil {
		result.Status = "error"
		result.Message = err.Error()
		return
	}

	result.Value = &actual
	expected := check.Expected
	result.Expected = &expected
	result.Operator = check.Operator

	passed := evaluate(actual, check.Operator, expected)
	if passed {
		result.Status = "pass"
	} else {
		result.Status = "fail"
		result.Message = fmt.Sprintf("got %v, expected %s %v", actual, check.Operator, expected)
	}
}

func evaluate(actual float64, op string, expected float64) bool {
	switch op {
	case "=":
		return actual == expected
	case "!=":
		return actual != expected
	case ">":
		return actual > expected
	case "<":
		return actual < expected
	case ">=":
		return actual >= expected
	case "<=":
		return actual <= expected
	default:
		return false
	}
}

func (r *Runner) saveAndAlert(log *slog.Logger, check config.Check, result *store.Result) {
	log = log.With("status", result.Status, "duration_ms", result.DurationMs)

	switch result.Status {
	case "pass":
		log.Info("check passed")
	case "fail":
		log.Warn("check FAILED",
			"severity", result.Severity,
			"row_count", result.RowCount,
			"message", result.Message,
		)
	case "error":
		log.Error("check error", "message", result.Message)
	}

	if err := r.store.Save(result); err != nil {
		log.Error("failed to save result", "error", err)
	}

	// Fire alert for non-pass results
	if r.alerter != nil && result.Status != "pass" {
		r.alerter.Alert(check, result)
	}
}

// Close shuts down all connection pools.
func (r *Runner) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, db := range r.pools {
		slog.Info("closing connection", "connection", name)
		db.Close()
	}
}
