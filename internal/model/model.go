package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// MaxResultBatch is a protocol limit, independent of scheduler batch tuning.
const MaxResultBatch = 512

func ID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

type Policy struct {
	Name             string            `json:"name" yaml:"name"`
	Mode             string            `json:"mode" yaml:"mode"`
	IntervalSeconds  int               `json:"interval_seconds" yaml:"interval_seconds"`
	TimeoutMS        int               `json:"timeout_ms" yaml:"timeout_ms"`
	Replicas         int               `json:"replicas" yaml:"replicas"`
	Quorum           int               `json:"quorum" yaml:"quorum"`
	FreshnessSeconds int               `json:"freshness_seconds" yaml:"freshness_seconds"`
	Selector         map[string]string `json:"selector" yaml:"selector"`
}

func DefaultPolicy() Policy {
	return Policy{
		Name: "Default", Mode: "sharded", IntervalSeconds: 600,
		TimeoutMS: 5000, Replicas: 1, Quorum: 1,
		FreshnessSeconds: 1200, Selector: map[string]string{},
	}
}

func (p Policy) Validate() error {
	if len(p.Name) < 1 || len(p.Name) > 100 {
		return errors.New("policy name must contain 1..100 bytes")
	}
	if p.Mode != "sharded" && p.Mode != "replicated" {
		return errors.New("mode must be sharded or replicated")
	}
	if p.IntervalSeconds < 1 || p.IntervalSeconds > 604800 || p.TimeoutMS < 1 || p.TimeoutMS > 60000 || p.TimeoutMS > p.IntervalSeconds*1000 {
		return errors.New("interval must be 1..604800 seconds; timeout 1..60000 ms and no longer than interval")
	}
	if p.Replicas < 1 || p.Replicas > 16 || p.Quorum < 1 || p.Quorum > p.Replicas || (p.Mode == "sharded" && (p.Replicas != 1 || p.Quorum != 1)) {
		return errors.New("invalid replication/quorum (sharded requires 1/1; maximum replicas 16)")
	}
	if p.FreshnessSeconds < p.IntervalSeconds || p.FreshnessSeconds > 1209600 {
		return errors.New("freshness must cover interval and be at most 14 days")
	}
	return Labels(p.Selector)
}

type Endpoint struct {
	ID        string            `json:"id"`
	Name      string            `json:"name" yaml:"name"`
	Host      string            `json:"host" yaml:"host"`
	Port      int               `json:"port" yaml:"port"`
	GroupID   string            `json:"group_id" yaml:"group_id"`
	PolicyID  string            `json:"policy_id" yaml:"policy_id"`
	Labels    map[string]string `json:"labels" yaml:"labels"`
	Enabled   bool              `json:"enabled" yaml:"enabled"`
	State     string            `json:"state"`
	Reason    string            `json:"reason"`
	UpdatedAt time.Time         `json:"updated_at"`
}

var labelKey = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

func Labels(labels map[string]string) error {
	if len(labels) > 32 {
		return errors.New("at most 32 labels")
	}
	for k, v := range labels {
		if !labelKey.MatchString(k) || len(v) > 128 || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("invalid label")
		}
	}
	return nil
}

func ValidateHost(host string) error {
	if host == "" || len(host) > 253 || strings.TrimSpace(host) != host {
		return errors.New("invalid host")
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" {
			return errors.New("scoped IPv6 is not supported")
		}
		return nil
	}
	for _, part := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return errors.New("invalid DNS hostname")
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return errors.New("invalid DNS hostname; use ASCII or punycode")
			}
		}
	}
	return nil
}

func (e *Endpoint) Validate() error {
	e.Host = strings.ToLower(e.Host)
	if err := ValidateHost(e.Host); err != nil {
		return err
	}
	if address, err := netip.ParseAddr(e.Host); err == nil {
		e.Host = address.Unmap().String()
	} else {
		e.Host = strings.TrimSuffix(e.Host, ".")
	}
	if e.Port < 1 || e.Port > 65535 {
		return errors.New("port must be 1..65535")
	}
	if len(e.Name) > 200 {
		return errors.New("name too long")
	}
	if e.Name == "" {
		e.Name = net.JoinHostPort(e.Host, fmt.Sprint(e.Port))
	}
	if e.Labels == nil {
		e.Labels = map[string]string{}
	}
	return Labels(e.Labels)
}

type Agent struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Region       string            `json:"region"`
	Network      string            `json:"network"`
	Labels       map[string]string `json:"labels"`
	Capabilities []string          `json:"capabilities"`
	Capacity     int               `json:"capacity"`
	LastSeen     time.Time         `json:"last_seen"`
	Enabled      bool              `json:"enabled"`
	Online       bool              `json:"online"`
	Workload     int               `json:"workload"`
	LastError    string            `json:"last_error"`
}

func (a Agent) Validate() error {
	if len(a.Name) < 1 || len(a.Name) > 100 || len(a.Region) < 1 || len(a.Region) > 64 || len(a.Network) > 100 || a.Capacity < 1 || a.Capacity > 512 {
		return errors.New("name, region and capacity (1..512) are required")
	}
	if len(a.Capabilities) > 16 {
		return errors.New("too many capabilities")
	}
	for _, c := range a.Capabilities {
		if !labelKey.MatchString(c) {
			return errors.New("invalid capability")
		}
	}
	return Labels(a.Labels)
}

type Task struct {
	ID          string    `json:"id"`
	EndpointID  string    `json:"endpoint_id"`
	AgentID     string    `json:"agent_id"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	TimeoutMS   int       `json:"timeout_ms"`
	ScheduledAt time.Time `json:"scheduled_at"`
	LeaseUntil  time.Time `json:"lease_until"`
	LeaseToken  string    `json:"lease_token"`
}
type Result struct {
	TaskID      string    `json:"task_id"`
	EndpointID  string    `json:"endpoint_id"`
	AgentID     string    `json:"agent_id"`
	LeaseToken  string    `json:"lease_token"`
	ScheduledAt time.Time `json:"scheduled_at"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	DurationMS  float64   `json:"duration_ms"`
	LatencyMS   float64   `json:"latency_ms"`
	Class       string    `json:"class"`
	Diagnostic  string    `json:"diagnostic"`
}

var Classes = map[string]bool{
	"SUCCESS":             true,
	"DNS_ERROR":           true,
	"CONNECTION_REFUSED":  true,
	"TIMEOUT":             true,
	"NETWORK_UNREACHABLE": true,
	"HOST_UNREACHABLE":    true,
	"CONNECTION_RESET":    true,
	"OTHER_ERROR":         true,
}

func (r Result) Validate() error {
	if !Classes[r.Class] || r.TaskID == "" || r.LeaseToken == "" || r.EndpointID == "" || r.AgentID == "" {
		return errors.New("invalid result identity or classification")
	}
	if r.StartedAt.IsZero() || r.CompletedAt.Before(r.StartedAt) {
		return errors.New("invalid result timestamps")
	}
	if r.DurationMS < 0 || r.DurationMS > 120000 || r.LatencyMS < 0 || r.LatencyMS > r.DurationMS+1 {
		return errors.New("invalid result duration or latency")
	}
	if len(r.Diagnostic) > 512 {
		return errors.New("invalid result timestamps or duration")
	}
	return nil
}

type Observation struct {
	Result
	Region       string    `json:"region"`
	Network      string    `json:"network"`
	AgentHealthy bool      `json:"agent_healthy"`
	ReceivedAt   time.Time `json:"received_at"`
}
type Aggregate struct {
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Fresh     int    `json:"fresh"`
	Successes int    `json:"successes"`
	Failures  int    `json:"failures"`
	Missing   int    `json:"missing"`
}

// AggregateResults counts only healthy-agent observations within the freshness
// window. Conflicting evidence remains PARTIAL even when a quorum agrees.
func AggregateResults(now time.Time, p Policy, obs []Observation) Aggregate {
	a := Aggregate{State: "UNKNOWN", Missing: p.Replicas}
	seen := map[string]bool{}
	for _, o := range obs {
		stale := now.Sub(o.ScheduledAt) > time.Duration(p.FreshnessSeconds)*time.Second
		future := o.ScheduledAt.After(now.Add(5 * time.Second))
		if seen[o.AgentID] || !o.AgentHealthy || stale || future {
			continue
		}
		seen[o.AgentID] = true
		a.Fresh++
		if o.Class == "SUCCESS" {
			a.Successes++
		} else {
			a.Failures++
		}
	}
	a.Missing = max(0, p.Replicas-a.Fresh)
	switch {
	case a.Fresh < p.Quorum:
		a.Reason = "fresh healthy-agent observations below quorum"
	case a.Successes > 0 && a.Failures > 0:
		a.State = "PARTIAL"
		a.Reason = "fresh observations disagree across agents"
	case a.Successes >= p.Quorum:
		a.State = "UP"
		a.Reason = "success quorum reached"
	case a.Failures >= p.Quorum:
		a.State = "DOWN"
		a.Reason = "failure quorum reached"
	default:
		a.Reason = "insufficient evidence"
	}
	return a
}
