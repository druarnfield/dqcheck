package watcher

import (
	"context"
	"fmt"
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
