package config

import (
	"os"
	"path/filepath"
	"strings"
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

func TestPrometheusConfigDefaults(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	os.WriteFile(cfgPath, []byte(`
default_connection = "primary"
[connections.primary]
server = "localhost"
database = "testdb"
[prometheus]
enabled = true
`), 0644)

	cfg, err := LoadConfigOnly(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Prometheus.Enabled {
		t.Error("expected prometheus.enabled = true")
	}
	if cfg.Prometheus.Port != 9091 {
		t.Errorf("expected default port 9091, got %d", cfg.Prometheus.Port)
	}
}

func TestPrometheusConfigInvalidPort(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	os.WriteFile(cfgPath, []byte(`
default_connection = "primary"
[connections.primary]
server = "localhost"
database = "testdb"
[prometheus]
enabled = true
port = 99999
`), 0644)

	_, err := LoadConfigOnly(cfgPath)
	if err == nil {
		t.Fatal("expected error for invalid port")
	}
}

func TestPrometheusDisabledByDefault(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	os.WriteFile(cfgPath, []byte(`
default_connection = "primary"
[connections.primary]
server = "localhost"
database = "testdb"
`), 0644)

	cfg, err := LoadConfigOnly(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Prometheus.Enabled {
		t.Error("expected prometheus.enabled = false by default")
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

func TestConnStringFromSecrets(t *testing.T) {
	cfg := &Config{
		Connections: map[string]Connection{
			"primary": {Server: "localhost", Database: "testdb"},
		},
	}

	sec := map[string]string{
		"connections.primary.user": "sa",
		"connections.primary.pass": "secret123",
	}

	connStr, err := cfg.ConnString("primary", sec)
	if err != nil {
		t.Fatalf("ConnString: %v", err)
	}
	if !strings.Contains(connStr, "sa") {
		t.Errorf("expected connection string to contain user 'sa', got %s", connStr)
	}
	if !strings.Contains(connStr, "secret123") {
		t.Errorf("expected connection string to contain password, got %s", connStr)
	}
}

func TestConnStringWindowsAuth(t *testing.T) {
	cfg := &Config{
		Connections: map[string]Connection{
			"primary": {Server: "localhost", Database: "testdb"},
		},
	}

	// Empty secrets = Windows auth fallback
	sec := map[string]string{}

	connStr, err := cfg.ConnString("primary", sec)
	if err != nil {
		t.Fatalf("ConnString: %v", err)
	}
	if !strings.Contains(connStr, "trusted_connection=yes") {
		t.Errorf("expected Windows auth, got %s", connStr)
	}
}
