package tests

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func TestConfigurationDeletionRolesAndAtomicBatches(t *testing.T) {
	store, server := fixture(t)
	ctx := context.Background()
	login := func(username, password string) operatorClient {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		client := operatorClient{client: &http.Client{Jar: jar}, base: server.URL}
		var response struct {
			CSRF string `json:"csrf_token"`
		}
		client.request(t, "POST", "/auth/login", map[string]string{"username": username, "password": password}, &response, http.StatusOK)
		client.csrf = response.CSRF
		return client
	}
	admin := login("admin", "local-test-password")
	for _, role := range []string{"operator", "viewer"} {
		if err := store.PutOperator(ctx, storage.Operator{ID: role, Username: role, Role: role}, "local-role-test-password"); err != nil {
			t.Fatal(err)
		}
	}
	operator, viewer := login("operator", "local-role-test-password"), login("viewer", "local-role-test-password")
	anonymous := operatorClient{client: &http.Client{}, base: server.URL}
	policy := model.DefaultPolicy()
	fixtures := []struct {
		resource string
		config   any
	}{
		{"groups", map[string]any{"name": "Deletion group", "labels": map[string]string{}}},
		{"policies", policy},
		{"alert_rules", alerts.Rule{Name: "Deletion rule", Enabled: true, Destinations: []string{"example-destination"}, CooldownSeconds: 60}},
		{"destinations", alerts.Destination{Name: "Deletion destination", Kind: "webhook", URL: "https://example.net/notify"}},
		{"maintenance", alerts.Maintenance{Name: "Deletion window", StartsAt: time.Now(), EndsAt: time.Now().Add(time.Hour)}},
	}
	for index, fixture := range fixtures {
		t.Run(fixture.resource, func(t *testing.T) {
			base := "/" + fixture.resource
			ids := []string{"delete-a", "delete-b"}
			for _, id := range ids {
				admin.request(t, "PUT", base+"/"+id, fixture.config, nil, http.StatusOK)
			}
			assertPresent := func() {
				t.Helper()
				for _, id := range ids {
					var exists bool
					if err := store.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+fixture.resource+" WHERE id=$1)", id).Scan(&exists); err != nil || !exists {
						t.Fatalf("failed batch lost %s/%s: %v", fixture.resource, id, err)
					}
				}
			}
			request := map[string]any{"ids": ids}
			anonymous.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusUnauthorized)
			viewer.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusForbidden)
			viewer.request(t, "DELETE", base+"/"+ids[0], nil, nil, http.StatusForbidden)
			invalidCSRF := admin
			invalidCSRF.csrf = ""
			invalidCSRF.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusForbidden)
			if fixture.resource != "groups" && fixture.resource != "policies" {
				operator.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusForbidden)
				operator.request(t, "DELETE", base+"/"+ids[0], nil, nil, http.StatusForbidden)
			}
			for _, invalid := range [][]string{nil, {}, make([]string, 1001)} {
				admin.request(t, "POST", base+"/bulk-delete", map[string]any{"ids": invalid}, nil, http.StatusBadRequest)
			}
			admin.request(t, "POST", base+"/bulk-delete", map[string]any{"ids": []string{ids[0], "missing"}}, nil, http.StatusNotFound)
			assertPresent()
			if fixture.resource == "policies" {
				admin.request(t, "POST", base+"/bulk-delete", map[string]any{"ids": []string{ids[0], "default"}}, nil, http.StatusConflict)
				admin.request(t, "DELETE", base+"/default", nil, nil, http.StatusConflict)
				assertPresent()
			}
			if fixture.resource == "groups" || fixture.resource == "policies" {
				endpoint := model.Endpoint{ID: "referencing", Host: "example.net", Port: 5000 + index, PolicyID: "default", Enabled: true}
				if fixture.resource == "groups" {
					endpoint.GroupID = ids[1]
				} else {
					endpoint.PolicyID = ids[1]
				}
				if err := store.PutEndpoints(ctx, []model.Endpoint{endpoint}); err != nil {
					t.Fatal(err)
				}
				operator.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusConflict)
				assertPresent()
				admin.request(t, "DELETE", "/endpoints/"+endpoint.ID, nil, nil, http.StatusOK)
			}
			owner := admin
			if fixture.resource == "groups" || fixture.resource == "policies" {
				owner = operator
			}
			owner.request(t, "POST", base+"/bulk-delete", map[string]any{"ids": []string{ids[1], ids[0], ids[0]}}, nil, http.StatusOK)
			var remaining int
			if err := store.Pool.QueryRow(ctx, "SELECT count(*) FROM "+fixture.resource+" WHERE id=ANY($1)", ids).Scan(&remaining); err != nil || remaining != 0 {
				t.Fatalf("incomplete bulk deletion: %d, %v", remaining, err)
			}
			owner.request(t, "POST", base+"/bulk-delete", request, nil, http.StatusNotFound)
			owner.request(t, "PUT", base+"/single", fixture.config, nil, http.StatusOK)
			owner.request(t, "DELETE", base+"/single", nil, nil, http.StatusOK)
			owner.request(t, "DELETE", base+"/single", nil, nil, http.StatusNotFound)
			t.Logf("single and atomic bulk deletion verified for %s", fixture.resource)
		})
	}
}
