# Prometheus Store Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add a Prometheus metrics store that implements the `Store` interface, exposing check results as scrapeable metrics on an HTTP `/metrics` endpoint.

**Architecture:** A `prometheusStore` implements `store.Store`. On `Save()`, it updates in-memory Prometheus gauges/counters/histograms. An HTTP server on a configurable port serves `/metrics`. The store composes with existing stores via a public `NewMultiStore` constructor — so users can run SQLite + Prometheus, SQL Server + Prometheus, all three, or Prometheus alone.

**Tech Stack:** `github.com/prometheus/client_golang/prometheus`, `github.com/prometheus/client_golang/prometheus/promhttp`

---

### Task 1: Add prometheus/client_golang dependency

**Files:**
- Modify: `go.mod`

**Step 1: Add the dependency**

Run: `go get github.com/prometheus/client_golang`

**Step 2: Verify it resolved**

Run: `go mod tidy`
Expected: clean exit, `go.mod` now contains `github.com/prometheus/client_golang`

**Step 3: Commit**

```bash
git add go.mod go.sum
git commit -m "add prometheus client_golang dependency"
```

---

### Task 2: Add PrometheusConfig to config

**Files:**
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Step 1: Write the failing test**

Add to `internal/config/config_test.go`:

```go
func TestPrometheusConfigDefaults(t *testing.T) {
	// Config with prometheus enabled but no port should default to 9090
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
	if cfg.Prometheus.Port != 9090 {
		t.Errorf("expected default port 9090, got %d", cfg.Prometheus.Port)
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
```

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/config/ -run TestPrometheus -v`
Expected: FAIL — `cfg.Prometheus` field doesn't exist

**Step 3: Add the struct and field to config.go**

In `internal/config/config.go`, add the struct after `SMTPConfig`:

```go
type PrometheusConfig struct {
	Enabled bool `toml:"enabled"`
	Port    int  `toml:"port"`
}
```

Add field to `Config` struct (after `Alerting`):

```go
Prometheus    PrometheusConfig          `toml:"prometheus"`
```

**Step 4: Add validation in LoadConfigOnly**

In `LoadConfigOnly`, after the retention validation block (`if _, err := ParseRetention(...)`) and before the `// Alerting defaults` comment, add:

```go
	// Prometheus defaults and validation
	if cfg.Prometheus.Enabled {
		if cfg.Prometheus.Port == 0 {
			cfg.Prometheus.Port = 9090
		}
		if cfg.Prometheus.Port < 1 || cfg.Prometheus.Port > 65535 {
			return nil, fmt.Errorf("prometheus.port must be between 1 and 65535, got %d", cfg.Prometheus.Port)
		}
	}
```

**Step 5: Run tests to verify they pass**

Run: `go test ./internal/config/ -run TestPrometheus -v`
Expected: PASS (all 3 tests)

**Step 6: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "add prometheus config section with port validation"
```

---

### Task 3: Export NewMultiStore constructor

**Files:**
- Modify: `internal/store/multi.go`

**Step 1: Add the public constructor**

In `internal/store/multi.go`, add after the `Close()` method and before the `New()` function:

```go
// NewMultiStore combines multiple stores into one. Save/DeleteBefore/Close
// are called on each store; errors are logged but don't block other stores.
func NewMultiStore(stores ...Store) Store {
	return &multiStore{stores: stores}
}
```

**Step 2: Verify it builds**

Run: `go build ./...`
Expected: clean

**Step 3: Commit**

```bash
git add internal/store/multi.go
git commit -m "export NewMultiStore constructor"
```

---

### Task 4: Implement prometheusStore

**Files:**
- Create: `internal/store/prometheus.go`
- Test: `internal/store/prometheus_test.go`

**Step 1: Write the failing tests**

Create `internal/store/prometheus_test.go`:

```go
package store

import (
	"net/http"
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/client_golang/prometheus"
)

// helper: get the value of a gauge matching the given labels
func gaugeValue(reg *prometheus.Registry, name string, labels map[string]string) float64 {
	mfs, _ := reg.Gather()
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				return m.GetGauge().GetValue()
			}
		}
	}
	return -999
}

// helper: get the count of a counter matching the given labels
func counterValue(reg *prometheus.Registry, name string, labels map[string]string) float64 {
	mfs, _ := reg.Gather()
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				return m.GetCounter().GetValue()
			}
		}
	}
	return -999
}

// helper: get the sample count of a histogram matching the given labels
func histogramCount(reg *prometheus.Registry, name string, labels map[string]string) uint64 {
	mfs, _ := reg.Gather()
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				return m.GetHistogram().GetSampleCount()
			}
		}
	}
	return 0
}

func matchLabels(pairs []*dto.LabelPair, want map[string]string) bool {
	if len(pairs) != len(want) {
		return false
	}
	for _, p := range pairs {
		if v, ok := want[p.GetName()]; !ok || v != p.GetValue() {
			return false
		}
	}
	return true
}

func TestPrometheusStore_SavePass(t *testing.T) {
	ps, err := NewPrometheus(0) // port 0 = random free port
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	r := &Result{
		CheckName:  "test_check",
		RunAt:      time.Now(),
		DurationMs: 150,
		Status:     "pass",
		Severity:   "medium",
		RowCount:   0,
	}

	if err := ps.Save(r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Verify counter
	cv := counterValue(ps.registry, "dqcheck_checks_total", map[string]string{
		"check": "test_check", "status": "pass", "severity": "medium",
	})
	if cv != 1 {
		t.Errorf("checks_total = %v, want 1", cv)
	}

	// Verify status gauge (pass = 1)
	sv := gaugeValue(ps.registry, "dqcheck_check_status", map[string]string{
		"check": "test_check", "severity": "medium",
	})
	if sv != 1 {
		t.Errorf("check_status = %v, want 1", sv)
	}

	// Verify duration histogram has 1 observation
	hc := histogramCount(ps.registry, "dqcheck_check_duration_seconds", map[string]string{
		"check": "test_check",
	})
	if hc != 1 {
		t.Errorf("duration histogram count = %v, want 1", hc)
	}

	// Verify row count gauge
	rc := gaugeValue(ps.registry, "dqcheck_check_row_count", map[string]string{
		"check": "test_check",
	})
	if rc != 0 {
		t.Errorf("row_count = %v, want 0", rc)
	}
}

func TestPrometheusStore_SaveFail(t *testing.T) {
	ps, err := NewPrometheus(0)
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	r := &Result{
		CheckName:  "row_check",
		RunAt:      time.Now(),
		DurationMs: 300,
		Status:     "fail",
		Severity:   "high",
		RowCount:   5,
	}

	if err := ps.Save(r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// fail = 0
	sv := gaugeValue(ps.registry, "dqcheck_check_status", map[string]string{
		"check": "row_check", "severity": "high",
	})
	if sv != 0 {
		t.Errorf("check_status = %v, want 0 (fail)", sv)
	}

	rc := gaugeValue(ps.registry, "dqcheck_check_row_count", map[string]string{
		"check": "row_check",
	})
	if rc != 5 {
		t.Errorf("row_count = %v, want 5", rc)
	}
}

func TestPrometheusStore_SaveError(t *testing.T) {
	ps, err := NewPrometheus(0)
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	r := &Result{
		CheckName:  "err_check",
		RunAt:      time.Now(),
		DurationMs: 50,
		Status:     "error",
		Severity:   "low",
		Message:    "connection refused",
	}

	if err := ps.Save(r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// error = -1
	sv := gaugeValue(ps.registry, "dqcheck_check_status", map[string]string{
		"check": "err_check", "severity": "low",
	})
	if sv != -1 {
		t.Errorf("check_status = %v, want -1 (error)", sv)
	}
}

func TestPrometheusStore_SaveValueCheck(t *testing.T) {
	ps, err := NewPrometheus(0)
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	val := 42.5
	r := &Result{
		CheckName:  "value_check",
		RunAt:      time.Now(),
		DurationMs: 100,
		Status:     "pass",
		Severity:   "critical",
		Value:      &val,
	}

	if err := ps.Save(r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	vv := gaugeValue(ps.registry, "dqcheck_check_value", map[string]string{
		"check": "value_check",
	})
	if vv != 42.5 {
		t.Errorf("check_value = %v, want 42.5", vv)
	}
}

func TestPrometheusStore_DeleteBeforeNoop(t *testing.T) {
	ps, err := NewPrometheus(0)
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	n, err := ps.DeleteBefore(time.Now())
	if err != nil {
		t.Errorf("DeleteBefore error = %v, want nil", err)
	}
	if n != 0 {
		t.Errorf("DeleteBefore n = %d, want 0", n)
	}
}

func TestPrometheusStore_MetricsEndpoint(t *testing.T) {
	ps, err := NewPrometheus(0)
	if err != nil {
		t.Fatalf("NewPrometheus: %v", err)
	}
	defer ps.Close()

	// Save a result so there's something to scrape
	r := &Result{
		CheckName:  "endpoint_check",
		RunAt:      time.Now(),
		DurationMs: 100,
		Status:     "pass",
		Severity:   "medium",
	}
	ps.Save(r)

	resp, err := http.Get(fmt.Sprintf("http://localhost:%d/metrics", ps.Port()))
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}
```

**Step 2: Run tests to verify they fail**

Run: `go test ./internal/store/ -run TestPrometheus -v`
Expected: FAIL — `NewPrometheus` doesn't exist

**Step 3: Implement the prometheus store**

Create `internal/store/prometheus.go`:

```go
package store

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type prometheusStore struct {
	registry *prometheus.Registry
	server   *http.Server
	listener net.Listener

	checksTotal  *prometheus.CounterVec
	checkStatus  *prometheus.GaugeVec
	checkDur     *prometheus.HistogramVec
	checkRows    *prometheus.GaugeVec
	checkValue   *prometheus.GaugeVec
}

// NewPrometheus creates a store that exposes check results as Prometheus metrics.
// Pass port 0 to bind to a random free port (useful for tests).
func NewPrometheus(port int) (*prometheusStore, error) {
	reg := prometheus.NewRegistry()

	checksTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "dqcheck_checks_total",
		Help: "Total number of check executions",
	}, []string{"check", "status", "severity"})

	checkStatus := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dqcheck_check_status",
		Help: "Latest check status: 1=pass, 0=fail, -1=error",
	}, []string{"check", "severity"})

	checkDur := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dqcheck_check_duration_seconds",
		Help:    "Check execution duration in seconds",
		Buckets: prometheus.DefBuckets,
	}, []string{"check"})

	checkRows := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dqcheck_check_row_count",
		Help: "Number of error rows from the latest check run",
	}, []string{"check"})

	checkValue := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dqcheck_check_value",
		Help: "Actual value from the latest value check run",
	}, []string{"check"})

	reg.MustRegister(checksTotal, checkStatus, checkDur, checkRows, checkValue)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf("prometheus: failed to listen on port %d: %w", port, err)
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))

	srv := &http.Server{Handler: mux}
	go srv.Serve(listener)

	addr := listener.Addr().(*net.TCPAddr)
	slog.Info("prometheus metrics server started", "port", addr.Port)

	return &prometheusStore{
		registry:    reg,
		server:      srv,
		listener:    listener,
		checksTotal: checksTotal,
		checkStatus: checkStatus,
		checkDur:    checkDur,
		checkRows:   checkRows,
		checkValue:  checkValue,
	}, nil
}

// Port returns the actual port the server is listening on.
func (s *prometheusStore) Port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

func (s *prometheusStore) Save(r *Result) error {
	s.checksTotal.WithLabelValues(r.CheckName, r.Status, r.Severity).Inc()

	var statusVal float64
	switch r.Status {
	case "pass":
		statusVal = 1
	case "fail":
		statusVal = 0
	case "error":
		statusVal = -1
	}
	s.checkStatus.WithLabelValues(r.CheckName, r.Severity).Set(statusVal)

	s.checkDur.WithLabelValues(r.CheckName).Observe(float64(r.DurationMs) / 1000.0)

	s.checkRows.WithLabelValues(r.CheckName).Set(float64(r.RowCount))

	if r.Value != nil {
		s.checkValue.WithLabelValues(r.CheckName).Set(*r.Value)
	}

	return nil
}

func (s *prometheusStore) DeleteBefore(_ time.Time) (int64, error) {
	return 0, nil
}

func (s *prometheusStore) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.server.Shutdown(ctx)
}
```

**Step 4: Run tests to verify they pass**

Run: `go test ./internal/store/ -run TestPrometheus -v -race`
Expected: PASS (all 6 tests)

**Step 5: Commit**

```bash
git add internal/store/prometheus.go internal/store/prometheus_test.go
git commit -m "add prometheus store implementation with tests"
```

---

### Task 5: Wire Prometheus store into main.go

**Files:**
- Modify: `main.go`

**Step 1: Add Prometheus store composition**

In `main.go`, in `cmdRun()`, after the existing store creation block:

```go
	st, err := store.New(cfg.Results.Mode, cfg.Results.LocalPath, cfg.Results.Schema, resultsDB)
	if err != nil {
		slog.Error("failed to open results store", "error", err)
		os.Exit(1)
	}
	defer st.Close()
```

Add immediately after `defer st.Close()`:

```go
	if cfg.Prometheus.Enabled {
		ps, err := store.NewPrometheus(cfg.Prometheus.Port)
		if err != nil {
			slog.Error("failed to start prometheus metrics server", "error", err)
			os.Exit(1)
		}
		st = store.NewMultiStore(st, ps)
		defer ps.Close()
	}
```

Note: The original `defer st.Close()` closes the base store. The `defer ps.Close()` shuts down the HTTP server. We reassign `st` to the multiStore so the runner uses it, but `ps.Close()` is deferred separately since `multiStore.Close()` would also call it.

Wait — actually `multiStore.Close()` iterates all stores and calls `Close()`, so we'd double-close the prometheus store. Instead, just replace the `defer st.Close()` with a pattern that defers the new combined store:

Replace the block from `st, err := store.New(...)` through `defer st.Close()` with:

```go
	st, err := store.New(cfg.Results.Mode, cfg.Results.LocalPath, cfg.Results.Schema, resultsDB)
	if err != nil {
		slog.Error("failed to open results store", "error", err)
		os.Exit(1)
	}

	if cfg.Prometheus.Enabled {
		ps, err := store.NewPrometheus(cfg.Prometheus.Port)
		if err != nil {
			slog.Error("failed to start prometheus metrics server", "error", err)
			os.Exit(1)
		}
		st = store.NewMultiStore(st, ps)
	}
	defer st.Close()
```

**Step 2: Verify it builds**

Run: `go build ./...`
Expected: clean

**Step 3: Run full test suite**

Run: `go test ./... -race`
Expected: all pass

**Step 4: Commit**

```bash
git add main.go
git commit -m "wire prometheus store into daemon startup"
```

---

### Task 6: Update README

**Files:**
- Modify: `README.md`

**Step 1: Add Prometheus section to Features**

In the Features list, after the results storage bullet, add:

```markdown
- **Prometheus metrics** - Expose check results as Prometheus metrics for dashboards and alerting
```

**Step 2: Add Prometheus config section**

After the `## Retention Policy` section and before `## Configuration`, add:

```markdown
## Prometheus Metrics

Expose check results as Prometheus metrics by enabling the `[prometheus]` section:

` ` `toml
[prometheus]
enabled = true
port = 9090
` ` `

When enabled, dqcheck starts an HTTP server serving `/metrics` for Prometheus to scrape. This works alongside any results storage mode — you can have SQLite + Prometheus, SQL Server + Prometheus, or all three.

**Exposed metrics:**

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `dqcheck_checks_total` | Counter | `check`, `status`, `severity` | Total check executions |
| `dqcheck_check_status` | Gauge | `check`, `severity` | Latest status (1=pass, 0=fail, -1=error) |
| `dqcheck_check_duration_seconds` | Histogram | `check` | Execution duration |
| `dqcheck_check_row_count` | Gauge | `check` | Error rows from latest run |
| `dqcheck_check_value` | Gauge | `check` | Actual value from latest value check |
```

**Step 3: Add Prometheus to the config.toml example**

In the config.toml example block, after the `[alerting.smtp]` section, add:

```toml
[prometheus]
enabled = true
port = 9090
```

**Step 4: Update Project Structure**

In the project structure section, add under the store block:

```
      prometheus.go          # Prometheus metrics store
```

**Step 5: Commit**

```bash
git add README.md
git commit -m "document prometheus metrics in README"
```

---

### Task 7: Full verification

**Step 1: Build**

Run: `go build ./...`
Expected: clean

**Step 2: Tests with race detector**

Run: `go test ./... -race`
Expected: all pass

**Step 3: Vet**

Run: `go vet ./...`
Expected: clean

**Step 4: Quick manual smoke test**

Run: `go build -o dqcheck . && ./dqcheck -h`
Expected: prints usage, exits clean
