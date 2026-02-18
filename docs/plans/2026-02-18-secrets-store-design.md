# Encrypted Secrets Store Design

## Context

dqcheck currently reads database credentials and SMTP password from environment variables (`DQCHECK_{CONN}_USER`, `DQCHECK_{CONN}_PASS`, `DQCHECK_SMTP_PASS`). This means secrets are visible in process listings, shell history, and container inspect output. We need an encrypted file-based secrets store that provides at-rest protection, replacing env vars entirely.

## Decision

A single encrypted file (`secrets.enc`) stores all secrets. A master key provided via `DQCHECK_MASTER_KEY` env var decrypts it at startup. CLI subcommands (`dqcheck secrets set/get/list`) manage the file. This reduces the env var surface from N+1 secrets down to one master key.

## Crypto

- **Encryption:** AES-256-GCM (Go stdlib `crypto/aes`, `crypto/cipher`)
- **Key derivation:** Argon2id from `DQCHECK_MASTER_KEY` (via `golang.org/x/crypto/argon2`). Params: time=1, memory=64MB, threads=4
- **On-disk format:** `salt (16 bytes) || nonce (12 bytes) || AES-256-GCM ciphertext`
- **Plaintext format:** JSON map of flat key-value strings

```json
{
  "connections.primary.user": "sa",
  "connections.primary.pass": "secret123",
  "smtp.pass": "mailrelay"
}
```

JSON chosen over TOML because the data is a flat string map — TOML adds nothing and JSON is stdlib.

## Package: `internal/secrets`

```go
func Load(path string, masterKey string) (map[string]string, error)
func Save(path string, masterKey string, secrets map[string]string) error
```

- `Load`: reads file, splits salt/nonce/ciphertext, derives key, decrypts, unmarshals JSON
- `Save`: generates random salt + nonce, derives key, encrypts, writes atomically (temp file + rename)

The package is agnostic to key naming — just a `map[string]string`.

## Key Naming Convention

| Key | Maps to (previously) |
|-----|---------------------|
| `connections.{name}.user` | `DQCHECK_{NAME}_USER` |
| `connections.{name}.pass` | `DQCHECK_{NAME}_PASS` |
| `smtp.pass` | `DQCHECK_SMTP_PASS` |

## CLI Commands

```bash
# Set a secret (reads value from stdin, not CLI arg, to avoid shell history leaks)
dqcheck secrets set connections.primary.user
> Enter value: ****

# Scriptable via pipe
echo "sa" | dqcheck secrets set connections.primary.user

# Get a secret
dqcheck secrets get connections.primary.user

# List keys (no values)
dqcheck secrets list
```

All commands require `DQCHECK_MASTER_KEY` env var. The `-secrets` flag (default `secrets.enc`) specifies the file path.

If the file doesn't exist, `set` creates it. No separate `init` command needed.

## Integration

Secrets are decrypted once at startup in `main.go`:

```go
masterKey := os.Getenv("DQCHECK_MASTER_KEY")
sec, err := secrets.Load(*secretsPath, masterKey)
```

### Changed signatures

- `config.ConnString(name, sec map[string]string)` — reads `sec["connections."+name+".user"]` and `.pass` instead of env vars
- `alert.New(cfg, smtpPass string)` — receives SMTP password at construction
- `runner.New(cfg, st, alerter, sec)` — holds secrets map for `ConnString` calls in `getPool`

Env var reads (`os.Getenv`) for secrets are removed entirely.

## Error Handling

- **Wrong master key:** AES-GCM auth fails → `"failed to decrypt secrets file (wrong master key?)"`
- **Missing secrets file at startup:** Fatal error with message to run `dqcheck secrets set`
- **Missing individual secret:** `ConnString` falls back to Windows auth (same as when env vars were empty). Missing `smtp.pass` means unauthenticated SMTP relay
- **Concurrent `set` calls:** Atomic write prevents corruption, last writer wins
- **File doesn't exist for `set`:** Creates new file automatically

## Docker Workflow

```bash
# On host: create/manage secrets
export DQCHECK_MASTER_KEY="my-master-key"
dqcheck secrets set connections.primary.user
dqcheck secrets set connections.primary.pass
dqcheck secrets set smtp.pass

# In container: mount file, pass only master key
docker run \
  -v ./secrets.enc:/workspace/secrets.enc \
  -v ./config.toml:/workspace/config.toml \
  -v ./tests:/workspace/tests \
  -e DQCHECK_MASTER_KEY=my-master-key \
  dqcheck
```

## Not In Scope

- Key rotation (re-encrypt with new master key)
- Multiple encryption keys / key hierarchy
- Cloud KMS integration
- Interactive master key prompt (env var only)
