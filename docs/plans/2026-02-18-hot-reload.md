# Hot Reload Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add hot reload to dqcheck so changes to check TOML files are detected and applied without restarting the daemon.

**Architecture:** New `internal/watcher` package detects file changes via fsnotify (default) or polling (fallback). `main.go` listens on the watcher channel + SIGHUP, reloads checks via exported `config.LoadChecks()`, drains the old cron, and starts a new one. Invalid reloads are rejected.

**Tech Stack:** Go 1.23, `github.com/fsnotify/fsnotify`, `github.com/robfig/cron/v3`

**Design Doc:** `docs/plans/2026-02-18-hot-reload-design.md`

---

### Task 1: Export LoadChecks in config package

**Files:**
- Modify: `internal/config/config.go:232` (rename `loadChecks` to `LoadChecks`)
- Create: `internal/config/config_test.go`

**Step 1: Write tests for LoadChecks**

Create `internal/config/config_test.go`:

```go
package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadChecks_ValidFiles(t *testing.T) {
	dir := t.TempDir()

	content := `
[[check]]
name = "test_check"
description = "A test check"
type = "rows"
schedule = "0 * * * *"
connection = "primary"
severity = "high"
query = "SELECT 1"
`
	if err := os.WriteFile(filepath.Join(dir, "checks.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	checks, err := LoadChecks(dir, "primary")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(checks) != 1 {
		t.Fatalf("expected 1 check, got %d", len(checks))
	}
	if checks[0].Name != "test_check" {
		t.Errorf("expected name 'test_check', got %q", checks[0].Name)
	}
	if checks[0].Timeout != 30 {
		t.Errorf("expected default timeout 30, got %d", checks[0].Timeout)
	}
}

func TestLoadChecks_DefaultConnection(t *testing.T) {
	dir := t.TempDir()

	content := `
[[check]]
name = "no_conn"
description = "Uses default connection"
type = "rows"
schedule = "0 * * * *"
severity = "medium"
query = "SELECT 1"
`
	if err := os.WriteFile(filepath.Join(dir, "checks.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	checks, err := LoadChecks(dir, "mydefault")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if checks[0].Connection != "mydefault" {
		t.Errorf("expected connection 'mydefault', got %q", checks[0].Connection)
	}
}

func TestLoadChecks_InvalidTOML(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "bad.toml"), []byte("not valid [[[toml"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadChecks(dir, "primary")
	if err == nil {
		t.Fatal("expected error for invalid TOML, got nil")
	}
}

func TestLoadChecks_InvalidCheck(t *testing.T) {
	dir := t.TempDir()

	content := `
[[check]]
name = "missing_query"
description = "No query field"
type = "rows"
schedule = "0 * * * *"
severity = "medium"
`
	if err := os.WriteFile(filepath.Join(dir, "bad.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadChecks(dir, "primary")
	if err == nil {
		t.Fatal("expected error for missing query, got nil")
	}
}

func TestLoadChecks_EmptyDir(t *testing.T) {
	dir := t.TempDir()

	checks, err := LoadChecks(dir, "primary")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(checks) != 0 {
		t.Fatalf("expected 0 checks, got %d", len(checks))
	}
}

func TestLoadChecks_IgnoresNonToml(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a check"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("nope"), 0644); err != nil {
		t.Fatal(err)
	}

	checks, err := LoadChecks(dir, "primary")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(checks) != 0 {
		t.Fatalf("expected 0 checks, got %d", len(checks))
	}
}
```

**Step 2: Run test to verify it fails**

Run: `go test ./internal/config/ -v -run TestLoadChecks`
Expected: FAIL — `LoadChecks` is not exported (undefined)

**Step 3: Export loadChecks**

In `internal/config/config.go`, rename `loadChecks` to `LoadChecks`:
- Line 232: `func loadChecks(` → `func LoadChecks(`
- Line 103: update caller in `Load()`: `loadChecks(` → `LoadChecks(`

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/config/ -v -run TestLoadChecks`
Expected: All 6 tests PASS

**Step 5: Verify build**

Run: `go build ./...`
Expected: No errors

**Step 6: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "export LoadChecks and add config tests"
```

---

### Task 2: Add fsnotify dependency

**Files:**
- Modify: `go.mod`

**Step 1: Add dependency**

Run: `go get github.com/fsnotify/fsnotify`

**Step 2: Verify**

Run: `go build ./...`
Expected: No errors

**Step 3: Commit**

```bash
git add go.mod go.sum
git commit -m "add fsnotify dependency"
```

---

### Task 3: Create watcher package — polling mode

Build polling first since it's simpler and doesn't depend on fsnotify.

**Files:**
- Create: `internal/watcher/watcher.go`
- Create: `internal/watcher/watcher_test.go`

**Step 1: Write failing test for poll watcher detecting a new file**

Create `internal/watcher/watcher_test.go`:

```go
package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPollWatcher_DetectsNewFile(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("poll"), WithPollInterval(100*time.Millisecond), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Write a new toml file
	if err := os.WriteFile(filepath.Join(dir, "test.toml"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}
}

func TestPollWatcher_DetectsModifiedFile(t *testing.T) {
	dir := t.TempDir()

	// Pre-create file before watcher starts
	path := filepath.Join(dir, "test.toml")
	if err := os.WriteFile(path, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}

	w := New(dir, WithMode("poll"), WithPollInterval(100*time.Millisecond), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Wait for initial snapshot to be taken
	time.Sleep(200 * time.Millisecond)

	// Modify the file
	if err := os.WriteFile(path, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}
}

func TestPollWatcher_DetectsRemovedFile(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "test.toml")
	if err := os.WriteFile(path, []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	w := New(dir, WithMode("poll"), WithPollInterval(100*time.Millisecond), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Wait for initial snapshot
	time.Sleep(200 * time.Millisecond)

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}
}

func TestPollWatcher_IgnoresNonToml(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("poll"), WithPollInterval(100*time.Millisecond), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Write a non-toml file
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		t.Fatal("should not have received change signal for non-toml file")
	case <-time.After(500 * time.Millisecond):
		// success — no signal
	}
}

func TestWatcher_CloseStopsWatching(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("poll"), WithPollInterval(100*time.Millisecond), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}

	w.Close()

	// Channel should be closed, reading should return immediately
	select {
	case _, ok := <-w.Changes():
		if ok {
			t.Fatal("expected channel to be closed")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out — channel was not closed")
	}
}
```

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/watcher/ -v -run TestPoll`
Expected: FAIL — package doesn't exist

**Step 3: Implement watcher with polling mode**

Create `internal/watcher/watcher.go`:

```go
package watcher

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Option configures the Watcher.
type Option func(*Watcher)

// WithMode sets the watch mode: "fsnotify" (default) or "poll".
func WithMode(mode string) Option {
	return func(w *Watcher) { w.mode = mode }
}

// WithPollInterval sets the polling interval (only used in poll mode).
func WithPollInterval(d time.Duration) Option {
	return func(w *Watcher) { w.pollInterval = d }
}

// WithDebounce sets the debounce window for coalescing rapid changes.
func WithDebounce(d time.Duration) Option {
	return func(w *Watcher) { w.debounce = d }
}

// Watcher monitors a directory for changes to .toml files.
type Watcher struct {
	dir          string
	mode         string
	pollInterval time.Duration
	debounce     time.Duration
	changes      chan struct{}
	done         chan struct{}
	closeOnce    sync.Once
}

// New creates a Watcher for the given directory.
func New(dir string, opts ...Option) *Watcher {
	w := &Watcher{
		dir:          dir,
		mode:         "fsnotify",
		pollInterval: 30 * time.Second,
		debounce:     500 * time.Millisecond,
		changes:      make(chan struct{}, 1),
		done:         make(chan struct{}),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Changes returns a read-only channel that signals when a reload is needed.
func (w *Watcher) Changes() <-chan struct{} {
	return w.changes
}

// Start begins watching the directory. Blocks until ctx is cancelled or Close is called.
func (w *Watcher) Start(ctx context.Context) error {
	switch w.mode {
	case "poll":
		go w.pollLoop(ctx)
		return nil
	default:
		return w.startFsnotify(ctx)
	}
}

// Close stops the watcher and closes the changes channel.
func (w *Watcher) Close() {
	w.closeOnce.Do(func() {
		close(w.done)
		close(w.changes)
	})
}

// notify sends a non-blocking signal on the changes channel.
func (w *Watcher) notify() {
	select {
	case w.changes <- struct{}{}:
	default:
		// already a pending signal
	}
}

// snapshotDir returns a map of toml filename -> mod time.
func snapshotDir(dir string) map[string]time.Time {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	snap := make(map[string]time.Time, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		snap[e.Name()] = info.ModTime()
	}
	return snap
}

// snapshotsEqual compares two directory snapshots.
func snapshotsEqual(a, b map[string]time.Time) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || !bv.Equal(v) {
			return false
		}
	}
	return true
}

func (w *Watcher) pollLoop(ctx context.Context) {
	prev := snapshotDir(w.dir)
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.done:
			return
		case <-ticker.C:
			curr := snapshotDir(w.dir)
			if !snapshotsEqual(prev, curr) {
				slog.Info("poll watcher detected changes", "dir", w.dir)
				w.notify()
				prev = curr
			}
		}
	}
}

// startFsnotify is a placeholder — implemented in Task 4.
func (w *Watcher) startFsnotify(ctx context.Context) error {
	slog.Warn("fsnotify not yet implemented, falling back to poll")
	go w.pollLoop(ctx)
	return nil
}
```

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/watcher/ -v -count=1`
Expected: All 5 tests PASS

**Step 5: Commit**

```bash
git add internal/watcher/watcher.go internal/watcher/watcher_test.go
git commit -m "add watcher package with polling mode"
```

---

### Task 4: Add fsnotify mode to watcher

**Files:**
- Modify: `internal/watcher/watcher.go` (replace `startFsnotify` placeholder)
- Modify: `internal/watcher/watcher_test.go` (add fsnotify tests)

**Step 1: Write failing tests for fsnotify mode**

Add to `internal/watcher/watcher_test.go`:

```go
func TestFsnotifyWatcher_DetectsNewFile(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("fsnotify"), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Small delay to let fsnotify register
	time.Sleep(50 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(dir, "new.toml"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}
}

func TestFsnotifyWatcher_DetectsModifiedFile(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "test.toml")
	if err := os.WriteFile(path, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}

	w := New(dir, WithMode("fsnotify"), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	time.Sleep(50 * time.Millisecond)

	if err := os.WriteFile(path, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}
}

func TestFsnotifyWatcher_IgnoresNonToml(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("fsnotify"), WithDebounce(50*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	time.Sleep(50 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-w.Changes():
		t.Fatal("should not have received change signal for non-toml file")
	case <-time.After(500 * time.Millisecond):
		// success
	}
}

func TestFsnotifyWatcher_Debounces(t *testing.T) {
	dir := t.TempDir()

	w := New(dir, WithMode("fsnotify"), WithDebounce(200*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	time.Sleep(50 * time.Millisecond)

	// Write 5 files rapidly
	for i := range 5 {
		name := filepath.Join(dir, fmt.Sprintf("check%d.toml", i))
		if err := os.WriteFile(name, []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Should get exactly one signal
	select {
	case <-w.Changes():
		// got first signal
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change signal")
	}

	// Should NOT get a second signal
	select {
	case <-w.Changes():
		t.Fatal("expected only one debounced signal, got a second")
	case <-time.After(500 * time.Millisecond):
		// success
	}
}
```

Note: add `"fmt"` to the import block for the `Sprintf` call.

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/watcher/ -v -run TestFsnotify`
Expected: Tests pass but using poll fallback (the placeholder logs a warning). We need real fsnotify.

**Step 3: Implement fsnotify mode**

Replace the `startFsnotify` method in `internal/watcher/watcher.go`:

```go
import (
	// add to existing imports:
	"github.com/fsnotify/fsnotify"
)

func (w *Watcher) startFsnotify(ctx context.Context) error {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("creating fsnotify watcher: %w", err)
	}

	if err := fsw.Add(w.dir); err != nil {
		fsw.Close()
		return fmt.Errorf("watching directory %s: %w", w.dir, err)
	}

	go w.fsnotifyLoop(ctx, fsw)
	return nil
}

func (w *Watcher) fsnotifyLoop(ctx context.Context, fsw *fsnotify.Watcher) {
	defer fsw.Close()

	var debounceTimer *time.Timer
	var timerC <-chan time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.done:
			return
		case event, ok := <-fsw.Events:
			if !ok {
				return
			}
			if !strings.HasSuffix(filepath.Base(event.Name), ".toml") {
				continue
			}
			// Reset debounce timer
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			debounceTimer = time.NewTimer(w.debounce)
			timerC = debounceTimer.C
		case err, ok := <-fsw.Errors:
			if !ok {
				return
			}
			slog.Error("fsnotify error", "error", err)
		case <-timerC:
			slog.Info("fsnotify watcher detected changes", "dir", w.dir)
			w.notify()
			timerC = nil
		}
	}
}
```

Also add `"fmt"` to the import block.

**Step 4: Run all watcher tests**

Run: `go test ./internal/watcher/ -v -count=1`
Expected: All 9 tests PASS

**Step 5: Commit**

```bash
git add internal/watcher/watcher.go internal/watcher/watcher_test.go
git commit -m "add fsnotify mode to watcher with debouncing"
```

---

### Task 5: Add check diff utility for reload logging

**Files:**
- Create: `internal/config/diff.go`
- Create: `internal/config/diff_test.go`

**Step 1: Write failing test**

Create `internal/config/diff_test.go`:

```go
package config

import (
	"testing"
)

func TestDiffChecks_NoChanges(t *testing.T) {
	old := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}
	new := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}

	added, removed, modified := DiffChecks(old, new)
	if len(added) != 0 || len(removed) != 0 || len(modified) != 0 {
		t.Errorf("expected no changes, got added=%v removed=%v modified=%v", added, removed, modified)
	}
}

func TestDiffChecks_Added(t *testing.T) {
	old := []Check{{Name: "a"}}
	new := []Check{{Name: "a"}, {Name: "b"}}

	added, removed, _ := DiffChecks(old, new)
	if len(added) != 1 || added[0] != "b" {
		t.Errorf("expected added=[b], got %v", added)
	}
	if len(removed) != 0 {
		t.Errorf("expected no removed, got %v", removed)
	}
}

func TestDiffChecks_Removed(t *testing.T) {
	old := []Check{{Name: "a"}, {Name: "b"}}
	new := []Check{{Name: "a"}}

	_, removed, _ := DiffChecks(old, new)
	if len(removed) != 1 || removed[0] != "b" {
		t.Errorf("expected removed=[b], got %v", removed)
	}
}

func TestDiffChecks_Modified(t *testing.T) {
	old := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}
	new := []Check{{Name: "a", Schedule: "0 6 * * *", Query: "SELECT 1"}}

	_, _, modified := DiffChecks(old, new)
	if len(modified) != 1 || modified[0] != "a" {
		t.Errorf("expected modified=[a], got %v", modified)
	}
}
```

**Step 2: Run test to verify it fails**

Run: `go test ./internal/config/ -v -run TestDiffChecks`
Expected: FAIL — `DiffChecks` undefined

**Step 3: Implement DiffChecks**

Create `internal/config/diff.go`:

```go
package config

// DiffChecks compares old and new check slices and returns the names of
// added, removed, and modified checks.
func DiffChecks(old, new []Check) (added, removed, modified []string) {
	oldMap := make(map[string]Check, len(old))
	for _, c := range old {
		oldMap[c.Name] = c
	}

	newMap := make(map[string]Check, len(new))
	for _, c := range new {
		newMap[c.Name] = c
	}

	for name, nc := range newMap {
		oc, exists := oldMap[name]
		if !exists {
			added = append(added, name)
			continue
		}
		if checkChanged(oc, nc) {
			modified = append(modified, name)
		}
	}

	for name := range oldMap {
		if _, exists := newMap[name]; !exists {
			removed = append(removed, name)
		}
	}

	return added, removed, modified
}

func checkChanged(a, b Check) bool {
	return a.Schedule != b.Schedule ||
		a.Query != b.Query ||
		a.Type != b.Type ||
		a.Connection != b.Connection ||
		a.Severity != b.Severity ||
		a.Operator != b.Operator ||
		a.Expected != b.Expected ||
		a.Timeout != b.Timeout ||
		a.Distribution != b.Distribution ||
		a.Description != b.Description
}
```

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/config/ -v -run TestDiffChecks`
Expected: All 4 tests PASS

**Step 5: Commit**

```bash
git add internal/config/diff.go internal/config/diff_test.go
git commit -m "add DiffChecks utility for reload logging"
```

---

### Task 6: Update main.go with reload loop

This is the integration task that wires everything together.

**Files:**
- Modify: `main.go`

**Step 1: Update cmdRun to support hot reload**

Replace the daemon section of `cmdRun` in `main.go` (from line 147 `c := cron.New()` through the end of the function). The full updated `cmdRun` function:

```go
func cmdRun(once bool) {
	configPath := flag.String("config", "config.toml", "path to config file")
	testsDir := flag.String("tests", "tests", "path to test definitions directory")
	watchPoll := flag.Bool("watch-poll", false, "use polling instead of fsnotify for file watching")
	pollInterval := flag.Duration("poll-interval", 30*time.Second, "polling interval for file watching (only with -watch-poll)")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg, err := config.Load(*configPath, *testsDir)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	slog.Info("loaded configuration",
		"connections", len(cfg.Connections),
		"checks", len(cfg.Checks),
		"results_mode", cfg.Results.Mode,
	)

	var resultsDB *sql.DB
	if cfg.Results.Mode != "local" {
		connStr, err := cfg.ConnString(cfg.Results.Connection)
		if err != nil {
			slog.Error("failed to build results connection string", "error", err)
			os.Exit(1)
		}
		resultsDB, err = sql.Open("sqlserver", connStr)
		if err != nil {
			slog.Error("failed to open results db", "error", err)
			os.Exit(1)
		}
		defer resultsDB.Close()

		if err := resultsDB.Ping(); err != nil {
			slog.Error("failed to ping results db", "error", err)
			os.Exit(1)
		}
	}

	st, err := store.New(cfg.Results.Mode, cfg.Results.LocalPath, cfg.Results.Schema, resultsDB)
	if err != nil {
		slog.Error("failed to open results store", "error", err)
		os.Exit(1)
	}
	defer st.Close()

	alerter := alert.New(cfg)
	r := runner.New(cfg, st, alerter)
	defer r.Close()

	if once {
		slog.Info("running all checks once")
		for _, check := range cfg.Checks {
			r.Run(check)
		}
		return
	}

	// Start the cron scheduler
	c := startCron(cfg.Checks, r)

	// Start file watcher
	var watchOpts []watcher.Option
	if *watchPoll {
		watchOpts = append(watchOpts, watcher.WithMode("poll"))
	}
	watchOpts = append(watchOpts, watcher.WithPollInterval(*pollInterval))

	w := watcher.New(*testsDir, watchOpts...)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		slog.Error("failed to start file watcher", "error", err)
		os.Exit(1)
	}
	defer w.Close()

	slog.Info("file watcher started", "dir", *testsDir, "mode", watchMode(*watchPoll))

	// Signal channels
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	for {
		select {
		case <-w.Changes():
			c = reload(c, r, cfg, *testsDir)
		case s := <-sig:
			if s == syscall.SIGHUP {
				slog.Info("received SIGHUP, reloading checks")
				c = reload(c, r, cfg, *testsDir)
				continue
			}
			slog.Info("shutting down...")
			cancel()
			drainCtx := c.Stop()
			<-drainCtx.Done()
			slog.Info("all running checks completed, goodbye")
			return
		}
	}
}

func watchMode(poll bool) string {
	if poll {
		return "poll"
	}
	return "fsnotify"
}

func startCron(checks []config.Check, r *runner.Runner) *cron.Cron {
	c := cron.New()
	for _, check := range checks {
		check := check
		entryID, err := c.AddFunc(check.Schedule, func() {
			r.Run(check)
		})
		if err != nil {
			slog.Error("failed to schedule check",
				"check", check.Name,
				"schedule", check.Schedule,
				"error", err,
			)
			continue
		}
		slog.Info("scheduled check",
			"check", check.Name,
			"schedule", check.Schedule,
			"entry_id", entryID,
		)
	}
	c.Start()
	printNextRuns(c)
	return c
}

func reload(c *cron.Cron, r *runner.Runner, cfg *config.Config, testsDir string) *cron.Cron {
	newChecks, err := config.LoadChecks(testsDir, cfg.DefaultConnection)
	if err != nil {
		slog.Error("reload failed, keeping current schedule", "error", err)
		return c
	}

	added, removed, modified := config.DiffChecks(cfg.Checks, newChecks)
	if len(added) == 0 && len(removed) == 0 && len(modified) == 0 {
		slog.Info("reload: no changes detected")
		return c
	}

	slog.Info("reloading checks",
		"added", len(added),
		"removed", len(removed),
		"modified", len(modified),
	)
	for _, name := range added {
		slog.Info("  + added", "check", name)
	}
	for _, name := range removed {
		slog.Info("  - removed", "check", name)
	}
	for _, name := range modified {
		slog.Info("  ~ modified", "check", name)
	}

	// Drain the old cron
	drainCtx := c.Stop()
	<-drainCtx.Done()

	// Update config and start new cron
	cfg.Checks = newChecks

	if len(newChecks) == 0 {
		slog.Warn("reload: no checks defined, scheduler idle")
	}

	return startCron(newChecks, r)
}
```

**Step 2: Update imports in main.go**

The import block should be:

```go
import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	_ "github.com/microsoft/go-mssqldb"
	"github.com/robfig/cron/v3"

	"github.com/dru/dqcheck/internal/alert"
	"github.com/dru/dqcheck/internal/config"
	"github.com/dru/dqcheck/internal/runner"
	"github.com/dru/dqcheck/internal/store"
	"github.com/dru/dqcheck/internal/watcher"
	"github.com/dru/dqcheck/internal/wizard"
)
```

**Step 3: Verify build**

Run: `go build ./...`
Expected: No errors

**Step 4: Commit**

```bash
git add main.go
git commit -m "add hot reload with file watching and SIGHUP support"
```

---

### Task 7: Manual integration test

**Step 1: Create a test config and tests directory**

Create a temporary setup to test end-to-end. Since dqcheck requires a SQL Server connection, test the reload mechanism by:

1. Start dqcheck with a valid config and one simple check
2. In another terminal, add a new check TOML file to the tests directory
3. Observe the log output for the reload message
4. Modify the existing check file
5. Observe the reload message with "modified" count
6. Remove a check file
7. Observe the reload message with "removed" count
8. Save an invalid TOML file
9. Observe the "reload failed" message and confirm old checks still run
10. Send SIGHUP: `kill -HUP <pid>`
11. Observe manual reload trigger

**Step 2: Test polling fallback**

Run dqcheck with `-watch-poll -poll-interval 5s` and repeat the above steps. Verify changes are picked up within the polling interval.

**Step 3: Commit any fixes**

If any issues are found, fix and commit individually.

---

### Task 8: Update README

**Files:**
- Modify: `README.md`

**Step 1: Add hot reload section to README**

Add a "Hot Reload" section after the "Quick Start" section:

```markdown
## Hot Reload

The daemon automatically watches the tests directory for changes. When check files are added, modified, or removed, dqcheck reloads them without restarting.

- **fsnotify** (default) — reacts instantly using OS file notifications
- **Polling fallback** — for environments where fsnotify doesn't work (e.g. Docker volume mounts)

```bash
# Use polling mode with custom interval
./dqcheck -config config.toml -tests tests -watch-poll -poll-interval 15s
```

You can also trigger a manual reload by sending SIGHUP:

```bash
kill -HUP $(pidof dqcheck)
```

Invalid check files are rejected — the previous schedule keeps running and an error is logged.
```

**Step 2: Update CLI flags table**

Add the new flags to the Quick Start or a Flags section:

```markdown
| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `config.toml` | Path to config file |
| `-tests` | `tests` | Path to test definitions directory |
| `-watch-poll` | `false` | Use polling instead of fsnotify |
| `-poll-interval` | `30s` | Polling interval (only with `-watch-poll`) |
```

**Step 3: Commit**

```bash
git add README.md
git commit -m "document hot reload in README"
```
