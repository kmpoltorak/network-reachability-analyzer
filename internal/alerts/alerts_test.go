package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
)

func TestWebhookSlackAndTelegramDelivery(t *testing.T) {
	t.Setenv("NRA_NOTIFY_TEST", "test-bot-token")
	for _, kind := range []string{"webhook", "slack", "telegram"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if kind == "webhook" && payload["title"] != "Example outage" {
					t.Error("webhook lost incident")
				}
				if kind != "webhook" && payload["text"] == "" {
					t.Error("notification lost message")
				}
				if kind == "telegram" {
					if r.URL.Path != "/bottest-bot-token/sendMessage" || payload["chat_id"] != "123" {
						t.Error("invalid Telegram request")
					}
					_, _ = w.Write([]byte(`{"ok":true}`))
				}
			}))
			defer server.Close()
			d := Destination{Name: "Test", Kind: kind, URL: server.URL, SecretEnv: "NRA_NOTIFY_TEST", ChatID: "123"}
			if kind == "slack" {
				t.Setenv("NRA_NOTIFY_SLACK_URL", server.URL)
				d.URL, d.URLEnv = "", "NRA_NOTIFY_SLACK_URL"
			}
			if err := Send(context.Background(), d, Message{Title: "Example outage"}); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("got %d deliveries", calls)
			}
		})
	}
}

func TestRoutingAndCredentialBoundary(t *testing.T) {
	rule := Rule{Enabled: true, Severities: []string{"critical"}, Labels: map[string]string{"service": "example"}, Region: "west"}
	evidence := correlation.Evidence{Labels: map[string]string{"service": "example"}, Region: "west"}
	if !rule.Matches("critical", "POSSIBLE_ENDPOINT_FAILURE", evidence) {
		t.Fatal("matching alert not routed")
	}
	if rule.Matches("info", "POSSIBLE_ENDPOINT_FAILURE", evidence) {
		t.Fatal("severity routing ignored")
	}
	evidence.Region = "east"
	if rule.Matches("critical", "POSSIBLE_ENDPOINT_FAILURE", evidence) {
		t.Fatal("region routing ignored")
	}
	d := Destination{Name: "Test", Kind: "webhook", URL: "https://example.com/hooks", SecretEnv: "NRA_DATABASE_URL"}
	if d.Validate() == nil {
		t.Fatal("non-notification secret could be forwarded")
	}
	d.SecretEnv = ""
	d.URL = "https://user:password@example.com/hook"
	if d.Validate() == nil {
		t.Fatal("embedded URL credential accepted")
	}
}
