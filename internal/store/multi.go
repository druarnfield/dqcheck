package store

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

// multiStore writes to multiple stores. Errors are logged but don't block other stores.
type multiStore struct {
	stores []Store
}

func (m *multiStore) Save(r *Result) error {
	var firstErr error
	for _, s := range m.stores {
		if err := s.Save(r); err != nil {
			slog.Error("store save failed", "error", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (m *multiStore) DeleteBefore(t time.Time) (int64, error) {
	var total int64
	var firstErr error
	for _, s := range m.stores {
		n, err := s.DeleteBefore(t)
		if err != nil {
			slog.Error("store delete failed", "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		total += n
	}
	return total, firstErr
}

func (m *multiStore) Close() error {
	var firstErr error
	for _, s := range m.stores {
		if err := s.Close(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// NewMultiStore combines multiple stores into one. Save/DeleteBefore/Close
// are called on each store; errors are logged but don't block other stores.
func NewMultiStore(stores ...Store) Store {
	return &multiStore{stores: stores}
}

// New creates a Store based on the configured mode.
//   - "local":     SQLite only
//   - "sqlserver":  SQL Server only (sqlDB must be provided)
//   - "both":       writes to both
//
// sqlDB should be the *sql.DB pool for the results connection. The caller owns it.
func New(mode, localPath, schema string, sqlDB *sql.DB) (Store, error) {
	switch mode {
	case "local":
		return newLocalStore(localPath)

	case "sqlserver":
		if sqlDB == nil {
			return nil, fmt.Errorf("sql server connection required for mode %q", mode)
		}
		return newSQLServerStore(sqlDB, schema)

	case "both":
		if sqlDB == nil {
			return nil, fmt.Errorf("sql server connection required for mode %q", mode)
		}
		local, err := newLocalStore(localPath)
		if err != nil {
			return nil, err
		}
		remote, err := newSQLServerStore(sqlDB, schema)
		if err != nil {
			local.Close()
			return nil, err
		}
		return &multiStore{stores: []Store{local, remote}}, nil

	default:
		return nil, fmt.Errorf("unknown results mode: %q", mode)
	}
}
