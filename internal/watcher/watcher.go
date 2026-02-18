package watcher

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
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

// Start begins watching the directory.
func (w *Watcher) Start(ctx context.Context) error {
	// Take initial snapshot synchronously so the baseline is captured
	// before Start returns. This avoids a race where files created
	// between Start returning and the goroutine's first snapshot
	// would be missed.
	initial, err := snapshotDir(w.dir)
	if err != nil {
		return err
	}

	switch w.mode {
	case "poll":
		go w.pollLoop(ctx, initial)
		return nil
	default:
		return w.startFsnotify(ctx, initial)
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
	case <-w.done:
		return
	default:
	}
	select {
	case w.changes <- struct{}{}:
	default:
		// already a pending signal
	}
}

// snapshotDir returns a map of toml filename -> mod time.
func snapshotDir(dir string) (map[string]time.Time, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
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
	return snap, nil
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

func (w *Watcher) pollLoop(ctx context.Context, prev map[string]time.Time) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.done:
			return
		case <-ticker.C:
			curr, err := snapshotDir(w.dir)
			if err != nil {
				slog.Warn("failed to read directory, skipping tick", "dir", w.dir, "error", err)
				continue
			}
			if !snapshotsEqual(prev, curr) {
				slog.Info("poll watcher detected changes", "dir", w.dir)
				w.notify()
				prev = curr
			}
		}
	}
}

func (w *Watcher) startFsnotify(ctx context.Context, initial map[string]time.Time) error {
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
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(w.debounce)
				timerC = debounceTimer.C
			} else {
				if !debounceTimer.Stop() {
					select {
					case <-debounceTimer.C:
					default:
					}
				}
				debounceTimer.Reset(w.debounce)
			}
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
