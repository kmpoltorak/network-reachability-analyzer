package model

import (
	"testing"
	"time"
)

func TestAggregateMissingStaleAndConflictingEvidence(t *testing.T) {
	now := time.Now()
	p := DefaultPolicy()
	p.Mode, p.Replicas, p.Quorum = "replicated", 3, 2
	observation := func(id, class string, age time.Duration, healthy bool) Observation {
		return Observation{Result: Result{AgentID: id, Class: class, ScheduledAt: now.Add(-age)}, AgentHealthy: healthy}
	}
	tests := []struct {
		name         string
		observations []Observation
		want         string
	}{
		{"missing", nil, "UNKNOWN"},
		{"one failure", []Observation{observation("a", "TIMEOUT", 0, true)}, "UNKNOWN"},
		{"stale", []Observation{observation("a", "SUCCESS", time.Hour, true), observation("b", "SUCCESS", time.Hour, true)}, "UNKNOWN"},
		{"offline", []Observation{observation("a", "TIMEOUT", 0, false), observation("b", "TIMEOUT", 0, false)}, "UNKNOWN"},
		{"duplicate", []Observation{observation("a", "TIMEOUT", 0, true), observation("a", "TIMEOUT", 0, true)}, "UNKNOWN"},
		{"failure quorum", []Observation{observation("a", "TIMEOUT", 0, true), observation("b", "CONNECTION_REFUSED", 0, true)}, "DOWN"},
		{"success quorum", []Observation{observation("a", "SUCCESS", 0, true), observation("b", "SUCCESS", 0, true)}, "UP"},
		{"conflict", []Observation{observation("a", "SUCCESS", 0, true), observation("b", "TIMEOUT", 0, true)}, "PARTIAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AggregateResults(now, p, tt.observations); got.State != tt.want {
				t.Fatalf("got %+v; want %s", got, tt.want)
			}
		})
	}
}

func TestEndpointValidation(t *testing.T) {
	for _, host := range []string{"example.com", "192.0.2.1", "2001:db8::1", "xn--bcher-kva.example"} {
		e := Endpoint{Host: host, Port: 443}
		if err := e.Validate(); err != nil {
			t.Fatalf("%s: %v", host, err)
		}
	}
	for _, host := range []string{"", "https://example.com", "-bad.example", "example.com/path", "fe80::1%en0", "a..example"} {
		if err := ValidateHost(host); err == nil {
			t.Fatalf("accepted invalid host %q", host)
		}
	}
	if err := (&Endpoint{Host: "example.com", Port: 65536}).Validate(); err == nil {
		t.Fatal("accepted invalid port")
	}
}

func TestPolicyRequiresName(t *testing.T) {
	p := DefaultPolicy()
	p.Name = ""
	if p.Validate() == nil {
		t.Fatal("unnamed policy accepted")
	}
}
