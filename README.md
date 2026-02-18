# dqcheck

A lightweight data quality check scheduler for SQL Server databases. Define checks as simple TOML files, schedule them with cron expressions, and get alerted when data quality issues are detected.

## Features

- **Scheduled checks** - Run data quality validations on cron schedules
- **Two check types** - Row checks (find bad data) and value checks (threshold validation)
- **Email alerts** - Severity-based alerting with configurable distribution lists
- **Results storage** - Track history in SQLite, SQL Server, or both with optional retention policy
- **Prometheus metrics** - Expose check results as Prometheus metrics for dashboards and alerting
- **Interactive wizard** - Add new checks without editing config files manually
- **Hot reload** - Automatically picks up check changes without restarting
- **Encrypted secrets** - AES-256-GCM encrypted secrets store with CLI management
- **Graceful shutdown** - Handles SIGINT/SIGTERM cleanly

## Quick Start

```bash
# Build
go build -o dqcheck .

# Add a check interactively
./dqcheck add -config config.toml -tests tests

# Run all checks once
./dqcheck run-once -config config.toml -tests tests

# Run as a daemon (scheduled mode)
./dqcheck -config config.toml -tests tests

# View this README in the terminal
./dqcheck readme
```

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

## Hot Reload

The daemon automatically watches the tests directory for changes. When check files are added, modified, or removed, dqcheck reloads them without restarting.

- **fsnotify** (default) - reacts instantly using OS file notifications
- **Polling fallback** - for environments where fsnotify doesn't work (e.g. Docker volume mounts)

```bash
# Use polling mode with custom interval
./dqcheck -config config.toml -tests tests -watch-poll -poll-interval 15s
```

You can also trigger a manual reload by sending SIGHUP:

```bash
kill -HUP $(pidof dqcheck)
```

Invalid check files are rejected - the previous schedule keeps running and an error is logged.

## Retention Policy

Configure `retention_policy` under `[results]` to automatically purge old check results. Supports days (`d`) and hours (`h`):

```toml
[results]
retention_policy = "30d"   # keep results for 30 days
# or: retention_policy = "168h"  # keep results for 7 days (168 hours)
```

When configured, cleanup runs once on startup and then every hour. Omit the setting to keep results indefinitely. Retention applies to all configured stores (SQLite, SQL Server, or both).

## Prometheus Metrics

Expose check results as Prometheus metrics by enabling the `[prometheus]` section:

```toml
[prometheus]
enabled = true
port = 9091
```

When enabled, dqcheck starts an HTTP server serving `/metrics` for Prometheus to scrape. This works alongside any results storage mode — you can have SQLite + Prometheus, SQL Server + Prometheus, or all three.

**Exposed metrics:**

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `dqcheck_checks_total` | Counter | `check`, `status`, `severity` | Total check executions |
| `dqcheck_check_status` | Gauge | `check`, `severity` | Latest status (1=pass, 0=fail, -1=error) |
| `dqcheck_check_duration_seconds` | Histogram | `check` | Execution duration |
| `dqcheck_check_row_count` | Gauge | `check` | Error rows from latest run |
| `dqcheck_check_value` | Gauge | `check` | Actual value from latest value check |

## Configuration

### config.toml

```toml
default_connection = "primary"

[connections.primary]
server = "myserver.database.windows.net"
database = "mydb"
# Credentials stored in secrets.enc (managed via: dqcheck secrets set)
# Falls back to Windows authentication if no secrets configured

[results]
mode = "both"                       # "local", "sqlserver", or "both"
local_path = "dqcheck_results.db"
connection = "primary"
schema = "dq"
retention_policy = "30d"            # purge results older than 30 days; omit for unlimited

[alerting]
mode = "email"                      # "log", "email", or "both"
distributions_path = "distributions.toml"
default_distribution = "standard"

[alerting.smtp]
host = "smtp.example.com"
port = 25
from = "dqcheck@example.com"
user = "username"                   # optional
# Password stored in secrets.enc (key: smtp.pass)

[prometheus]
enabled = true
port = 9091
```

### distributions.toml

Route alerts to different recipients based on severity:

```toml
[standard.recipients]
low = ["team@example.com"]
medium = ["team@example.com"]
high = ["team-lead@example.com"]
critical = ["on-call@example.com"]
```

## Writing Checks

Checks are defined as TOML files in the tests directory. Each file can contain multiple checks.

### Row Check

A row check runs a query and **passes if zero rows are returned**. Any returned rows are treated as data quality violations.

```toml
[[check]]
name = "patients_missing_dob"
description = "Patients with null or invalid date of birth"
type = "rows"
schedule = "0 6 * * *"
connection = "primary"
severity = "high"
query = """
SELECT patient_id, name
FROM patients
WHERE date_of_birth IS NULL
   OR date_of_birth > GETDATE()
"""
```

### Value Check

A value check runs a query that returns a single numeric value and compares it against an expected threshold using an operator.

```toml
[[check]]
name = "monthly_revenue_threshold"
description = "Monthly revenue should exceed minimum"
type = "value"
schedule = "0 9 1 * *"
connection = "primary"
severity = "critical"
operator = ">="
expected = 100000
query = """
SELECT SUM(amount)
FROM transactions
WHERE transaction_date >= DATEADD(MONTH, -1, GETDATE())
"""
```

### Check Fields

| Field | Required | Description |
|-------|----------|-------------|
| `name` | Yes | Unique identifier for the check |
| `description` | Yes | Human-readable description |
| `type` | Yes | `"rows"` or `"value"` |
| `schedule` | Yes | Cron expression (e.g. `"0 6 * * *"`) |
| `connection` | Yes | Named connection from config |
| `query` | Yes | SQL query to execute |
| `severity` | Yes | `"low"`, `"medium"`, `"high"`, or `"critical"` |
| `operator` | Value only | `=`, `!=`, `>`, `<`, `>=`, `<=` |
| `expected` | Value only | Numeric threshold |
| `timeout` | No | Query timeout in seconds (default: 30) |
| `distribution` | No | Override the default distribution list |

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `config.toml` | Path to config file |
| `-tests` | `tests` | Path to test definitions directory |
| `-secrets` | `secrets.enc` | Path to encrypted secrets file |
| `-watch-poll` | `false` | Use polling instead of fsnotify for file watching |
| `-poll-interval` | `30s` | Polling interval (only with `-watch-poll`) |

## Environment Variables

| Variable | Purpose |
|----------|---------|
| `DQCHECK_MASTER_KEY` | Master key for decrypting the secrets file (required) |

## Docker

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

## Project Structure

```
dqcheck/
  main.go                    # CLI entry point
  Dockerfile                 # Multi-stage Docker build
  internal/
    config/
      config.go              # Configuration loading and validation
      diff.go                # Check diffing for reload logging
    runner/runner.go         # Check execution engine
    alert/alert.go           # Email alerting with HTML formatting
    secrets/secrets.go       # AES-256-GCM encrypted secrets store
    watcher/watcher.go       # File watcher (fsnotify + polling)
    wizard/wizard.go         # Interactive TUI for adding checks
    store/
      result.go              # Result data structures and store interface
      local.go               # SQLite storage backend
      sqlserver.go           # SQL Server storage backend
      prometheus.go          # Prometheus metrics store
      multi.go               # Multi-store adapter
```

## Requirements

- Go 1.23+
- SQL Server (for target databases and optional remote results storage)
