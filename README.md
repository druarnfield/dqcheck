# dqcheck

A lightweight data quality check scheduler for SQL Server databases. Define checks as simple TOML files, schedule them with cron expressions, and get alerted when data quality issues are detected.

## Features

- **Scheduled checks** - Run data quality validations on cron schedules
- **Two check types** - Row checks (find bad data) and value checks (threshold validation)
- **Email alerts** - Severity-based alerting with configurable distribution lists
- **Results storage** - Track history in SQLite, SQL Server, or both
- **Interactive wizard** - Add new checks without editing config files manually
- **Hot reload** - Automatically picks up check changes without restarting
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
```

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

## Configuration

### config.toml

```toml
default_connection = "primary"

[connections.primary]
server = "myserver.database.windows.net"
database = "mydb"
# Credentials via env vars: DQCHECK_PRIMARY_USER, DQCHECK_PRIMARY_PASS
# Omit env vars to use Windows authentication

[results]
mode = "both"                       # "local", "sqlserver", or "both"
local_path = "dqcheck_results.db"
connection = "primary"
schema = "dq"

[alerting]
mode = "email"                      # "log", "email", or "both"
distributions_path = "distributions.toml"
default_distribution = "standard"

[alerting.smtp]
host = "smtp.example.com"
port = 25
from = "dqcheck@example.com"
user = "username"                   # optional
# Password via env var: DQCHECK_SMTP_PASS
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
| `-watch-poll` | `false` | Use polling instead of fsnotify for file watching |
| `-poll-interval` | `30s` | Polling interval (only with `-watch-poll`) |

## Environment Variables

| Variable | Purpose |
|----------|---------|
| `DQCHECK_{CONN}_USER` | Database username for connection (uppercase connection name) |
| `DQCHECK_{CONN}_PASS` | Database password for connection (uppercase connection name) |
| `DQCHECK_SMTP_PASS` | SMTP password for authenticated email relay |

## Docker

```bash
# Build
docker build -t dqcheck .

# Run
docker run \
  -v ./config.toml:/workspace/config.toml \
  -v ./tests:/workspace/tests \
  -e DQCHECK_PRIMARY_USER=sa \
  -e DQCHECK_PRIMARY_PASS=secret \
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
    watcher/watcher.go       # File watcher (fsnotify + polling)
    wizard/wizard.go         # Interactive TUI for adding checks
    store/
      result.go              # Result data structures and store interface
      local.go               # SQLite storage backend
      sqlserver.go           # SQL Server storage backend
      multi.go               # Multi-store adapter
```

## Requirements

- Go 1.23+
- SQL Server (for target databases and optional remote results storage)
