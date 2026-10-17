package analysis

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

const validOutput = `{
  "summary":"Insufficient evidence to confirm a root cause.",
  "hypotheses":[{"description":"Possible endpoint outage","supporting_evidence":["observation-1"],"contradicting_evidence":[],"confidence":"low"}],
  "diagnostic_actions":["Review the endpoint logs"],"remediation_actions":[],
  "additional_measurements":["Check from an independent network"],"insufficient_evidence":true
}`

func TestProviderAdaptersAndFailureIsolation(t *testing.T) {
	for _, provider := range []string{"compatible", "ollama"} {
		t.Run(provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["model"] != "test-model" || body["messages"] == nil {
					t.Error("missing model or evidence messages")
				}
				if provider == "ollama" {
					if r.URL.Path != "/api/chat" || body["format"] == nil {
						t.Error("incorrect Ollama protocol")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": validOutput}, "prompt_eval_count": 100, "eval_count": 50})
				} else {
					if r.URL.Path != "/chat/completions" || body["response_format"] == nil || body["max_completion_tokens"] == nil {
						t.Error("incorrect compatible protocol")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": validOutput}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 50}})
				}
			}))
			cfg := config.Defaults().LLM
			cfg.Provider, cfg.BaseURL, cfg.Model = provider, server.URL, "test-model"
			evidence := Evidence{Observations: []Observation{{ID: "observation-1", Class: "TIMEOUT"}}}
			output, usage, err := Analyze(context.Background(), cfg, evidence)
			if err != nil || !output.InsufficientEvidence || usage.Input != 100 {
				t.Fatalf("%+v, %+v, %v", output, usage, err)
			}
			server.Close()
			if _, _, err = Analyze(context.Background(), cfg, evidence); err == nil {
				t.Fatal("provider outage reported success")
			}
		})
	}
}

func TestOutputValidationAndEvidenceRedaction(t *testing.T) {
	evidence := Evidence{Observations: []Observation{{ID: "observation-1"}}}
	for _, bad := range []string{
		`{}`, `{"summary":"x"}`,
		strings.Replace(validOutput, `"low"`, `"99%"`, 1),
		strings.Replace(validOutput, `"observation-1"`, `"invented-fact"`, 1),
		strings.Replace(validOutput, `"summary":`, `"command":"reboot","summary":`, 1),
	} {
		if _, err := ParseOutput(bad, evidence); err == nil {
			t.Fatalf("accepted untrusted output %s", bad)
		}
	}
	input := correlation.Evidence{
		EndpointIDs:  []string{"192.0.2.1"},
		Observations: []model.Observation{{Result: model.Result{EndpointID: "192.0.2.1", AgentID: "secret-agent", Diagnostic: "password=do-not-send", Class: "TIMEOUT"}, Region: "private.example.com"}},
		Labels:       map[string]string{"secret": "do-not-send"},
	}
	redacted := BuildEvidence("POSSIBLE_ENDPOINT_FAILURE", "critical", input, true)
	data, _ := json.Marshal(redacted)
	for _, sensitive := range []string{"192.0.2.1", "secret-agent", "private.example.com", "do-not-send"} {
		if strings.Contains(string(data), sensitive) {
			t.Fatalf("leaked %s: %s", sensitive, data)
		}
	}
}

func TestContextRedactionAndHistoricalCitations(t *testing.T) {
	evidence := Evidence{
		Observations:        []Observation{{ID: "observation-1", Endpoint: "192.0.2.1", Agent: "private-agent", Region: "private.example.net"}},
		EarlierObservations: []Observation{{ID: "earlier-observation-1", Endpoint: "192.0.2.1", Agent: "private-agent", Region: "private.example.net"}},
		Transitions:         []Transition{{Endpoint: "192.0.2.1", Previous: "UP", State: "DOWN"}},
	}
	Redact(&evidence)
	if evidence.Observations[0].Endpoint != evidence.EarlierObservations[0].Endpoint ||
		evidence.Observations[0].Endpoint != evidence.Transitions[0].Endpoint ||
		evidence.Observations[0].Agent != evidence.EarlierObservations[0].Agent {
		t.Fatal("context aliases do not identify the same source consistently")
	}
	data, _ := json.Marshal(evidence)
	for _, sensitive := range []string{"192.0.2.1", "private-agent", "private.example.net"} {
		if strings.Contains(string(data), sensitive) {
			t.Fatalf("context leaked %s", sensitive)
		}
	}
	output := strings.ReplaceAll(validOutput, "observation-1", "earlier-observation-1")
	if _, err := ParseOutput(output, evidence); err != nil {
		t.Fatalf("recorded earlier observation cannot be cited: %v", err)
	}
	if _, err := ParseOutput(strings.ReplaceAll(output, "earlier-observation-1", "invented-history"), evidence); err == nil {
		t.Fatal("invented historical observation accepted")
	}
}
