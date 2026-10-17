package scheduler

import (
	"sort"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

// Select prefers independent failure domains before balancing reserved workload.
// It never assigns two replicas from the same round to one agent.
func Select(agents []model.Agent, selector map[string]string, used map[string]bool, domains map[string]bool) *model.Agent {
	eligible := make([]model.Agent, 0, len(agents))
	for _, a := range agents {
		if !a.Enabled || used[a.ID] || a.Workload >= a.Capacity*2 {
			continue
		}
		matches := true
		for key, value := range selector {
			if a.Labels[key] != value {
				matches = false
				break
			}
		}
		if matches {
			eligible = append(eligible, a)
		}
	}
	sort.Slice(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		aUsed, bUsed := domains[Domain(a)], domains[Domain(b)]
		if aUsed != bUsed {
			return !aUsed
		}
		left, right := a.Workload*b.Capacity, b.Workload*a.Capacity
		if left != right {
			return left < right
		}
		return a.ID < b.ID
	})
	if len(eligible) == 0 {
		return nil
	}
	return &eligible[0]
}

func Domain(a model.Agent) string {
	return a.Region + "/" + a.Network
}
