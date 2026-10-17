package scheduler

import (
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestSelectFailureDomainsCapacityAndLabels(t *testing.T) {
	agents := []model.Agent{
		{ID: "a", Region: "west", Capacity: 2, Enabled: true, Labels: map[string]string{"network": "prod"}},
		{ID: "b", Region: "west", Capacity: 2, Enabled: true, Labels: map[string]string{"network": "prod"}},
		{ID: "c", Region: "east", Capacity: 2, Enabled: true, Workload: 1, Labels: map[string]string{"network": "prod"}},
	}
	used := map[string]bool{"a": true}
	domains := map[string]bool{"west/": true}
	a := Select(agents, map[string]string{"network": "prod"}, used, domains)
	if a == nil || a.ID != "c" {
		t.Fatalf("failed to prefer independent domain: %+v", a)
	}
	agents[2].Workload = 4
	a = Select(agents, nil, used, domains)
	if a == nil || a.ID != "b" {
		t.Fatalf("did not respect capacity: %+v", a)
	}
	if a := Select(agents, map[string]string{"network": "missing"}, nil, nil); a != nil {
		t.Fatal("selector ignored")
	}
}
