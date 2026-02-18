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
