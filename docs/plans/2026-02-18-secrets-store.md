# Encrypted Secrets Store Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Replace env-var-based secrets with an AES-256-GCM encrypted file store, managed via CLI subcommands.

**Architecture:** A new `internal/secrets` package provides `Load`/`Save` for an encrypted JSON secrets file. A master key from `DQCHECK_MASTER_KEY` env var is fed through Argon2id to derive the AES key. The CLI gets `secrets set/get/list` subcommands. Existing code (`ConnString`, alerter, runner) is refactored to receive a `map[string]string` instead of reading env vars.

**Tech Stack:** `crypto/aes`, `crypto/cipher` (stdlib), `golang.org/x/crypto/argon2` (already a transitive dep)

---

### Task 1: Promote golang.org/x/crypto to direct dependency

**Files:**
- Modify: `go.mod`

**Step 1: Add as direct dependency**

Run: `go get golang.org/x/crypto`

**Step 2: Tidy**

Run: `go mod tidy`

**Step 3: Verify**

Run: `grep 'golang.org/x/crypto' go.mod`
Expected: appears in the `require` block (not `// indirect`)

**Step 4: Commit**

```bash
git add go.mod go.sum
git commit -m "promote golang.org/x/crypto to direct dependency"
```

---

### Task 2: Implement internal/secrets package

**Files:**
- Create: `internal/secrets/secrets.go`
- Test: `internal/secrets/secrets_test.go`

**Step 1: Write the failing tests**

Create `internal/secrets/secrets_test.go`:

```go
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

	// Write initial file
	Save(path, masterKey, map[string]string{"init": "val"})

	// Verify no temp files left behind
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
		"pass": `p@ss"w0rd'\n\t!@#$%^&*()`,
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
```

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/secrets/ -v`
Expected: FAIL — package doesn't exist

**Step 3: Implement the secrets package**

Create `internal/secrets/secrets.go`:

```go
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

const (
	saltLen  = 16
	nonceLen = 12 // AES-GCM standard nonce size
	keyLen   = 32 // AES-256

	// Argon2id params
	argonTime    = 1
	argonMemory  = 64 * 1024 // 64 MB
	argonThreads = 4
)

// Load decrypts the secrets file and returns the key-value map.
func Load(path string, masterKey string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading secrets file: %w", err)
	}

	minLen := saltLen + nonceLen + 1 // at least 1 byte of ciphertext
	if len(data) < minLen {
		return nil, fmt.Errorf("secrets file is too short or corrupt")
	}

	salt := data[:saltLen]
	nonce := data[saltLen : saltLen+nonceLen]
	ciphertext := data[saltLen+nonceLen:]

	key := deriveKey(masterKey, salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating GCM: %w", err)
	}

	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt secrets file (wrong master key?)")
	}

	var secrets map[string]string
	if err := json.Unmarshal(plaintext, &secrets); err != nil {
		return nil, fmt.Errorf("corrupt secrets data: %w", err)
	}

	return secrets, nil
}

// Save encrypts the secrets map and writes it atomically to the file.
func Save(path string, masterKey string, secrets map[string]string) error {
	plaintext, err := json.Marshal(secrets)
	if err != nil {
		return fmt.Errorf("marshaling secrets: %w", err)
	}

	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return fmt.Errorf("generating salt: %w", err)
	}

	key := deriveKey(masterKey, salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("creating GCM: %w", err)
	}

	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("generating nonce: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	// Build output: salt || nonce || ciphertext
	out := make([]byte, 0, saltLen+nonceLen+len(ciphertext))
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)

	// Atomic write: temp file + rename
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".secrets-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("writing temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("closing temp file: %w", err)
	}

	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("renaming temp file: %w", err)
	}

	return nil
}

func deriveKey(masterKey string, salt []byte) []byte {
	return argon2.IDKey([]byte(masterKey), salt, argonTime, argonMemory, argonThreads, keyLen)
}
```

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/secrets/ -v -race`
Expected: PASS (all 7 tests)

**Step 5: Commit**

```bash
git add internal/secrets/secrets.go internal/secrets/secrets_test.go
git commit -m "add encrypted secrets package with AES-256-GCM and Argon2id"
```

---

### Task 3: Add secrets CLI subcommands

**Files:**
- Modify: `main.go`

**Step 1: Add the `secrets` subcommand routing**

In `main.go`, in the `main()` function, add a new block before the `run-once` check:

```go
	if len(os.Args) > 1 && os.Args[1] == "secrets" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmdSecrets()
		return
	}
```

**Step 2: Add the `cmdSecrets` function**

Add to `main.go`, after `cmdAdd()`:

```go
func cmdSecrets() {
	secretsPath := flag.String("secrets", "secrets.enc", "path to encrypted secrets file")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: dqcheck secrets <set|get|list> [key]")
		os.Exit(1)
	}

	masterKey := os.Getenv("DQCHECK_MASTER_KEY")
	if masterKey == "" {
		fmt.Fprintln(os.Stderr, "Error: DQCHECK_MASTER_KEY environment variable not set")
		os.Exit(1)
	}

	action := args[0]
	switch action {
	case "set":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: dqcheck secrets set <key>")
			os.Exit(1)
		}
		key := args[1]

		// Read value from stdin
		if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(os.Stderr, "Enter value: ")
		}
		value, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading value: %v\n", err)
			os.Exit(1)
		}
		val := strings.TrimRight(string(value), "\n\r")

		// Load existing secrets (or start empty)
		sec, err := secrets.Load(*secretsPath, masterKey)
		if err != nil {
			if os.IsNotExist(err) || strings.Contains(err.Error(), "reading secrets file") {
				sec = make(map[string]string)
			} else {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		}

		sec[key] = val
		if err := secrets.Save(*secretsPath, masterKey, sec); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving secrets: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "Secret %q saved\n", key)

	case "get":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: dqcheck secrets get <key>")
			os.Exit(1)
		}
		key := args[1]

		sec, err := secrets.Load(*secretsPath, masterKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}

		val, ok := sec[key]
		if !ok {
			fmt.Fprintf(os.Stderr, "Error: key %q not found\n", key)
			os.Exit(1)
		}
		fmt.Println(val)

	case "list":
		sec, err := secrets.Load(*secretsPath, masterKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}

		for k := range sec {
			fmt.Println(k)
		}

	default:
		fmt.Fprintf(os.Stderr, "Unknown secrets action %q. Use set, get, or list.\n", action)
		os.Exit(1)
	}
}
```

**Step 3: Add new imports to main.go**

Add to the import block:

```go
	"io"
	"strings"

	"golang.org/x/term"

	"github.com/dru/dqcheck/internal/secrets"
```

Note: `golang.org/x/term` is already a transitive dependency (from bubbletea). It needs to be promoted to direct. Run `go get golang.org/x/term` if the build complains.

**Step 4: Update the usage string**

Change the `usage` constant to include the new subcommand:

```go
const usage = `dqcheck - data quality check scheduler

Usage:
  dqcheck [flags]          Run the scheduler (default)
  dqcheck add [flags]      Add a new check via interactive wizard
  dqcheck run-once [flags] Run all checks once and exit
  dqcheck secrets <action> Manage encrypted secrets file

Secrets Actions:
  set <key>    Set a secret (reads value from stdin)
  get <key>    Print a secret value
  list         List all secret keys

Flags:
  -config string        path to config file (default "config.toml")
  -tests string         path to test definitions directory (default "tests")
  -secrets string       path to encrypted secrets file (default "secrets.enc")
  -watch-poll           use polling instead of fsnotify for file watching
  -poll-interval dur    polling interval for file watching (default 30s, only with -watch-poll)
`
```

**Step 5: Verify build**

Run: `go build ./...`
Expected: clean (may need `go get golang.org/x/term` first)

**Step 6: Commit**

```bash
git add main.go go.mod go.sum
git commit -m "add secrets CLI subcommands (set, get, list)"
```

---

### Task 4: Change ConnString to accept secrets map

**Files:**
- Modify: `internal/config/config.go:349-374`
- Test: `internal/config/config_test.go`

**Step 1: Write the failing test**

Add to `internal/config/config_test.go`:

```go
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
```

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/config/ -run TestConnString -v`
Expected: FAIL — `ConnString` has wrong signature (doesn't accept sec parameter)

**Step 3: Update ConnString**

In `internal/config/config.go`, replace the existing `ConnString` method (lines 349-374):

```go
// ConnString builds a go-mssqldb connection string for the named connection.
// Uses Windows auth unless the secrets map contains user/pass for this connection.
func (cfg *Config) ConnString(name string, sec map[string]string) (string, error) {
	conn, ok := cfg.Connections[name]
	if !ok {
		return "", fmt.Errorf("unknown connection: %q", name)
	}

	user := sec["connections."+name+".user"]
	pass := sec["connections."+name+".pass"]

	if user != "" {
		u := &url.URL{
			Scheme:   "sqlserver",
			User:     url.UserPassword(user, pass),
			Host:     conn.Server,
			RawQuery: url.Values{"database": {conn.Database}, "encrypt": {"disable"}}.Encode(),
		}
		return u.String(), nil
	}

	// Windows authentication
	return fmt.Sprintf("sqlserver://%s?database=%s&encrypt=disable&trusted_connection=yes",
		conn.Server, conn.Database), nil
}
```

Remove the `"os"` import from config.go if it's only used for `os.Getenv` in `ConnString` — check first, since `os` is still used by `LoadChecks`, `ListTestFiles`, etc. (It is, so keep it.)

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/config/ -run TestConnString -v`
Expected: PASS

Note: `go build ./...` will fail at this point because callers haven't been updated yet — that's expected and fixed in subsequent tasks.

**Step 5: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "change ConnString to accept secrets map instead of env vars"
```

---

### Task 5: Update Alerter to receive SMTP password at construction

**Files:**
- Modify: `internal/alert/alert.go:16-27, 237-242`

**Step 1: Update the Alerter struct and New function**

In `internal/alert/alert.go`, change the struct and constructor:

```go
type Alerter struct {
	cfg      *config.Config
	mode     string
	smtpPass string
}

// New creates an Alerter from the config.
func New(cfg *config.Config, smtpPass string) *Alerter {
	return &Alerter{
		cfg:      cfg,
		mode:     cfg.Alerting.Mode,
		smtpPass: smtpPass,
	}
}
```

**Step 2: Update the send method**

In the `send` method (around line 238-241), replace:

```go
	if smtp_cfg.User != "" {
		pass := os.Getenv("DQCHECK_SMTP_PASS")
		auth = smtp.PlainAuth("", smtp_cfg.User, pass, smtp_cfg.Host)
	}
```

with:

```go
	if smtp_cfg.User != "" {
		auth = smtp.PlainAuth("", smtp_cfg.User, a.smtpPass, smtp_cfg.Host)
	}
```

**Step 3: Remove the `"os"` import**

Remove `"os"` from the import block in `alert.go` — it's no longer used.

**Step 4: Verify build of the alert package**

Run: `go build ./internal/alert/`
Expected: clean

Note: `go build ./...` will still fail because `main.go` hasn't been updated yet.

**Step 5: Commit**

```bash
git add internal/alert/alert.go
git commit -m "pass SMTP password to alerter at construction"
```

---

### Task 6: Update Runner to hold secrets and pass to ConnString

**Files:**
- Modify: `internal/runner/runner.go:17-33, 52`

**Step 1: Add secrets field and update constructor**

In `internal/runner/runner.go`, update the struct and `New`:

```go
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
```

**Step 2: Update getPool to pass secrets to ConnString**

In `getPool` (line 52), change:

```go
	connStr, err := r.cfg.ConnString(name)
```

to:

```go
	connStr, err := r.cfg.ConnString(name, r.secrets)
```

**Step 3: Verify build of the runner package**

Run: `go build ./internal/runner/`
Expected: clean

**Step 4: Commit**

```bash
git add internal/runner/runner.go
git commit -m "thread secrets map through runner to ConnString"
```

---

### Task 7: Wire secrets into main.go startup

**Files:**
- Modify: `main.go`

**Step 1: Add `-secrets` flag and load secrets in cmdRun**

In `cmdRun()`, add the `-secrets` flag alongside the others:

```go
	secretsPath := flag.String("secrets", "secrets.enc", "path to encrypted secrets file")
```

After `flag.Parse()` and the slog setup, after loading config but before using `ConnString`, add:

```go
	masterKey := os.Getenv("DQCHECK_MASTER_KEY")
	if masterKey == "" {
		slog.Error("DQCHECK_MASTER_KEY environment variable not set")
		os.Exit(1)
	}

	sec, err := secrets.Load(*secretsPath, masterKey)
	if err != nil {
		slog.Error("failed to load secrets", "error", err)
		os.Exit(1)
	}
```

**Step 2: Update ConnString call**

Change the existing `cfg.ConnString(cfg.Results.Connection)` call (around line 117) to:

```go
	connStr, err := cfg.ConnString(cfg.Results.Connection, sec)
```

**Step 3: Update alert.New and runner.New calls**

Change:

```go
	alerter := alert.New(cfg)
	r := runner.New(cfg, st, alerter)
```

to:

```go
	alerter := alert.New(cfg, sec["smtp.pass"])
	r := runner.New(cfg, st, alerter, sec)
```

**Step 4: Verify full build**

Run: `go build ./...`
Expected: clean

**Step 5: Run all tests**

Run: `go test ./... -race`
Expected: all pass

**Step 6: Commit**

```bash
git add main.go
git commit -m "wire encrypted secrets into daemon startup"
```

---

### Task 8: Update README

**Files:**
- Modify: `README.md`

**Step 1: Add feature bullet**

In the Features list, after "Graceful shutdown", add:

```markdown
- **Encrypted secrets** - AES-256-GCM encrypted file replaces environment variables for credentials
```

**Step 2: Add Encrypted Secrets section**

After the Prometheus Metrics section and before Configuration, add:

```markdown
## Encrypted Secrets

dqcheck stores database credentials and SMTP password in an AES-256-GCM encrypted file instead of environment variables. Only one env var is needed: `DQCHECK_MASTER_KEY`.

### Managing Secrets

```bash
export DQCHECK_MASTER_KEY="your-master-key"

# Set secrets (reads value from stdin to avoid shell history leaks)
dqcheck secrets set connections.primary.user
dqcheck secrets set connections.primary.pass
dqcheck secrets set smtp.pass

# List stored keys
dqcheck secrets list

# Get a secret value
dqcheck secrets get connections.primary.user
```

For scripting:

```bash
echo "sa" | dqcheck secrets set connections.primary.user
```

### Key Naming

| Key | Purpose |
|-----|---------|
| `connections.{name}.user` | Database username for named connection |
| `connections.{name}.pass` | Database password for named connection |
| `smtp.pass` | SMTP password for email alerts |

Connections without secrets in the file fall back to Windows authentication.
```

**Step 3: Update config.toml example**

Replace the `# Credentials via env vars` comment in the config example:

```toml
# Credentials stored in secrets.enc (managed via: dqcheck secrets set)
# Falls back to Windows authentication if no secrets configured
```

**Step 4: Replace the Environment Variables section**

Replace the existing env vars table with:

```markdown
## Environment Variables

| Variable | Purpose |
|----------|---------|
| `DQCHECK_MASTER_KEY` | Master key for decrypting the secrets file (required) |
```

**Step 5: Update Docker section**

Replace the Docker run example:

```bash
# Build
docker build -t dqcheck .

# Create secrets on host
export DQCHECK_MASTER_KEY=my-master-key
dqcheck secrets set connections.primary.user
dqcheck secrets set connections.primary.pass

# Run with mounted secrets file
docker run \
  -v ./config.toml:/workspace/config.toml \
  -v ./secrets.enc:/workspace/secrets.enc \
  -v ./tests:/workspace/tests \
  -e DQCHECK_MASTER_KEY=my-master-key \
  dqcheck
```

**Step 6: Update Flags table**

Add to the Flags table:

```markdown
| `-secrets` | `secrets.enc` | Path to encrypted secrets file |
```

**Step 7: Update Project Structure**

Add under `internal/`:

```
    secrets/secrets.go       # Encrypted secrets store (AES-256-GCM)
```

**Step 8: Commit**

```bash
git add README.md
git commit -m "document encrypted secrets in README"
```

---

### Task 9: Full verification

**Step 1: Build**

Run: `go build ./...`
Expected: clean

**Step 2: Tests with race detector**

Run: `go test ./... -race`
Expected: all pass

**Step 3: Vet**

Run: `go vet ./...`
Expected: clean

**Step 4: Smoke test CLI**

```bash
export DQCHECK_MASTER_KEY=test-key
echo "testuser" | ./dqcheck secrets set connections.primary.user
echo "testpass" | ./dqcheck secrets set connections.primary.pass
./dqcheck secrets list
./dqcheck secrets get connections.primary.user
```

Expected: `list` prints both keys, `get` prints "testuser"

**Step 5: Cleanup**

```bash
rm -f secrets.enc dqcheck
unset DQCHECK_MASTER_KEY
```
