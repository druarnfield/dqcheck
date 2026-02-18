package store

import "time"

// Result represents the outcome of a single check execution.
type Result struct {
	ID         int64
	CheckName  string
	RunAt      time.Time
	DurationMs int64
	Status     string   // "pass", "fail", "error"
	Severity   string
	RowCount   int
	ErrorRows  string   // JSON array of error rows (for row checks)
	Value      *float64 // actual value (for value checks)
	Expected   *float64 // expected value (for value checks)
	Operator   string   // operator (for value checks)
	Message    string   // error message if status is "error"
}

// Store persists check results. Implementations must be safe for concurrent use.
type Store interface {
	Save(r *Result) error
	DeleteBefore(t time.Time) (int64, error)
	Close() error
}
