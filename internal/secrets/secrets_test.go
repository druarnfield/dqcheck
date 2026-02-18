package secrets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")
	masterKey := "test-master-key-123"

	original := map[string]string{
		"connections.primary.user": "sa",
		"connections.primary.pass": "p@ssw0rd!",
		"smtp.pass":               "mail-secret",
	}

	if err := Save(path, masterKey, original); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(path, masterKey)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(loaded) != len(original) {
		t.Fatalf("got %d keys, want %d", len(loaded), len(original))
	}
	for k, v := range original {
		if loaded[k] != v {
			t.Errorf("key %q: got %q, want %q", k, loaded[k], v)
		}
	}
}

func TestWrongMasterKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")

	err := Save(path, "correct-key", map[string]string{"foo": "bar"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, err = Load(path, "wrong-key")
	if err == nil {
		t.Fatal("expected error with wrong master key")
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load("/nonexistent/path/secrets.enc", "key")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestEmptySecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")
	masterKey := "key"

	if err := Save(path, masterKey, map[string]string{}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(path, masterKey)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded) != 0 {
		t.Errorf("got %d keys, want 0", len(loaded))
	}
}

func TestSaveOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")
	masterKey := "key"

	Save(path, masterKey, map[string]string{"a": "1"})
	Save(path, masterKey, map[string]string{"b": "2"})

	loaded, err := Load(path, masterKey)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded["a"] != "" {
		t.Error("key 'a' should not exist after overwrite")
	}
	if loaded["b"] != "2" {
		t.Errorf("key 'b': got %q, want '2'", loaded["b"])
	}
}

func TestAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")
	masterKey := "key"

	Save(path, masterKey, map[string]string{"init": "val"})

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "secrets.enc" {
			t.Errorf("unexpected file left behind: %s", e.Name())
		}
	}
}

func TestSpecialCharacters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.enc")
	masterKey := "key"

	original := map[string]string{
		"pass": "p@ss\"w0rd'\\n\\t!@#$%^&*()",
	}

	Save(path, masterKey, original)
	loaded, err := Load(path, masterKey)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded["pass"] != original["pass"] {
		t.Errorf("special chars mangled: got %q, want %q", loaded["pass"], original["pass"])
	}
}
