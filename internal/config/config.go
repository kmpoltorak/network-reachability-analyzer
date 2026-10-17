package config

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Listen             string `yaml:"listen" json:"listen"`
	DatabaseURL        string `yaml:"-" json:"-"`
	AdminUser          string `yaml:"admin_user" json:"admin_user"`
	AdminPassword      string `yaml:"-" json:"-"`
	SecureCookies      bool   `yaml:"secure_cookies" json:"secure_cookies"`
	TLSCert            string `yaml:"tls_cert" json:"tls_cert"`
	TLSKey             string `yaml:"tls_key" json:"-"`
	BatchSize          int    `yaml:"batch_size" json:"batch_size"`
	AgentDeadSeconds   int    `yaml:"agent_dead_seconds" json:"agent_dead_seconds"`
	LeaseSeconds       int    `yaml:"lease_seconds" json:"lease_seconds"`
	MaxPending         int    `yaml:"max_pending" json:"max_pending"`
	RawRetentionHours  int    `yaml:"raw_retention_hours" json:"raw_retention_hours"`
	HistoryDays        int    `yaml:"history_days" json:"history_days"`
	CorrelationSeconds int    `yaml:"correlation_seconds" json:"correlation_seconds"`
	FailureThreshold   int    `yaml:"failure_threshold" json:"failure_threshold"`
	SharedThreshold    int    `yaml:"shared_threshold" json:"shared_threshold"`
	LLM                LLM    `yaml:"llm" json:"llm"`
}

type LLM struct {
	Enabled              bool    `yaml:"enabled" json:"enabled"`
	Provider             string  `yaml:"provider" json:"provider"`
	BaseURL              string  `yaml:"base_url" json:"base_url"`
	Model                string  `yaml:"model" json:"model"`
	APIKey               string  `yaml:"-" json:"-"`
	TimeoutSeconds       int     `yaml:"timeout_seconds" json:"timeout_seconds"`
	Concurrency          int     `yaml:"concurrency" json:"concurrency"`
	InputTokens          int     `yaml:"input_tokens" json:"input_tokens"`
	OutputTokens         int     `yaml:"output_tokens" json:"output_tokens"`
	Retries              int     `yaml:"retries" json:"retries"`
	CooldownSeconds      int     `yaml:"cooldown_seconds" json:"cooldown_seconds"`
	DailyRequests        int     `yaml:"daily_requests" json:"daily_requests"`
	DailyTokens          int     `yaml:"daily_tokens" json:"daily_tokens"`
	DailyCost            float64 `yaml:"daily_cost" json:"daily_cost"`
	CostPerMillionInput  float64 `yaml:"cost_per_million_input" json:"cost_per_million_input"`
	CostPerMillionOutput float64 `yaml:"cost_per_million_output" json:"cost_per_million_output"`
	Redact               bool    `yaml:"redact" json:"redact"`
}

func Defaults() Config {
	return Config{
		Listen:             "127.0.0.1:8080",
		AdminUser:          "admin",
		SecureCookies:      true,
		BatchSize:          100,
		AgentDeadSeconds:   90,
		LeaseSeconds:       120,
		MaxPending:         10000,
		HistoryDays:        30,
		CorrelationSeconds: 1800,
		FailureThreshold:   1,
		SharedThreshold:    3,
		LLM: LLM{
			Provider:        "compatible",
			TimeoutSeconds:  30,
			Concurrency:     2,
			InputTokens:     4096,
			OutputTokens:    1024,
			Retries:         2,
			CooldownSeconds: 300,
			DailyRequests:   100,
			DailyTokens:     500000,
			Redact:          true,
		},
	}
}

func ReadYAML(path string, dst any) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := yaml.NewDecoder(io.LimitReader(f, 1<<20))
	d.KnownFields(true)
	if err = d.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err = d.Decode(&extra); err != io.EOF {
		return errors.New("configuration must contain one YAML document")
	}
	return nil
}

func Load(path string) (Config, error) {
	c := Defaults()
	if err := ReadYAML(path, &c); err != nil {
		return c, err
	}
	return FromEnvironment(c)
}

// FromEnvironment is also used after loading saved settings. Secrets can only
// come from the process environment and environment overrides always win.
func FromEnvironment(c Config) (Config, error) {
	stringsFromEnv := map[string]*string{
		"LISTEN":         &c.Listen,
		"DATABASE_URL":   &c.DatabaseURL,
		"ADMIN_USER":     &c.AdminUser,
		"ADMIN_PASSWORD": &c.AdminPassword,
		"TLS_CERT":       &c.TLSCert,
		"TLS_KEY":        &c.TLSKey,
		"LLM_BASE_URL":   &c.LLM.BaseURL,
		"LLM_MODEL":      &c.LLM.Model,
		"LLM_API_KEY":    &c.LLM.APIKey,
		"LLM_PROVIDER":   &c.LLM.Provider,
	}
	for key, dst := range stringsFromEnv {
		if v, ok := os.LookupEnv("NRA_" + key); ok {
			*dst = v
		}
	}
	boolsFromEnv := map[string]*bool{
		"SECURE_COOKIES": &c.SecureCookies,
		"LLM_ENABLED":    &c.LLM.Enabled,
		"LLM_REDACT":     &c.LLM.Redact,
	}
	for key, dst := range boolsFromEnv {
		if v, ok := os.LookupEnv("NRA_" + key); ok {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return c, fmt.Errorf("invalid NRA_%s", key)
			}
			*dst = b
		}
	}
	integersFromEnv := map[string]*int{
		"BATCH_SIZE":           &c.BatchSize,
		"AGENT_DEAD_SECONDS":   &c.AgentDeadSeconds,
		"LEASE_SECONDS":        &c.LeaseSeconds,
		"MAX_PENDING":          &c.MaxPending,
		"RAW_RETENTION_HOURS":  &c.RawRetentionHours,
		"HISTORY_DAYS":         &c.HistoryDays,
		"CORRELATION_SECONDS":  &c.CorrelationSeconds,
		"FAILURE_THRESHOLD":    &c.FailureThreshold,
		"SHARED_THRESHOLD":     &c.SharedThreshold,
		"LLM_TIMEOUT_SECONDS":  &c.LLM.TimeoutSeconds,
		"LLM_CONCURRENCY":      &c.LLM.Concurrency,
		"LLM_INPUT_TOKENS":     &c.LLM.InputTokens,
		"LLM_OUTPUT_TOKENS":    &c.LLM.OutputTokens,
		"LLM_RETRIES":          &c.LLM.Retries,
		"LLM_COOLDOWN_SECONDS": &c.LLM.CooldownSeconds,
		"LLM_DAILY_REQUESTS":   &c.LLM.DailyRequests,
		"LLM_DAILY_TOKENS":     &c.LLM.DailyTokens,
	}
	for key, dst := range integersFromEnv {
		if value, ok := os.LookupEnv("NRA_" + key); ok {
			n, err := strconv.Atoi(value)
			if err != nil {
				return c, fmt.Errorf("invalid NRA_%s", key)
			}
			*dst = n
		}
	}
	floatsFromEnv := map[string]*float64{
		"LLM_DAILY_COST":              &c.LLM.DailyCost,
		"LLM_COST_PER_MILLION_INPUT":  &c.LLM.CostPerMillionInput,
		"LLM_COST_PER_MILLION_OUTPUT": &c.LLM.CostPerMillionOutput,
	}
	for key, dst := range floatsFromEnv {
		if value, ok := os.LookupEnv("NRA_" + key); ok {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return c, fmt.Errorf("invalid NRA_%s", key)
			}
			*dst = n
		}
	}
	return c, c.Validate()
}

func HTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("expected http(s) URL without credentials, fragment or query")
	}
	return nil
}

func (c Config) Validate() error {
	if c.DatabaseURL == "" {
		return errors.New("NRA_DATABASE_URL is required")
	}
	if c.AdminUser == "" || len(c.AdminPassword) < 12 || len(c.AdminPassword) > 72 {
		return errors.New("NRA_ADMIN_PASSWORD must contain 12..72 bytes")
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return errors.New("both TLS cert and key are required")
	}
	if c.BatchSize < 1 || c.BatchSize > 1000 || c.MaxPending < c.BatchSize || c.MaxPending > 1000000 {
		return errors.New("batch size must be 1..1000; max_pending must cover the batch and be <=1000000")
	}
	if c.AgentDeadSeconds < 15 || c.AgentDeadSeconds > 3600 || c.LeaseSeconds < 65 || c.LeaseSeconds > 600 {
		return errors.New("agent health timeout must be 15..3600s; lease must be 65..600s")
	}
	if c.HistoryDays < 1 || c.HistoryDays > 3650 || c.RawRetentionHours < 0 || c.RawRetentionHours > 8760 {
		return errors.New("invalid retention limits")
	}
	if c.CorrelationSeconds < 60 || c.CorrelationSeconds > 2592000 || c.FailureThreshold < 1 || c.SharedThreshold < 2 {
		return errors.New("invalid correlation window or thresholds")
	}
	if c.LLM.Enabled {
		l := c.LLM
		if l.Provider != "compatible" && l.Provider != "ollama" {
			return errors.New("LLM provider must be compatible or ollama")
		}
		if err := HTTPURL(l.BaseURL); err != nil {
			return err
		}
		if strings.TrimSpace(l.Model) == "" || l.TimeoutSeconds < 1 || l.TimeoutSeconds > 300 {
			return errors.New("LLM model required; timeout must be 1..300s")
		}
		if l.Concurrency < 1 || l.Concurrency > 16 || l.Retries < 0 || l.Retries > 5 || l.CooldownSeconds < 1 {
			return errors.New("invalid LLM concurrency, retries or cooldown")
		}
		if l.InputTokens < 256 || l.InputTokens > 100000 || l.OutputTokens < 64 || l.OutputTokens > 16000 {
			return errors.New("invalid LLM token budgets")
		}
		if l.DailyRequests < 1 || l.DailyTokens < l.OutputTokens {
			return errors.New("invalid LLM daily usage limits")
		}
		for _, cost := range []float64{l.DailyCost, l.CostPerMillionInput, l.CostPerMillionOutput} {
			if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
				return errors.New("LLM estimated costs must be finite and nonnegative")
			}
		}
	}
	return nil
}
