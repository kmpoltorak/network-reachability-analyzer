package analysis

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

// This opt-in check uses a real local model. Normal tests never download models
// or require inference; an explicitly requested live check must fail on errors.
func TestLocalOllamaAnalysis(t *testing.T) {
	modelName := os.Getenv("NRA_TEST_OLLAMA_MODEL")
	if modelName == "" {
		t.Skip("set NRA_TEST_OLLAMA_MODEL to test a running local Ollama")
	}
	cfg := config.Defaults().LLM
	cfg.Provider = "ollama"
	cfg.BaseURL = "http://127.0.0.1:11434"
	cfg.Model = modelName
	cfg.TimeoutSeconds = 120
	evidence := BuildEvidence("POSSIBLE_LOCATION_SPECIFIC_FAILURE", "warning", correlation.Evidence{
		EndpointIDs: []string{"192.0.2.10"},
		Facts:       []string{"One location timed out while another connected to the same endpoint."},
		Observations: []model.Observation{
			{Result: model.Result{EndpointID: "192.0.2.10", AgentID: "west", Class: "TIMEOUT"}, Region: "west"},
			{Result: model.Result{EndpointID: "192.0.2.10", AgentID: "east", Class: "SUCCESS", LatencyMS: 5}, Region: "east"},
		},
	}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	started := time.Now()
	output, usage, err := Analyze(ctx, cfg, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Input <= 0 || usage.Output <= 0 {
		t.Fatalf("local model did not report token usage: %+v", usage)
	}
	// Analyze already validates every output field and observation citation.
	// Model wording and root-cause opinions are deliberately not golden outputs.
	t.Logf("model=%s elapsed=%s input_tokens=%d output_tokens=%d summary=%q",
		modelName, time.Since(started).Round(time.Millisecond), usage.Input, usage.Output, output.Summary)
}
