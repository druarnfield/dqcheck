package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type Config struct {
	DefaultConnection string                  `toml:"default_connection"`
	Connections       map[string]Connection   `toml:"connections"`
	Results           ResultsConfig           `toml:"results"`
	Alerting          AlertingConfig          `toml:"alerting"`
	Prometheus        PrometheusConfig        `toml:"prometheus"`
	Distributions     map[string]Distribution // populated from distributions.toml
	Checks            []Check                 // populated from test files
}

type Connection struct {
	Server   string `toml:"server"`
	Database string `toml:"database"`
	// User/pass resolved from env vars at runtime
}

type ResultsConfig struct {
	Mode            string `toml:"mode"` // "local", "sqlserver", or "both"
	LocalPath       string `toml:"local_path"`
	Connection      string `toml:"connection"`       // which connection to write results to
	Schema          string `toml:"schema"`            // SQL Server schema, default "dq"
	RetentionPolicy string `toml:"retention_policy"` // e.g. "30d", "24h"; empty = unlimited
}

type AlertingConfig struct {
	Mode                string     `toml:"mode"`                 // "log", "email", or "both"
	DefaultDistribution string     `toml:"default_distribution"` // name of default distribution hierarchy
	DistributionsPath   string     `toml:"distributions_path"`   // path to distributions.toml
	SMTP                SMTPConfig `toml:"smtp"`
}

type SMTPConfig struct {
	Host string `toml:"host"`
	Port int    `toml:"port"`
	From string `toml:"from"`
	User string `toml:"user"` // optional — omit for unauthenticated relay
	// Password resolved from DQCHECK_SMTP_PASS env var
}

type PrometheusConfig struct {
	Enabled bool `toml:"enabled"`
	Port    int  `toml:"port"`
}

// Distribution is a named escalation hierarchy.
type Distribution struct {
	Recipients SeverityRecipients `toml:"recipients"`
}

// SeverityRecipients maps severity levels to email addresses.
type SeverityRecipients struct {
	Low      []string `toml:"low"`
	Medium   []string `toml:"medium"`
	High     []string `toml:"high"`
	Critical []string `toml:"critical"`
}

// RecipientsFor returns the recipient list for the given severity, or nil if none configured.
func (sr *SeverityRecipients) RecipientsFor(severity string) []string {
	switch severity {
	case "low":
		return sr.Low
	case "medium":
		return sr.Medium
	case "high":
		return sr.High
	case "critical":
		return sr.Critical
	default:
		return nil
	}
}

type Check struct {
	Name         string  `toml:"name"`
	Description  string  `toml:"description"`
	Type         string  `toml:"type"`     // "rows" or "value"
	Schedule     string  `toml:"schedule"` // cron expression
	Connection   string  `toml:"connection"`
	Severity     string  `toml:"severity"`     // "low", "medium", "high", "critical"
	Distribution string  `toml:"distribution"` // override default distribution hierarchy
	Query        string  `toml:"query"`
	Operator     string  `toml:"operator"` // for value checks: =, !=, >, <, >=, <=
	Expected     float64 `toml:"expected"` // for value checks
	Timeout      int     `toml:"timeout"`  // query timeout in seconds, default 30
}

type testFile struct {
	Check []Check `toml:"check"`
}

// Load reads config.toml and all test definitions from the tests directory.
func Load(configPath, testsDir string) (*Config, error) {
	cfg, err := LoadConfigOnly(configPath)
	if err != nil {
		return nil, err
	}

	checks, err := LoadChecks(testsDir, cfg.DefaultConnection)
	if err != nil {
		return nil, err
	}
	cfg.Checks = checks

	return cfg, nil
}

// LoadConfigOnly reads just config.toml without loading test definitions.
func LoadConfigOnly(configPath string) (*Config, error) {
	cfg := &Config{}

	if _, err := toml.DecodeFile(configPath, cfg); err != nil {
		return nil, fmt.Errorf("reading config %s: %w", configPath, err)
	}

	if cfg.Results.LocalPath == "" {
		cfg.Results.LocalPath = "dqcheck_results.db"
	}
	if cfg.Results.Mode == "" {
		cfg.Results.Mode = "local"
	}
	if cfg.Results.Schema == "" {
		cfg.Results.Schema = "dq"
	}

	switch cfg.Results.Mode {
	case "local", "sqlserver", "both":
	default:
		return nil, fmt.Errorf("invalid results mode %q, must be local, sqlserver, or both", cfg.Results.Mode)
	}

	if cfg.Results.Mode != "local" && cfg.Results.Connection == "" {
		return nil, fmt.Errorf("results.connection is required when mode is %q", cfg.Results.Mode)
	}
	if cfg.Results.Mode != "local" {
		if _, ok := cfg.Connections[cfg.Results.Connection]; !ok {
			return nil, fmt.Errorf("results.connection %q not found in connections", cfg.Results.Connection)
		}
	}

	if _, err := ParseRetention(cfg.Results.RetentionPolicy); err != nil {
		return nil, fmt.Errorf("invalid retention_policy: %w", err)
	}

	// Prometheus defaults and validation
	if cfg.Prometheus.Enabled {
		if cfg.Prometheus.Port == 0 {
			cfg.Prometheus.Port = 9091
		}
		if cfg.Prometheus.Port < 1 || cfg.Prometheus.Port > 65535 {
			return nil, fmt.Errorf("prometheus.port must be between 1 and 65535, got %d", cfg.Prometheus.Port)
		}
	}

	// Alerting defaults
	if cfg.Alerting.Mode == "" {
		cfg.Alerting.Mode = "log"
	}
	switch cfg.Alerting.Mode {
	case "log", "email", "both":
	default:
		return nil, fmt.Errorf("invalid alerting mode %q, must be log, email, or both", cfg.Alerting.Mode)
	}

	if cfg.Alerting.SMTP.Port == 0 {
		cfg.Alerting.SMTP.Port = 25
	}

	// Load distributions if email alerting is enabled
	if cfg.Alerting.Mode != "log" {
		distPath := cfg.Alerting.DistributionsPath
		if distPath == "" {
			distPath = "distributions.toml"
		}
		// Resolve relative to config file directory
		if !filepath.IsAbs(distPath) {
			distPath = filepath.Join(filepath.Dir(configPath), distPath)
		}
		dists, err := loadDistributions(distPath)
		if err != nil {
			return nil, err
		}
		cfg.Distributions = dists

		// Validate default distribution exists
		if cfg.Alerting.DefaultDistribution != "" {
			if _, ok := cfg.Distributions[cfg.Alerting.DefaultDistribution]; !ok {
				return nil, fmt.Errorf("default_distribution %q not found in %s",
					cfg.Alerting.DefaultDistribution, distPath)
			}
		}
	}

	return cfg, nil
}

func loadDistributions(path string) (map[string]Distribution, error) {
	raw := make(map[string]Distribution)
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		if os.IsNotExist(err) {
			return raw, nil
		}
		return nil, fmt.Errorf("reading distributions %s: %w", path, err)
	}
	return raw, nil
}

// ConnectionNames returns a sorted list of connection names.
func (cfg *Config) ConnectionNames() []string {
	names := make([]string, 0, len(cfg.Connections))
	for name := range cfg.Connections {
		names = append(names, name)
	}
	// Put default first
	for i, name := range names {
		if name == cfg.DefaultConnection {
			names[0], names[i] = names[i], names[0]
			break
		}
	}
	return names
}

// ListTestFiles returns the names of .toml files in the tests directory.
func ListTestFiles(testsDir string) ([]string, error) {
	entries, err := os.ReadDir(testsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
			files = append(files, e.Name())
		}
	}
	return files, nil
}

// LoadChecks reads all .toml files in dir and returns the parsed checks.
// Any check without a connection gets defaultConn assigned.
func LoadChecks(dir string, defaultConn string) ([]Check, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading tests directory %s: %w", dir, err)
	}

	var checks []Check
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".toml") {
			continue
		}

		path := filepath.Join(dir, entry.Name())
		var tf testFile
		if _, err := toml.DecodeFile(path, &tf); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}

		for i := range tf.Check {
			c := &tf.Check[i]
			if c.Connection == "" {
				c.Connection = defaultConn
			}
			if c.Timeout == 0 {
				c.Timeout = 30
			}
			if c.Severity == "" {
				c.Severity = "medium"
			}
			if err := validateCheck(c); err != nil {
				return nil, fmt.Errorf("check %q in %s: %w", c.Name, path, err)
			}
		}

		checks = append(checks, tf.Check...)
	}

	return checks, nil
}

func validateCheck(c *Check) error {
	if c.Name == "" {
		return fmt.Errorf("check must have a name")
	}
	if c.Query == "" {
		return fmt.Errorf("check must have a query")
	}
	if c.Schedule == "" {
		return fmt.Errorf("check must have a schedule")
	}
	if c.Type != "rows" && c.Type != "value" {
		return fmt.Errorf("check type must be 'rows' or 'value', got %q", c.Type)
	}
	if c.Type == "value" {
		validOps := map[string]bool{"=": true, "!=": true, ">": true, "<": true, ">=": true, "<=": true}
		if !validOps[c.Operator] {
			return fmt.Errorf("value check must have a valid operator (=, !=, >, <, >=, <=), got %q", c.Operator)
		}
	}
	return nil
}

// ParseRetention parses a retention policy string like "30d" or "24h" into a
// time.Duration. Returns 0 for an empty string (unlimited retention).
func ParseRetention(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid retention %q", s)
	}
	unit := s[len(s)-1]
	numStr := s[:len(s)-1]
	n, err := strconv.Atoi(numStr)
	if err != nil {
		return 0, fmt.Errorf("invalid retention %q: %w", s, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("retention must be positive, got %q", s)
	}
	switch unit {
	case 'd':
		return time.Duration(n) * 24 * time.Hour, nil
	case 'h':
		return time.Duration(n) * time.Hour, nil
	default:
		return 0, fmt.Errorf("unsupported retention unit %q in %q (use d or h)", string(unit), s)
	}
}

// ConnString builds a go-mssqldb connection string for the named connection.
// Uses Windows auth unless DQCHECK_{NAME}_USER and DQCHECK_{NAME}_PASS env vars are set.
func (cfg *Config) ConnString(name string) (string, error) {
	conn, ok := cfg.Connections[name]
	if !ok {
		return "", fmt.Errorf("unknown connection: %q", name)
	}

	envPrefix := "DQCHECK_" + strings.ToUpper(name)
	user := os.Getenv(envPrefix + "_USER")
	pass := os.Getenv(envPrefix + "_PASS")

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
