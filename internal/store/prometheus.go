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
	port     int

	checksTotal *prometheus.CounterVec
	checkStatus *prometheus.GaugeVec
	checkDur    *prometheus.HistogramVec
	checkRows   *prometheus.GaugeVec
	checkValue  *prometheus.GaugeVec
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
	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			slog.Error("prometheus metrics server error", "error", err)
		}
	}()

	addr := listener.Addr().(*net.TCPAddr)
	slog.Info("prometheus metrics server started", "port", addr.Port)

	return &prometheusStore{
		registry:    reg,
		server:      srv,
		listener:    listener,
		port:        addr.Port,
		checksTotal: checksTotal,
		checkStatus: checkStatus,
		checkDur:    checkDur,
		checkRows:   checkRows,
		checkValue:  checkValue,
	}, nil
}

// Port returns the actual port the server is listening on.
func (s *prometheusStore) Port() int {
	return s.port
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
