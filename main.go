package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	_ "github.com/microsoft/go-mssqldb"
	"github.com/robfig/cron/v3"

	"github.com/dru/dqcheck/internal/alert"
	"github.com/dru/dqcheck/internal/config"
	"github.com/dru/dqcheck/internal/runner"
	"github.com/dru/dqcheck/internal/store"
	"github.com/dru/dqcheck/internal/wizard"
)

const usage = `dqcheck - data quality check scheduler

Usage:
  dqcheck [flags]          Run the scheduler (default)
  dqcheck add [flags]      Add a new check via interactive wizard
  dqcheck run-once [flags] Run all checks once and exit

Flags:
  -config string   path to config file (default "config.toml")
  -tests string    path to test definitions directory (default "tests")
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "add" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmdAdd()
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "run-once" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmdRun(true)
		return
	}

	if len(os.Args) > 1 && (os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help") {
		fmt.Print(usage)
		return
	}

	cmdRun(false)
}

func cmdAdd() {
	configPath := flag.String("config", "config.toml", "path to config file")
	testsDir := flag.String("tests", "tests", "path to test definitions directory")
	flag.Parse()

	cfg, err := config.LoadConfigOnly(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	// Ensure tests dir exists
	if err := os.MkdirAll(*testsDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating tests directory: %v\n", err)
		os.Exit(1)
	}

	m := wizard.New(cfg, *testsDir)
	p := tea.NewProgram(m, tea.WithAltScreen())

	result, err := p.Run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if model, ok := result.(wizard.Model); ok && !model.Completed() {
		os.Exit(1)
	}
}

func cmdRun(once bool) {
	configPath := flag.String("config", "config.toml", "path to config file")
	testsDir := flag.String("tests", "tests", "path to test definitions directory")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg, err := config.Load(*configPath, *testsDir)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	slog.Info("loaded configuration",
		"connections", len(cfg.Connections),
		"checks", len(cfg.Checks),
		"results_mode", cfg.Results.Mode,
	)

	var resultsDB *sql.DB
	if cfg.Results.Mode != "local" {
		connStr, err := cfg.ConnString(cfg.Results.Connection)
		if err != nil {
			slog.Error("failed to build results connection string", "error", err)
			os.Exit(1)
		}
		resultsDB, err = sql.Open("sqlserver", connStr)
		if err != nil {
			slog.Error("failed to open results db", "error", err)
			os.Exit(1)
		}
		defer resultsDB.Close()

		if err := resultsDB.Ping(); err != nil {
			slog.Error("failed to ping results db", "error", err)
			os.Exit(1)
		}
	}

	st, err := store.New(cfg.Results.Mode, cfg.Results.LocalPath, cfg.Results.Schema, resultsDB)
	if err != nil {
		slog.Error("failed to open results store", "error", err)
		os.Exit(1)
	}
	defer st.Close()

	alerter := alert.New(cfg)
	r := runner.New(cfg, st, alerter)
	defer r.Close()

	if once {
		slog.Info("running all checks once")
		for _, check := range cfg.Checks {
			r.Run(check)
		}
		return
	}

	c := cron.New()

	for _, check := range cfg.Checks {
		check := check
		entryID, err := c.AddFunc(check.Schedule, func() {
			r.Run(check)
		})
		if err != nil {
			slog.Error("failed to schedule check",
				"check", check.Name,
				"schedule", check.Schedule,
				"error", err,
			)
			os.Exit(1)
		}
		slog.Info("scheduled check",
			"check", check.Name,
			"schedule", check.Schedule,
			"entry_id", entryID,
		)
	}

	c.Start()
	slog.Info("scheduler started, waiting for checks to fire...")

	printNextRuns(c)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	slog.Info("shutting down...")
	ctx := c.Stop()
	<-ctx.Done()
	slog.Info("all running checks completed, goodbye")
}

func printNextRuns(c *cron.Cron) {
	entries := c.Entries()
	for _, e := range entries {
		fmt.Fprintf(os.Stderr, "  next run: %s\n", e.Next.Format("2006-01-02 15:04:05"))
	}
}
