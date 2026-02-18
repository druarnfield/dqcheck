# Hot Reload Design

## Summary

Add automatic hot reload to dqcheck so that changes to check definition files (tests/*.toml) are detected and applied without restarting the daemon.

## Requirements

- Detect when check files are added, modified, or removed in the tests directory
- Reload checks without restarting the daemon
- Support fsnotify (default) and polling (fallback for Docker volume mounts)
- SIGHUP as a manual reload trigger
- Reject invalid reloads and keep running the previous good config
- Drain in-flight checks before applying a new schedule

## Architecture

Three components:

1. **`internal/watcher.Watcher`** - Detects file changes in the tests directory
2. **Reload orchestration in `main.go`** - Consumes change signals and swaps cron schedules
3. **Exported `config.LoadChecks()`** - Enables reloading checks without reloading full config

The runner, store, and alert layers are unchanged.

## Watcher Package

**File:** `internal/watcher/watcher.go`

**Struct fields:**
- `dir` - tests directory path
- `mode` - "fsnotify" or "poll"
- `pollInterval` - default 30s
- `debounce` - 500ms
- `changes` - channel signaling reload needed
- `done` - shutdown channel

**Public API:**
- `New(dir string, opts ...Option) *Watcher` - functional options pattern
- `Changes() <-chan struct{}` - read-only channel for consumers
- `Start(ctx context.Context) error` - begins watching
- `Close()` - stops watching

**fsnotify mode:** Watches directory for Create/Write/Remove/Rename on *.toml files. Debounces with a 500ms reset timer so rapid edits produce one reload signal.

**Poll mode:** Every 30s, reads directory, compares filename-to-modtime map against previous snapshot. Fires one signal if anything changed.

## Reload Flow

```
1. Start watcher
2. Start initial cron
3. Select loop:
   - watcher.Changes() -> trigger reload
   - SIGHUP -> trigger reload
   - SIGINT/SIGTERM -> graceful shutdown

Reload:
   a. newChecks, err := config.LoadChecks(testsDir, cfg.DefaultConnection)
   b. If err: log "reload failed: {err}, keeping current schedule", continue
   c. Log summary: "{added} added, {removed} removed, {modified} modified"
   d. Stop old cron, wait for drain
   e. Create new cron, register newChecks
   f. Start new cron
   g. Update cfg.Checks reference
```

**Diff logic:** Compare by check name for logging. Cron is always fully rebuilt from the fresh load.

## CLI Flags

- `-watch-poll` - use polling instead of fsnotify
- `-poll-interval duration` - polling interval (default 30s, only with -watch-poll)

## Error Handling

- **Invalid TOML:** Reload rejected, previous checks keep running, error logged with details
- **Empty tests directory:** Valid state, zero checks scheduled, logged as warning
- **Rapid edits:** Debounce collapses into one reload
- **Editor temp files:** Only *.toml files trigger reloads
- **Watcher failure:** Log error, continue with current schedule
- **In-flight checks during reload:** Drain completes before new cron starts

## Files Changed

- `internal/watcher/watcher.go` - New file
- `internal/config/config.go` - Export `LoadChecks`
- `main.go` - Reload loop, new CLI flags, SIGHUP handler
- `go.mod` - Add `github.com/fsnotify/fsnotify` dependency
