package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

type Destination struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	URL       string   `json:"url"`
	URLEnv    string   `json:"url_env"`
	SecretEnv string   `json:"secret_env"`
	SMTPHost  string   `json:"smtp_host"`
	SMTPPort  int      `json:"smtp_port"`
	SMTPUser  string   `json:"smtp_user"`
	From      string   `json:"from"`
	To        []string `json:"to"`
	ChatID    string   `json:"chat_id"`
}

func (d Destination) Validate() error {
	if d.Name == "" || len(d.Name) > 100 {
		return errors.New("destination name is required (max 100 bytes)")
	}
	// Only a dedicated namespace may be used as notification credentials. An
	// administrator cannot accidentally forward the database or session secrets.
	for _, reference := range []string{d.SecretEnv, d.URLEnv} {
		if reference != "" && (!strings.HasPrefix(reference, "NRA_NOTIFY_") || model.Labels(map[string]string{reference: ""}) != nil) {
			return errors.New("credential reference must start with NRA_NOTIFY_")
		}
	}
	switch d.Kind {
	case "slack":
		if d.URLEnv == "" || d.URL != "" {
			return errors.New("Slack webhook URLs are secrets; use url_env and leave url empty")
		}
	case "webhook":
		if d.URLEnv != "" {
			if d.URL != "" {
				return errors.New("set url or url_env, not both")
			}
			return nil
		}
		return config.HTTPURL(d.URL)
	case "telegram":
		if d.SecretEnv == "" || d.ChatID == "" || len(d.ChatID) > 100 {
			return errors.New("Telegram needs chat_id and secret_env")
		}
		if d.URL != "" {
			return config.HTTPURL(d.URL)
		}
	case "smtp":
		if err := model.ValidateHost(d.SMTPHost); err != nil {
			return err
		}
		if d.SMTPPort < 1 || d.SMTPPort > 65535 || len(d.To) < 1 || len(d.To) > 20 {
			return errors.New("SMTP needs a valid port and 1..20 recipients")
		}
		for _, address := range append([]string{d.From}, d.To...) {
			if _, err := mail.ParseAddress(address); err != nil || strings.ContainsAny(address, "\r\n") {
				return errors.New("invalid SMTP address")
			}
		}
	default:
		return errors.New("kind must be webhook, slack, smtp or telegram")
	}
	return nil
}

type Escalation struct {
	AfterSeconds int      `json:"after_seconds"`
	Destinations []string `json:"destinations"`
}

type Rule struct {
	Name            string            `json:"name"`
	Enabled         bool              `json:"enabled"`
	Severities      []string          `json:"severities"`
	Classifications []string          `json:"classifications"`
	Labels          map[string]string `json:"labels"`
	GroupID         string            `json:"group_id"`
	Region          string            `json:"region"`
	Destinations    []string          `json:"destinations"`
	CooldownSeconds int               `json:"cooldown_seconds"`
	Recovery        bool              `json:"recovery"`
	MaintenanceIDs  []string          `json:"maintenance_ids"`
	Escalations     []Escalation      `json:"escalations"`
}

func (r Rule) Validate() error {
	if r.Name == "" || len(r.Name) > 100 || len(r.Destinations) < 1 || len(r.Destinations) > 20 || r.CooldownSeconds < 1 || r.CooldownSeconds > 604800 || len(r.Escalations) > 5 {
		return errors.New("rule needs a name, 1..20 destinations and cooldown 1..604800s (max 5 escalations)")
	}
	for _, severity := range r.Severities {
		if severity != "info" && severity != "warning" && severity != "critical" {
			return errors.New("invalid severity")
		}
	}
	for _, step := range r.Escalations {
		if step.AfterSeconds < 1 || len(step.Destinations) < 1 || len(step.Destinations) > 20 {
			return errors.New("invalid escalation step")
		}
	}
	return model.Labels(r.Labels)
}

type Maintenance struct {
	Name     string    `json:"name"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

func (m Maintenance) Validate() error {
	if m.Name == "" || m.StartsAt.IsZero() || !m.EndsAt.After(m.StartsAt) {
		return errors.New("maintenance needs a name and an end after its start")
	}
	return nil
}

func (r Rule) Matches(severity, classification string, e correlation.Evidence) bool {
	if !r.Enabled || r.GroupID != "" && r.GroupID != e.GroupID || r.Region != "" && r.Region != e.Region {
		return false
	}
	contains := func(values []string, value string) bool {
		if len(values) == 0 {
			return true
		}
		for _, v := range values {
			if v == value {
				return true
			}
		}
		return false
	}
	if !contains(r.Severities, severity) || !contains(r.Classifications, classification) {
		return false
	}
	for key, value := range r.Labels {
		if e.Labels[key] != value {
			return false
		}
	}
	return true
}

type Message struct {
	IncidentID     string `json:"incident_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	Severity       string `json:"severity"`
	Classification string `json:"classification"`
	Summary        string `json:"summary"`
	EndpointCount  int    `json:"endpoint_count"`
	Advisory       string `json:"ai_advisory,omitempty"`
}

func (m Message) Text() string {
	text := fmt.Sprintf("[%s] %s: %s\n%s\nAffected endpoints: %d\nIncident: %s", m.Severity, m.Status, m.Title, m.Summary, m.EndpointCount, m.IncidentID)
	if m.Advisory != "" {
		text += "\nAI advisory (unverified): " + m.Advisory
	}
	return text
}

func Send(ctx context.Context, d Destination, m Message) error {
	if err := d.Validate(); err != nil {
		return err
	}
	secret := ""
	if d.SecretEnv != "" {
		secret = os.Getenv(d.SecretEnv)
		if secret == "" {
			return errors.New("notification credential environment variable is unset")
		}
	}
	if d.Kind == "smtp" {
		return sendSMTP(ctx, d, secret, m)
	}
	var payload any = m
	target := d.URL
	if d.URLEnv != "" {
		target = os.Getenv(d.URLEnv)
		if config.HTTPURL(target) != nil {
			return errors.New("notification URL environment variable is unset or invalid")
		}
	}
	switch d.Kind {
	case "slack":
		payload = map[string]string{"text": m.Text()}
	case "telegram":
		if target == "" {
			target = "https://api.telegram.org"
		}
		target = strings.TrimRight(target, "/") + "/bot" + secret + "/sendMessage"
		payload = map[string]string{"chat_id": d.ChatID, "text": m.Text()}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid notification request")
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" && d.Kind != "telegram" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("notification connection failed") // Transport errors may contain the Telegram token URL.
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("notification HTTP status %d", response.StatusCode)
	}
	if d.Kind == "telegram" {
		var result struct {
			OK bool `json:"ok"`
		}
		if err = json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&result); err != nil || !result.OK {
			return errors.New("Telegram rejected notification")
		}
	}
	return nil
}

func sendSMTP(ctx context.Context, d Destination, secret string, m Message) error {
	address := net.JoinHostPort(d.SMTPHost, strconv.Itoa(d.SMTPPort))
	connection, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return errors.New("SMTP connection failed")
	}
	defer connection.Close()
	deadline := time.Now().Add(15 * time.Second)
	if parent, ok := ctx.Deadline(); ok && parent.Before(deadline) {
		deadline = parent
	}
	connection.SetDeadline(deadline)
	client, err := smtp.NewClient(connection, d.SMTPHost)
	if err != nil {
		return errors.New("SMTP greeting failed")
	}
	defer client.Close()
	if err = client.StartTLS(&tls.Config{ServerName: d.SMTPHost, MinVersion: tls.VersionTLS12}); err != nil {
		return errors.New("SMTP STARTTLS required")
	}
	if d.SMTPUser != "" {
		if err = client.Auth(smtp.PlainAuth("", d.SMTPUser, secret, d.SMTPHost)); err != nil {
			return errors.New("SMTP authentication failed")
		}
	}
	from, _ := mail.ParseAddress(d.From)
	if err = client.Mail(from.Address); err != nil {
		return errors.New("SMTP sender rejected")
	}
	for _, address := range d.To {
		to, _ := mail.ParseAddress(address)
		if err = client.Rcpt(to.Address); err != nil {
			return errors.New("SMTP recipient rejected")
		}
	}
	writer, err := client.Data()
	if err != nil {
		return errors.New("SMTP DATA failed")
	}
	// The incident title is untrusted. Keep it in the body, away from mail headers.
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: Network reachability notification\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n", d.From, strings.Join(d.To, ", "), m.Text())
	if err != nil {
		writer.Close()
		return errors.New("SMTP body write failed")
	}
	if err = writer.Close(); err != nil {
		return errors.New("SMTP message rejected")
	}
	return client.Quit()
}
