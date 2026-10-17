package correlation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

type Evidence struct {
	AffectedEndpointCount int                 `json:"affected_endpoint_count"`
	EndpointIDs           []string            `json:"endpoint_ids"`
	AgentIDs              []string            `json:"agent_ids"`
	Observations          []model.Observation `json:"observations"`
	Facts                 []string            `json:"facts"`
	Contradictions        []string            `json:"contradictions"`
	Labels                map[string]string   `json:"labels"`
	Region                string              `json:"region"`
	Network               string              `json:"network"`
	GroupID               string              `json:"group_id"`
	Signature             string              `json:"signature"`
}

type Candidate struct {
	Fingerprint    string
	Classification string
	Title          string
	Severity       string
	Evidence       Evidence
}

// Sign ignores changing timestamps while retaining changes to actual evidence.
// This prevents a new analysis and notification for every identical TCP check.
func (e *Evidence) Sign() {
	sort.Strings(e.EndpointIDs)
	sort.Strings(e.AgentIDs)
	classes := make([]string, 0, len(e.Observations))
	for _, o := range e.Observations {
		classes = append(classes, o.EndpointID+"/"+o.AgentID+"/"+o.Class)
	}
	sort.Strings(classes)
	data, _ := json.Marshal([]any{e.EndpointIDs, e.AgentIDs, classes, e.Facts, e.Contradictions, e.Labels})
	hash := sha256.Sum256(data)
	e.Signature = hex.EncodeToString(hash[:])
}

func Endpoint(e model.Endpoint, a model.Aggregate, observations []model.Observation, threshold int) *Candidate {
	if a.State == "UP" || a.Failures < threshold {
		return nil
	}
	evidence := Evidence{
		AffectedEndpointCount: 1, EndpointIDs: []string{e.ID}, Observations: observations,
		Facts: []string{a.Reason}, Labels: e.Labels, GroupID: e.GroupID,
		Contradictions: []string{}, AgentIDs: []string{},
	}
	classification, severity := "INSUFFICIENT_EVIDENCE", "info"
	switch a.State {
	case "DOWN":
		classification, severity = "POSSIBLE_ENDPOINT_FAILURE", "critical"
	case "PARTIAL":
		classification, severity = "POSSIBLE_LOCATION_SPECIFIC_FAILURE", "warning"
		evidence.Contradictions = append(evidence.Contradictions, "other healthy agents reached the same endpoint")
	}
	for _, o := range observations {
		evidence.AgentIDs = append(evidence.AgentIDs, o.AgentID)
		if o.Class != "SUCCESS" && evidence.Region == "" {
			evidence.Region = o.Region
		}
	}
	if a.Missing > 0 {
		evidence.Contradictions = append(evidence.Contradictions, "some configured replicas have no fresh healthy-agent observation")
	}
	evidence.Sign()
	return &Candidate{
		Fingerprint: "endpoint/" + e.ID, Classification: classification,
		Title: e.Name + ": " + a.State, Severity: severity, Evidence: evidence,
	}
}
