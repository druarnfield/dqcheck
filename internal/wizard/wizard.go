package wizard

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/dru/dqcheck/internal/config"
)

const (
	stepName = iota
	stepDescription
	stepType
	stepOperator
	stepExpected
	stepConnection
	stepSeverity
	stepSchedule
	stepCustomSchedule
	stepQuery
	stepTargetFile
	stepNewFileName
	stepConfirm
)

var (
	titleStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	promptStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	successStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10"))
	previewStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
)

var schedulePresets = []struct {
	label string
	cron  string
}{
	{"Every 15 minutes", "*/15 * * * *"},
	{"Every 30 minutes", "*/30 * * * *"},
	{"Hourly", "0 * * * *"},
	{"Every 2 hours", "0 */2 * * *"},
	{"Daily at 6:00 AM", "0 6 * * *"},
	{"Daily at midnight", "0 0 * * *"},
	{"Weekdays at 7:00 AM", "0 7 * * 1-5"},
	{"Weekly (Sunday midnight)", "0 0 * * 0"},
	{"Custom...", ""},
}

type listItem struct {
	title string
	desc  string
}

func (i listItem) Title() string       { return i.title }
func (i listItem) Description() string { return i.desc }
func (i listItem) FilterValue() string { return i.title }

func newCompactDelegate() list.DefaultDelegate {
	d := list.NewDefaultDelegate()
	d.ShowDescription = false
	d.SetHeight(1)
	return d
}

type Model struct {
	step     int
	testsDir string

	nameInput     textinput.Model
	descInput     textinput.Model
	expectedInput textinput.Model
	cronInput     textinput.Model
	fileNameInput textinput.Model
	queryArea     textarea.Model

	typeList     list.Model
	operatorList list.Model
	connList     list.Model
	severityList list.Model
	scheduleList list.Model
	fileList     list.Model

	checkName  string
	checkDesc  string
	checkType  string
	operator   string
	expected   string
	connection string
	severity   string
	schedule   string
	query      string
	targetFile string

	editorUsed bool
	err        string
	done       bool
	cancelled  bool
	width      int
	height     int
}

func New(cfg *config.Config, testsDir string) Model {
	m := Model{
		step:     stepName,
		testsDir: testsDir,
	}

	m.nameInput = textinput.New()
	m.nameInput.Placeholder = "e.g. patients_missing_dob"
	m.nameInput.Focus()
	m.nameInput.CharLimit = 100
	m.nameInput.Width = 50

	m.descInput = textinput.New()
	m.descInput.Placeholder = "e.g. Patients with null or invalid date of birth"
	m.descInput.CharLimit = 200
	m.descInput.Width = 60

	m.expectedInput = textinput.New()
	m.expectedInput.Placeholder = "e.g. 100"
	m.expectedInput.CharLimit = 20
	m.expectedInput.Width = 20

	m.cronInput = textinput.New()
	m.cronInput.Placeholder = "e.g. 0 6 * * *"
	m.cronInput.CharLimit = 50
	m.cronInput.Width = 30

	m.fileNameInput = textinput.New()
	m.fileNameInput.Placeholder = "e.g. referrals"
	m.fileNameInput.CharLimit = 50
	m.fileNameInput.Width = 30

	m.queryArea = textarea.New()
	m.queryArea.Placeholder = "SELECT columns FROM table WHERE ..."
	m.queryArea.SetWidth(70)
	m.queryArea.SetHeight(8)
	m.queryArea.ShowLineNumbers = true

	delegate := newCompactDelegate()
	listHeight := 12

	m.typeList = list.New([]list.Item{
		listItem{title: "rows", desc: "0 rows = pass, any rows = failures"},
		listItem{title: "value", desc: "Compare a scalar value against a threshold"},
	}, delegate, 40, listHeight)
	m.typeList.Title = ""
	m.typeList.SetShowHelp(false)
	m.typeList.SetShowStatusBar(false)
	m.typeList.SetFilteringEnabled(false)

	m.operatorList = list.New([]list.Item{
		listItem{title: "="},
		listItem{title: "!="},
		listItem{title: ">"},
		listItem{title: "<"},
		listItem{title: ">="},
		listItem{title: "<="},
	}, delegate, 20, listHeight)
	m.operatorList.Title = ""
	m.operatorList.SetShowHelp(false)
	m.operatorList.SetShowStatusBar(false)
	m.operatorList.SetFilteringEnabled(false)

	connItems := make([]list.Item, 0, len(cfg.Connections))
	for _, name := range cfg.ConnectionNames() {
		conn := cfg.Connections[name]
		suffix := ""
		if name == cfg.DefaultConnection {
			suffix = " (default)"
		}
		connItems = append(connItems, listItem{
			title: name + suffix,
			desc:  conn.Server + "/" + conn.Database,
		})
	}
	m.connList = list.New(connItems, delegate, 50, listHeight)
	m.connList.Title = ""
	m.connList.SetShowHelp(false)
	m.connList.SetShowStatusBar(false)
	m.connList.SetFilteringEnabled(false)

	m.severityList = list.New([]list.Item{
		listItem{title: "low"},
		listItem{title: "medium"},
		listItem{title: "high"},
		listItem{title: "critical"},
	}, delegate, 20, listHeight)
	m.severityList.Title = ""
	m.severityList.SetShowHelp(false)
	m.severityList.SetShowStatusBar(false)
	m.severityList.SetFilteringEnabled(false)
	m.severityList.Select(1)

	schedItems := make([]list.Item, 0, len(schedulePresets))
	for _, p := range schedulePresets {
		desc := p.cron
		if desc == "" {
			desc = "enter a cron expression"
		}
		schedItems = append(schedItems, listItem{title: p.label, desc: desc})
	}
	m.scheduleList = list.New(schedItems, delegate, 40, listHeight)
	m.scheduleList.Title = ""
	m.scheduleList.SetShowHelp(false)
	m.scheduleList.SetShowStatusBar(false)
	m.scheduleList.SetFilteringEnabled(false)

	m.rebuildFileList()

	return m
}

func (m *Model) rebuildFileList() {
	files, _ := config.ListTestFiles(m.testsDir)
	items := make([]list.Item, 0, len(files)+1)
	for _, f := range files {
		items = append(items, listItem{title: f})
	}
	items = append(items, listItem{title: "+ Create new file..."})

	delegate := newCompactDelegate()
	m.fileList = list.New(items, delegate, 40, 12)
	m.fileList.Title = ""
	m.fileList.SetShowHelp(false)
	m.fileList.SetShowStatusBar(false)
	m.fileList.SetFilteringEnabled(false)
}

// focusStep blurs everything then focuses the input for the current step.
func (m *Model) focusStep() tea.Cmd {
	m.nameInput.Blur()
	m.descInput.Blur()
	m.expectedInput.Blur()
	m.cronInput.Blur()
	m.fileNameInput.Blur()
	m.queryArea.Blur()

	switch m.step {
	case stepName:
		return m.nameInput.Focus()
	case stepDescription:
		return m.descInput.Focus()
	case stepExpected:
		return m.expectedInput.Focus()
	case stepCustomSchedule:
		return m.cronInput.Focus()
	case stepNewFileName:
		return m.fileNameInput.Focus()
	}
	return nil
}

func (m *Model) goBack() {
	switch m.step {
	case stepDescription:
		m.step = stepName
	case stepType:
		m.step = stepDescription
	case stepOperator:
		m.step = stepType
	case stepExpected:
		m.step = stepOperator
	case stepConnection:
		if m.checkType == "value" {
			m.step = stepExpected
		} else {
			m.step = stepType
		}
	case stepSeverity:
		m.step = stepConnection
	case stepSchedule:
		m.step = stepSeverity
	case stepCustomSchedule:
		m.step = stepSchedule
	case stepQuery:
		if isPresetSchedule(m.schedule) {
			m.step = stepSchedule
		} else {
			m.step = stepCustomSchedule
		}
	case stepTargetFile:
		m.step = stepQuery
	case stepNewFileName:
		m.step = stepTargetFile
	case stepConfirm:
		m.step = stepTargetFile
	}
	m.err = ""
}

func (m Model) Init() tea.Cmd {
	return textinput.Blink
}

type editorFinishedMsg struct {
	content string
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Handle global keys and non-key messages
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case editorFinishedMsg:
		m.query = strings.TrimSpace(msg.content)
		if m.query != "" {
			m.editorUsed = true
			m.step = stepTargetFile
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			m.cancelled = true
			return m, tea.Quit
		case "esc":
			if m.queryArea.Focused() {
				m.queryArea.Blur()
				return m, nil
			}
			if m.step > stepName {
				m.goBack()
				cmd := m.focusStep()
				return m, cmd
			}
			m.cancelled = true
			return m, tea.Quit
		}
	}

	// Delegate to per-step handling.
	// All mutations happen directly on m (the local copy that we return).
	var cmd tea.Cmd

	switch m.step {

	// ── text input steps ──────────────────────────────────────────────
	case stepName:
		if isEnter(msg) {
			v := strings.TrimSpace(m.nameInput.Value())
			if v == "" {
				m.err = "this field is required"
				return m, nil
			}
			m.err = ""
			m.checkName = v
			m.step = stepDescription
			cmd = m.focusStep()
			return m, cmd
		}
		m.nameInput, cmd = m.nameInput.Update(msg)
		return m, cmd

	case stepDescription:
		if isEnter(msg) {
			v := strings.TrimSpace(m.descInput.Value())
			if v == "" {
				m.err = "this field is required"
				return m, nil
			}
			m.err = ""
			m.checkDesc = v
			m.step = stepType
			return m, nil
		}
		m.descInput, cmd = m.descInput.Update(msg)
		return m, cmd

	case stepExpected:
		if isEnter(msg) {
			v := strings.TrimSpace(m.expectedInput.Value())
			if v == "" {
				m.err = "this field is required"
				return m, nil
			}
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				m.err = "expected must be a number"
				return m, nil
			}
			m.err = ""
			m.expected = v
			m.step = stepConnection
			return m, nil
		}
		m.expectedInput, cmd = m.expectedInput.Update(msg)
		return m, cmd

	case stepCustomSchedule:
		if isEnter(msg) {
			v := strings.TrimSpace(m.cronInput.Value())
			if v == "" {
				m.err = "this field is required"
				return m, nil
			}
			m.err = ""
			m.schedule = v
			m.step = stepQuery
			return m, nil
		}
		m.cronInput, cmd = m.cronInput.Update(msg)
		return m, cmd

	case stepNewFileName:
		if isEnter(msg) {
			v := strings.TrimSpace(m.fileNameInput.Value())
			if v == "" {
				m.err = "this field is required"
				return m, nil
			}
			if !strings.HasSuffix(v, ".toml") {
				v += ".toml"
			}
			m.err = ""
			m.targetFile = v
			m.step = stepConfirm
			return m, nil
		}
		m.fileNameInput, cmd = m.fileNameInput.Update(msg)
		return m, cmd

	// ── list selection steps ──────────────────────────────────────────
	case stepType:
		if isEnter(msg) {
			if item, ok := m.typeList.SelectedItem().(listItem); ok {
				m.checkType = item.title
				if m.checkType == "value" {
					m.step = stepOperator
				} else {
					m.step = stepConnection
				}
				return m, nil
			}
		}
		m.typeList, cmd = m.typeList.Update(msg)
		return m, cmd

	case stepOperator:
		if isEnter(msg) {
			if item, ok := m.operatorList.SelectedItem().(listItem); ok {
				m.operator = item.title
				m.step = stepExpected
				cmd = m.focusStep()
				return m, cmd
			}
		}
		m.operatorList, cmd = m.operatorList.Update(msg)
		return m, cmd

	case stepConnection:
		if isEnter(msg) {
			if item, ok := m.connList.SelectedItem().(listItem); ok {
				m.connection = strings.TrimSuffix(item.title, " (default)")
				m.step = stepSeverity
				return m, nil
			}
		}
		m.connList, cmd = m.connList.Update(msg)
		return m, cmd

	case stepSeverity:
		if isEnter(msg) {
			if item, ok := m.severityList.SelectedItem().(listItem); ok {
				m.severity = item.title
				m.step = stepSchedule
				return m, nil
			}
		}
		m.severityList, cmd = m.severityList.Update(msg)
		return m, cmd

	case stepSchedule:
		if isEnter(msg) {
			idx := m.scheduleList.Index()
			preset := schedulePresets[idx]
			if preset.cron == "" {
				m.step = stepCustomSchedule
				cmd = m.focusStep()
				return m, cmd
			}
			m.schedule = preset.cron
			m.step = stepQuery
			return m, nil
		}
		m.scheduleList, cmd = m.scheduleList.Update(msg)
		return m, cmd

	case stepTargetFile:
		if isEnter(msg) {
			if item, ok := m.fileList.SelectedItem().(listItem); ok {
				if strings.HasPrefix(item.title, "+") {
					m.step = stepNewFileName
					cmd = m.focusStep()
					return m, cmd
				}
				m.targetFile = item.title
				m.step = stepConfirm
				return m, nil
			}
		}
		m.fileList, cmd = m.fileList.Update(msg)
		return m, cmd

	// ── query step ───────────────────────────────────────────────────
	case stepQuery:
		if m.queryArea.Focused() {
			if isKeyString(msg, "ctrl+d") {
				m.query = strings.TrimSpace(m.queryArea.Value())
				if m.query == "" {
					m.err = "query is required"
					return m, nil
				}
				m.err = ""
				m.queryArea.Blur()
				m.step = stepTargetFile
				return m, nil
			}
			m.queryArea, cmd = m.queryArea.Update(msg)
			return m, cmd
		}
		// Not focused — waiting for user to pick editor or inline
		if isKeyString(msg, "e") {
			return m, openEditor()
		}
		if isEnter(msg) {
			cmd = m.queryArea.Focus()
			return m, cmd
		}
		return m, nil

	// ── confirm step ─────────────────────────────────────────────────
	case stepConfirm:
		if isKeyString(msg, "y") || isKeyString(msg, "Y") || isEnter(msg) {
			if err := m.writeCheck(); err != nil {
				m.err = err.Error()
				return m, nil
			}
			m.done = true
			return m, tea.Quit
		}
		if isKeyString(msg, "n") || isKeyString(msg, "N") {
			m.cancelled = true
			return m, tea.Quit
		}
		return m, nil
	}

	return m, nil
}

// ── helpers ──────────────────────────────────────────────────────────

func isEnter(msg tea.Msg) bool {
	key, ok := msg.(tea.KeyMsg)
	return ok && key.Type == tea.KeyEnter
}

func isKeyString(msg tea.Msg, s string) bool {
	key, ok := msg.(tea.KeyMsg)
	return ok && key.String() == s
}

func isPresetSchedule(s string) bool {
	for _, p := range schedulePresets {
		if p.cron == s {
			return true
		}
	}
	return false
}

func openEditor() tea.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		for _, e := range []string{"nvim", "vim", "vi", "notepad"} {
			if _, err := exec.LookPath(e); err == nil {
				editor = e
				break
			}
		}
	}
	if editor == "" {
		return func() tea.Msg { return editorFinishedMsg{} }
	}

	tmpFile, err := os.CreateTemp("", "dqcheck-*.sql")
	if err != nil {
		return func() tea.Msg { return editorFinishedMsg{} }
	}

	header := "-- Write your data quality check query below.\n-- For 'rows' checks: any rows returned are failures.\n-- For 'value' checks: query should return a single scalar value.\n\n"
	tmpFile.WriteString(header)
	tmpFile.Close()

	c := exec.Command(editor, tmpFile.Name())
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr

	return tea.ExecProcess(c, func(err error) tea.Msg {
		content := ""
		if err == nil {
			if data, readErr := os.ReadFile(tmpFile.Name()); readErr == nil {
				var lines []string
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(strings.TrimSpace(line), "--") {
						lines = append(lines, line)
					}
				}
				content = strings.TrimSpace(strings.Join(lines, "\n"))
			}
		}
		os.Remove(tmpFile.Name())
		return editorFinishedMsg{content: content}
	})
}

// ── view ─────────────────────────────────────────────────────────────

func (m Model) View() string {
	if m.done {
		path := filepath.Join(m.testsDir, m.targetFile)
		return successStyle.Render("✓ Check added to "+path) + "\n"
	}
	if m.cancelled {
		return "Cancelled.\n"
	}

	var b strings.Builder
	b.WriteString(titleStyle.Render("  Add Data Quality Check") + "\n\n")
	b.WriteString(m.breadcrumb())

	switch m.step {
	case stepName:
		b.WriteString(promptStyle.Render("Check name:") + "\n")
		b.WriteString(m.nameInput.View() + "\n")
	case stepDescription:
		b.WriteString(promptStyle.Render("Description:") + "\n")
		b.WriteString(m.descInput.View() + "\n")
	case stepType:
		b.WriteString(promptStyle.Render("Check type:") + "\n")
		b.WriteString(m.typeList.View() + "\n")
	case stepOperator:
		b.WriteString(promptStyle.Render("Comparison operator:") + "\n")
		b.WriteString(m.operatorList.View() + "\n")
	case stepExpected:
		b.WriteString(promptStyle.Render("Expected value:") + "\n")
		b.WriteString(m.expectedInput.View() + "\n")
	case stepConnection:
		b.WriteString(promptStyle.Render("Connection:") + "\n")
		b.WriteString(m.connList.View() + "\n")
	case stepSeverity:
		b.WriteString(promptStyle.Render("Severity:") + "\n")
		b.WriteString(m.severityList.View() + "\n")
	case stepSchedule:
		b.WriteString(promptStyle.Render("Schedule:") + "\n")
		b.WriteString(m.scheduleList.View() + "\n")
	case stepCustomSchedule:
		b.WriteString(promptStyle.Render("Cron expression:") + "\n")
		b.WriteString(m.cronInput.View() + "\n")
	case stepQuery:
		b.WriteString(promptStyle.Render("SQL Query:") + "\n")
		if m.queryArea.Focused() {
			b.WriteString(m.queryArea.View() + "\n")
			b.WriteString(promptStyle.Render("  ctrl+d to submit") + "\n")
		} else {
			b.WriteString(promptStyle.Render("  Press [e] to open in $EDITOR, or [enter] for inline editor") + "\n")
		}
	case stepTargetFile:
		b.WriteString(promptStyle.Render("Save to file:") + "\n")
		b.WriteString(m.fileList.View() + "\n")
	case stepNewFileName:
		b.WriteString(promptStyle.Render("New file name (.toml added automatically):") + "\n")
		b.WriteString(m.fileNameInput.View() + "\n")
	case stepConfirm:
		b.WriteString(promptStyle.Render("Preview:") + "\n\n")
		b.WriteString(previewStyle.Render(m.buildTOML()) + "\n\n")
		path := filepath.Join(m.testsDir, m.targetFile)
		b.WriteString(promptStyle.Render(fmt.Sprintf("Append to %s? [Y/n]", path)) + "\n")
	}

	if m.err != "" {
		b.WriteString("\n" + errorStyle.Render("  ✗ "+m.err) + "\n")
	}
	if m.step != stepConfirm {
		b.WriteString("\n" + promptStyle.Render("  esc to go back • ctrl+c to quit") + "\n")
	}

	return b.String()
}

func (m Model) breadcrumb() string {
	var parts []string
	if m.checkName != "" && m.step > stepName {
		parts = append(parts, "name: "+m.checkName)
	}
	if m.checkDesc != "" && m.step > stepDescription {
		parts = append(parts, "desc: "+truncate(m.checkDesc, 30))
	}
	if m.checkType != "" && m.step > stepType {
		parts = append(parts, "type: "+m.checkType)
	}
	if m.checkType == "value" && m.operator != "" && m.step > stepOperator {
		parts = append(parts, "op: "+m.operator+" "+m.expected)
	}
	if m.connection != "" && m.step > stepConnection {
		parts = append(parts, "conn: "+m.connection)
	}
	if m.severity != "" && m.step > stepSeverity {
		parts = append(parts, "severity: "+m.severity)
	}
	if m.schedule != "" && m.step > stepSchedule {
		parts = append(parts, "schedule: "+m.schedule)
	}
	if len(parts) == 0 {
		return ""
	}
	return promptStyle.Render("  "+strings.Join(parts, " │ ")) + "\n\n"
}

func (m Model) buildTOML() string {
	var b strings.Builder
	b.WriteString("[[check]]\n")
	b.WriteString(fmt.Sprintf("name = %q\n", m.checkName))
	if m.checkDesc != "" {
		b.WriteString(fmt.Sprintf("description = %q\n", m.checkDesc))
	}
	b.WriteString(fmt.Sprintf("type = %q\n", m.checkType))
	b.WriteString(fmt.Sprintf("schedule = %q\n", m.schedule))
	b.WriteString(fmt.Sprintf("connection = %q\n", m.connection))
	b.WriteString(fmt.Sprintf("severity = %q\n", m.severity))
	if m.checkType == "value" {
		b.WriteString(fmt.Sprintf("operator = %q\n", m.operator))
		b.WriteString(fmt.Sprintf("expected = %s\n", m.expected))
	}
	b.WriteString(fmt.Sprintf("query = \"\"\"\n%s\n\"\"\"\n", m.query))
	return b.String()
}

func (m Model) writeCheck() error {
	path := filepath.Join(m.testsDir, m.targetFile)
	content := ""
	if data, err := os.ReadFile(path); err == nil {
		existing := strings.TrimRight(string(data), "\n")
		content = existing + "\n\n"
	}
	content += m.buildTOML()
	return os.WriteFile(path, []byte(content), 0644)
}

func (m Model) Completed() bool {
	return m.done
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}
