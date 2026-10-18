package tests

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func TestEndpointDeletionAPIResolvesIncidents(t *testing.T) {
	for _, mode := range []string{"single", "bulk"} {
		t.Run(mode, func(t *testing.T) {
			store, server := fixture(t)
			ctx := context.Background()
			jar, _ := cookiejar.New(nil)
			operator := operatorClient{client: &http.Client{Jar: jar}, base: server.URL}
			var login struct {
				CSRF string `json:"csrf_token"`
			}
			operator.request(t, "POST", "/auth/login", map[string]string{
				"username": "admin", "password": "local-test-password",
			}, &login, http.StatusOK)
			operator.csrf = login.CSRF
			ids := []string{}
			for port := 443; port < 445; port++ {
				var endpoint model.Endpoint
				operator.request(t, "POST", "/endpoints", model.Endpoint{
					Host: "example.net", Port: port, Enabled: true,
				}, &endpoint, http.StatusOK)
				ids = append(ids, endpoint.ID)
				candidate := correlation.Endpoint(endpoint, model.Aggregate{
					State: "DOWN", Failures: 1, Reason: "fixture failure",
				}, nil, 1)
				if err := store.UpsertIncident(ctx, *candidate); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "single" {
				operator.request(t, "DELETE", "/endpoints/"+ids[0], nil, nil, http.StatusOK)
				operator.request(t, "DELETE", "/endpoints/"+ids[0], nil, nil, http.StatusNotFound)
			} else {
				operator.request(t, "POST", "/endpoints/bulk", map[string]any{
					"ids": ids, "action": "delete",
				}, nil, http.StatusOK)
			}
			var incidents struct {
				Items []storage.Incident `json:"items"`
				Total int                `json:"total"`
			}
			operator.request(t, "GET", "/incidents?status=OPEN", nil, &incidents, http.StatusOK)
			wantOpen := 0
			if mode == "single" {
				wantOpen = 1
			}
			if incidents.Total != wantOpen {
				t.Fatalf("deletion left wrong active incidents: %+v", incidents)
			}
			var dashboard storage.Dashboard
			operator.request(t, "GET", "/dashboard", nil, &dashboard, http.StatusOK)
			if dashboard.ActiveIncidents != wantOpen {
				t.Fatalf("dashboard still counts deleted targets: %+v", dashboard)
			}
			operator.request(t, "GET", "/incidents?status=RESOLVED", nil, &incidents, http.StatusOK)
			if incidents.Total != 2-wantOpen {
				t.Fatalf("incident history lost: %+v", incidents)
			}
			for _, incident := range incidents.Items {
				var timeline struct {
					Items []map[string]any `json:"items"`
				}
				operator.request(t, "GET", "/incidents/"+incident.ID+"/timeline", nil, &timeline, http.StatusOK)
				found := false
				for _, event := range timeline.Items {
					found = found || event["note"] == "resolved due to endpoint deletion"
				}
				if !found {
					t.Fatalf("deletion reason absent from API timeline: %+v", timeline)
				}
			}
		})
	}
}
