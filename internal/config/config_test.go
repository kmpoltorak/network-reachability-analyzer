package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigurationValidationAndSecretExclusion(t *testing.T) {
	t.Setenv("NRA_DATABASE_URL", "postgres://example.com/test")
	t.Setenv("NRA_ADMIN_PASSWORD", "test-bootstrap-password")
	t.Setenv("NRA_LLM_API_KEY", "not-for-the-browser")
	t.Setenv("NRA_BATCH_SIZE", "250")
	c, err := Load("")
	if err != nil || c.BatchSize != 250 {
		t.Fatalf("environment overrides: %+v, %v", c, err)
	}
	encoded, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{c.DatabaseURL, c.AdminPassword, c.LLM.APIKey} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("secret included in public settings")
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err = os.WriteFile(path, []byte("unknown_setting: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(path); err == nil {
		t.Fatal("unknown configuration accepted")
	}
	t.Setenv("NRA_BATCH_SIZE", "0")
	if _, err = Load(""); err == nil {
		t.Fatal("unbounded/zero batch configuration accepted")
	}
}

func TestRetentionBoundsAndFiniteCost(t *testing.T) {
	c := Defaults()
	c.DatabaseURL = "postgres://example.com/test"
	c.AdminPassword = "local-test-password"
	c.HistoryDays = 3651
	if c.Validate() == nil {
		t.Fatal("unbounded history retention accepted")
	}
	c.HistoryDays = 30
	c.LLM.Enabled, c.LLM.BaseURL, c.LLM.Model = true, "https://example.com/v1", "test-model"
	for _, value := range []float64{math.NaN(), math.Inf(1), -1} {
		c.LLM.DailyCost = value
		if c.Validate() == nil {
			t.Fatal("invalid estimated cost accepted")
		}
	}
}
