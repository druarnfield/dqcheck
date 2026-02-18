# Prometheus Store Design

## Context

dqcheck stores check results in SQLite and/or SQL Server. For teams that use Prometheus for monitoring, check results should also be exposable as Prometheus metrics — providing dashboards and alerting through existing infrastructure without requiring database queries.

## Decision

Add a Prometheus metrics store that implements the existing `Store` interface. It runs an HTTP `/metrics` endpoint and translates each `Save()` call into metric updates. It composes with existing stores via `multiStore`, so users can run SQLite + Prometheus, SQL Server + Prometheus, all three, or Prometheus alone.

## Config

New `[prometheus]` section in `config.toml`:

```toml
[prometheus]
enabled = true
port = 9090
```

- `enabled` — defaults to `false`
- `port` — defaults to `9090` when enabled; must be 1-65535

Adds `PrometheusConfig` struct to `config.go` with validation in `LoadConfigOnly`.

## Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `dqcheck_checks_total` | Counter | `check`, `status`, `severity` | Total check executions |
| `dqcheck_check_status` | Gauge | `check`, `severity` | Latest status (1=pass, 0=fail, -1=error) |
| `dqcheck_check_duration_seconds` | Histogram | `check` | Execution duration |
| `dqcheck_check_row_count` | Gauge | `check` | Error row count from latest run |
| `dqcheck_check_value` | Gauge | `check` | Actual value from latest run (value checks) |

Uses a custom `prometheus.Registry` (not the global default) for isolation and testability.

## Store Implementation

New file `internal/store/prometheus.go`:

- `NewPrometheus(port int) (*prometheusStore, error)` — registers metrics, starts HTTP server on `:<port>/metrics`, returns error if bind fails
- `Save(r *Result)` — updates all metrics from the result
- `DeleteBefore(t time.Time)` — no-op, returns `(0, nil)`
- `Close()` — graceful HTTP server shutdown with 5-second timeout

## Store Wiring

Keep `store.New()` unchanged. Add `store.NewMultiStore(stores ...Store) Store` as a public constructor. Composition happens in `main.go`:

```go
st, err := store.New(cfg.Results.Mode, cfg.Results.LocalPath, cfg.Results.Schema, resultsDB)
if cfg.Prometheus.Enabled {
    ps, err := store.NewPrometheus(cfg.Prometheus.Port)
    st = store.NewMultiStore(st, ps)
}
```

## Testing

- Unit tests for `Save()` — verify metric values via registry, no HTTP needed
- Test `DeleteBefore` returns `(0, nil)`
- Test HTTP server starts and `/metrics` responds 200

## Not In Scope

- TLS on the metrics endpoint
- Custom metric names/prefixes
- Push gateway support
