package store

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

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
	ps, err := NewPrometheus(0)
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

	cv := counterValue(ps.registry, "dqcheck_checks_total", map[string]string{
		"check": "test_check", "status": "pass", "severity": "medium",
	})
	if cv != 1 {
		t.Errorf("checks_total = %v, want 1", cv)
	}

	sv := gaugeValue(ps.registry, "dqcheck_check_status", map[string]string{
		"check": "test_check", "severity": "medium",
	})
	if sv != 1 {
		t.Errorf("check_status = %v, want 1", sv)
	}

	hc := histogramCount(ps.registry, "dqcheck_check_duration_seconds", map[string]string{
		"check": "test_check",
	})
	if hc != 1 {
		t.Errorf("duration histogram count = %v, want 1", hc)
	}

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
