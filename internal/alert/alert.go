package alert

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/smtp"
	"strings"

	"github.com/dru/dqcheck/internal/config"
	"github.com/dru/dqcheck/internal/store"
)

// Alerter sends notifications for check results.
type Alerter struct {
	cfg      *config.Config
	mode     string // "log", "email", "both"
	smtpPass string
}

// New creates an Alerter from the config.
func New(cfg *config.Config, smtpPass string) *Alerter {
	return &Alerter{
		cfg:      cfg,
		mode:     cfg.Alerting.Mode,
		smtpPass: smtpPass,
	}
}

// Alert is called after a check completes with a non-pass status.
// It resolves the distribution hierarchy and sends notifications.
func (a *Alerter) Alert(check config.Check, result *store.Result) {
	if result.Status == "pass" {
		return
	}

	// Determine which distribution hierarchy to use
	distName := check.Distribution
	if distName == "" {
		distName = a.cfg.Alerting.DefaultDistribution
	}

	if a.mode == "email" || a.mode == "both" {
		a.sendEmail(distName, check, result)
	}
	// "log" mode is handled by the runner's existing slog calls
}

func (a *Alerter) sendEmail(distName string, check config.Check, result *store.Result) {
	if distName == "" {
		slog.Debug("no distribution configured, skipping email", "check", check.Name)
		return
	}

	dist, ok := a.cfg.Distributions[distName]
	if !ok {
		slog.Warn("distribution not found, skipping email",
			"distribution", distName,
			"check", check.Name,
		)
		return
	}

	recipients := dist.Recipients.RecipientsFor(result.Severity)
	if len(recipients) == 0 {
		slog.Debug("no recipients for severity level, skipping email",
			"distribution", distName,
			"severity", result.Severity,
			"check", check.Name,
		)
		return
	}

	subject := a.buildSubject(check, result)
	body := a.buildBody(check, result)

	if err := a.send(recipients, subject, body); err != nil {
		slog.Error("failed to send alert email",
			"check", check.Name,
			"distribution", distName,
			"recipients", recipients,
			"error", err,
		)
		return
	}

	slog.Info("alert email sent",
		"check", check.Name,
		"distribution", distName,
		"severity", result.Severity,
		"recipients", len(recipients),
	)
}

func (a *Alerter) buildSubject(check config.Check, result *store.Result) string {
	icon := "⚠️"
	if result.Severity == "critical" {
		icon = "🚨"
	}
	if result.Status == "error" {
		icon = "❌"
	}

	return fmt.Sprintf("%s [%s] DQ Check Failed: %s", icon, strings.ToUpper(result.Severity), check.Name)
}

func (a *Alerter) buildBody(check config.Check, result *store.Result) string {
	var b strings.Builder

	b.WriteString(`<html><body style="font-family: -apple-system, Arial, sans-serif; color: #333;">`)

	// Header
	color := "#e67e22" // orange for high
	switch result.Severity {
	case "critical":
		color = "#e74c3c"
	case "medium":
		color = "#f39c12"
	case "low":
		color = "#3498db"
	}

	b.WriteString(fmt.Sprintf(`<h2 style="color: %s;">Data Quality Check Failed</h2>`, color))

	// Summary table
	b.WriteString(`<table style="border-collapse: collapse; margin-bottom: 16px;">`)
	summaryRow := func(label, value string) {
		b.WriteString(fmt.Sprintf(
			`<tr><td style="padding: 4px 12px 4px 0; font-weight: bold; white-space: nowrap;">%s</td>`+
				`<td style="padding: 4px 0;">%s</td></tr>`,
			label, value))
	}
	summaryRow("Check", check.Name)
	if check.Description != "" {
		summaryRow("Description", check.Description)
	}
	summaryRow("Status", result.Status)
	summaryRow("Severity", strings.ToUpper(result.Severity))
	summaryRow("Type", check.Type)
	summaryRow("Connection", check.Connection)
	summaryRow("Run At", result.RunAt.Format("2006-01-02 15:04:05"))
	summaryRow("Duration", fmt.Sprintf("%dms", result.DurationMs))

	if result.Status == "error" {
		summaryRow("Error", result.Message)
	}

	if check.Type == "value" && result.Value != nil {
		summaryRow("Actual Value", fmt.Sprintf("%v", *result.Value))
		summaryRow("Expected", fmt.Sprintf("%s %v", check.Operator, check.Expected))
	}

	if check.Type == "rows" && result.RowCount > 0 {
		summaryRow("Error Rows", fmt.Sprintf("%d", result.RowCount))
	}

	b.WriteString(`</table>`)

	// Error rows table (for row checks, show first 50)
	if check.Type == "rows" && result.ErrorRows != "" {
		b.WriteString(buildErrorRowsTable(result.ErrorRows, 50))
	}

	b.WriteString(`<hr style="border: none; border-top: 1px solid #eee; margin: 16px 0;">`)
	b.WriteString(`<p style="color: #999; font-size: 12px;">Sent by dqcheck</p>`)
	b.WriteString(`</body></html>`)

	return b.String()
}

func buildErrorRowsTable(errorRowsJSON string, maxRows int) string {
	var rows []map[string]any
	if err := json.Unmarshal([]byte(errorRowsJSON), &rows); err != nil || len(rows) == 0 {
		return ""
	}

	// Get column order from first row
	var cols []string
	for col := range rows[0] {
		cols = append(cols, col)
	}

	var b strings.Builder
	b.WriteString(`<h3>Error Rows</h3>`)
	b.WriteString(`<table style="border-collapse: collapse; font-size: 13px; width: 100%;">`)

	// Header
	b.WriteString(`<tr>`)
	for _, col := range cols {
		b.WriteString(fmt.Sprintf(
			`<th style="border: 1px solid #ddd; padding: 6px 8px; background: #f5f5f5; text-align: left;">%s</th>`, col))
	}
	b.WriteString(`</tr>`)

	// Rows (capped)
	display := rows
	if len(display) > maxRows {
		display = display[:maxRows]
	}
	for _, row := range display {
		b.WriteString(`<tr>`)
		for _, col := range cols {
			val := fmt.Sprintf("%v", row[col])
			if row[col] == nil {
				val = "<i>NULL</i>"
			}
			b.WriteString(fmt.Sprintf(
				`<td style="border: 1px solid #ddd; padding: 4px 8px;">%s</td>`, val))
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</table>`)

	if len(rows) > maxRows {
		b.WriteString(fmt.Sprintf(
			`<p style="color: #999;">Showing %d of %d error rows.</p>`, maxRows, len(rows)))
	}

	return b.String()
}

func (a *Alerter) send(recipients []string, subject, htmlBody string) error {
	smtp_cfg := a.cfg.Alerting.SMTP
	if smtp_cfg.Host == "" {
		return fmt.Errorf("SMTP host not configured")
	}

	addr := fmt.Sprintf("%s:%d", smtp_cfg.Host, smtp_cfg.Port)

	headers := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=\"UTF-8\"\r\n\r\n",
		smtp_cfg.From,
		strings.Join(recipients, ", "),
		subject,
	)
	msg := []byte(headers + htmlBody)

	// Determine auth
	var auth smtp.Auth
	if smtp_cfg.User != "" {
		auth = smtp.PlainAuth("", smtp_cfg.User, a.smtpPass, smtp_cfg.Host)
	}

	return smtp.SendMail(addr, auth, smtp_cfg.From, recipients, msg)
}
