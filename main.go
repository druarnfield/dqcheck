package main

import (
	"bufio"
	"context"
	"database/sql"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	_ "github.com/microsoft/go-mssqldb"
	"github.com/robfig/cron/v3"
	"golang.org/x/term"

	"github.com/dru/dqcheck/internal/alert"
	"github.com/dru/dqcheck/internal/config"
	"github.com/dru/dqcheck/internal/runner"
	"github.com/dru/dqcheck/internal/secrets"
	"github.com/dru/dqcheck/internal/store"
	"github.com/dru/dqcheck/internal/watcher"
	"github.com/dru/dqcheck/internal/wizard"
)

//go:embed README.md
var readmeContent string

const usage = `dqcheck - data quality check scheduler

Usage:
  dqcheck [flags]          Run the scheduler (default)
  dqcheck add [flags]      Add a new check via interactive wizard
  dqcheck run-once [flags] Run all checks once and exit
  dqcheck secrets <action> Manage encrypted secrets file
  dqcheck readme           View the README in the terminal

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

func main() {
	if len(os.Args) > 1 && os.Args[1] == "add" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmdAdd()
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "secrets" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmdSecrets()
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "readme" {
		cmdReadme()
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

		// Read value from stdin: single line if interactive, full read if piped
		var val string
		if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(os.Stderr, "Enter value: ")
			scanner := bufio.NewScanner(os.Stdin)
			if scanner.Scan() {
				val = scanner.Text()
			}
			if err := scanner.Err(); err != nil {
				fmt.Fprintf(os.Stderr, "Error reading value: %v\n", err)
				os.Exit(1)
			}
		} else {
			value, err := io.ReadAll(os.Stdin)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error reading value: %v\n", err)
				os.Exit(1)
			}
			val = strings.TrimRight(string(value), "\n\r")
		}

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

// --- readme viewer ---

var (
	readmeHeaderStyle = lipgloss.NewStyle().Bold(true).Background(lipgloss.Color("62")).Foreground(lipgloss.Color("230")).Padding(0, 1)
	readmeFooterStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
)

type readmeModel struct {
	viewport viewport.Model
	content  string
	ready    bool
}

func cmdReadme() {
	p := tea.NewProgram(readmeModel{content: readmeContent},
		tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func (m readmeModel) Init() tea.Cmd { return nil }

func (m readmeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if msg.String() == "q" || msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
	case tea.WindowSizeMsg:
		headerHeight := 1
		footerHeight := 1

		renderer, _ := glamour.NewTermRenderer(
			glamour.WithAutoStyle(),
			glamour.WithWordWrap(msg.Width),
		)
		rendered, _ := renderer.Render(m.content)

		if !m.ready {
			m.viewport = viewport.New(msg.Width, msg.Height-headerHeight-footerHeight)
			m.viewport.YPosition = headerHeight
			m.viewport.MouseWheelEnabled = true
			m.viewport.MouseWheelDelta = 3
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = msg.Height - headerHeight - footerHeight
		}
		m.viewport.SetContent(rendered)
	}

	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m readmeModel) View() string {
	if !m.ready {
		return "\n  Loading..."
	}
	header := readmeHeaderStyle.Render(" dqcheck README ")
	footer := readmeFooterStyle.Render(fmt.Sprintf(" %3.f%% · q to quit ", m.viewport.ScrollPercent()*100))
	return header + "\n" + m.viewport.View() + "\n" + footer
}

func cmdRun(once bool) {
	configPath := flag.String("config", "config.toml", "path to config file")
	testsDir := flag.String("tests", "tests", "path to test definitions directory")
	secretsPath := flag.String("secrets", "secrets.enc", "path to encrypted secrets file")
	watchPoll := flag.Bool("watch-poll", false, "use polling instead of fsnotify for file watching")
	pollInterval := flag.Duration("poll-interval", 30*time.Second, "polling interval for file watching (only with -watch-poll)")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg, err := config.Load(*configPath, *testsDir)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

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

	slog.Info("loaded configuration",
		"connections", len(cfg.Connections),
		"checks", len(cfg.Checks),
		"results_mode", cfg.Results.Mode,
	)

	var resultsDB *sql.DB
	if cfg.Results.Mode != "local" {
		connStr, err := cfg.ConnString(cfg.Results.Connection, sec)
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

	if cfg.Prometheus.Enabled {
		ps, err := store.NewPrometheus(cfg.Prometheus.Port)
		if err != nil {
			slog.Error("failed to start prometheus metrics server", "error", err)
			os.Exit(1)
		}
		st = store.NewMultiStore(st, ps)
	}
	defer st.Close()

	alerter := alert.New(cfg, sec["smtp.pass"])
	r := runner.New(cfg, st, alerter, sec)
	defer r.Close()

	if once {
		slog.Info("running all checks once")
		for _, check := range cfg.Checks {
			r.Run(check)
		}
		return
	}

	// Retention cleanup
	var cleanupTicker *time.Ticker
	var cleanupChan <-chan time.Time
	retention, _ := config.ParseRetention(cfg.Results.RetentionPolicy)
	if retention > 0 {
		go runCleanup(st, retention)
		cleanupTicker = time.NewTicker(1 * time.Hour)
		cleanupChan = cleanupTicker.C
		defer cleanupTicker.Stop()
		slog.Info("retention policy active", "policy", cfg.Results.RetentionPolicy, "duration", retention)
	}

	// Start the cron scheduler
	c := startCron(cfg.Checks, r)

	// Start file watcher
	var watchOpts []watcher.Option
	if *watchPoll {
		watchOpts = append(watchOpts, watcher.WithMode("poll"))
	}
	watchOpts = append(watchOpts, watcher.WithPollInterval(*pollInterval))

	w := watcher.New(*testsDir, watchOpts...)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := w.Start(ctx); err != nil {
		slog.Error("failed to start file watcher", "error", err)
		os.Exit(1)
	}
	defer w.Close()

	slog.Info("file watcher started", "dir", *testsDir, "mode", watchMode(*watchPoll))

	// Signal channels
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	for {
		select {
		case <-cleanupChan:
			go runCleanup(st, retention)
		case <-w.Changes():
			c = reload(c, r, cfg, *testsDir)
		case s := <-sig:
			if s == syscall.SIGHUP {
				slog.Info("received SIGHUP, reloading checks")
				c = reload(c, r, cfg, *testsDir)
				continue
			}
			slog.Info("shutting down...")
			cancel()
			drainCtx := c.Stop()
			<-drainCtx.Done()
			slog.Info("all running checks completed, goodbye")
			return
		}
	}
}

func watchMode(poll bool) string {
	if poll {
		return "poll"
	}
	return "fsnotify"
}

func startCron(checks []config.Check, r *runner.Runner) *cron.Cron {
	c := cron.New()
	for _, check := range checks {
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
			continue
		}
		slog.Info("scheduled check",
			"check", check.Name,
			"schedule", check.Schedule,
			"entry_id", entryID,
		)
	}
	c.Start()
	printNextRuns(c)
	return c
}

func reload(c *cron.Cron, r *runner.Runner, cfg *config.Config, testsDir string) *cron.Cron {
	newChecks, err := config.LoadChecks(testsDir, cfg.DefaultConnection)
	if err != nil {
		slog.Error("reload failed, keeping current schedule", "error", err)
		return c
	}

	added, removed, modified := config.DiffChecks(cfg.Checks, newChecks)
	if len(added) == 0 && len(removed) == 0 && len(modified) == 0 {
		slog.Info("reload: no changes detected")
		return c
	}

	slog.Info("reloading checks",
		"added", len(added),
		"removed", len(removed),
		"modified", len(modified),
	)
	for _, name := range added {
		slog.Info("  + added", "check", name)
	}
	for _, name := range removed {
		slog.Info("  - removed", "check", name)
	}
	for _, name := range modified {
		slog.Info("  ~ modified", "check", name)
	}

	// Drain the old cron
	drainCtx := c.Stop()
	<-drainCtx.Done()

	// Safe to mutate: the old cron is fully drained, so no goroutines
	// are reading cfg.Checks. The runner only accesses cfg.Connections.
	cfg.Checks = newChecks

	if len(newChecks) == 0 {
		slog.Warn("reload: no checks defined, scheduler idle")
	}

	return startCron(newChecks, r)
}

func runCleanup(st store.Store, retention time.Duration) {
	cutoff := time.Now().Add(-retention)
	n, err := st.DeleteBefore(cutoff)
	if err != nil {
		slog.Error("retention cleanup failed", "error", err)
		return
	}
	if n > 0 {
		slog.Info("retention cleanup", "deleted", n, "older_than", cutoff.Format(time.RFC3339))
	}
}

func printNextRuns(c *cron.Cron) {
	entries := c.Entries()
	for _, e := range entries {
		fmt.Fprintf(os.Stderr, "  next run: %s\n", e.Next.Format("2006-01-02 15:04:05"))
	}
}
