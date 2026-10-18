package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func TestAdminCanDeleteOnlyResolvedIncidents(t *testing.T) {
	store, server := fixture(t)
	ctx := context.Background()
	login := func(username, password string) operatorClient {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		client := operatorClient{client: &http.Client{Jar: jar}, base: server.URL}
		var response struct {
			CSRF string `json:"csrf_token"`
		}
		client.request(t, "POST", "/auth/login", map[string]string{
			"username": username, "password": password,
		}, &response, http.StatusOK)
		client.csrf = response.CSRF
		return client
	}
	admin := login("admin", "local-test-password")
	for _, role := range []string{"operator", "viewer"} {
		if err := store.PutOperator(ctx, storage.Operator{ID: role, Username: role, Role: role}, "local-role-test-password"); err != nil {
			t.Fatal(err)
		}
	}
	candidate := correlation.Candidate{
		Fingerprint: "deletion/target", Title: "Delete this incident", Severity: "critical",
		Classification: "POSSIBLE_ENDPOINT_FAILURE", Evidence: correlation.Evidence{EndpointIDs: []string{}, AgentIDs: []string{}},
	}
	candidate.Evidence.Sign()
	if err := store.UpsertIncident(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	items, _, err := store.Incidents(ctx, "", "", 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("fixture incident: %+v, %v", items, err)
	}
	id := items[0].ID
	path := "/incidents/" + id
	rejectDeletion := func(client operatorClient, status int) {
		t.Helper()
		client.request(t, "DELETE", path, nil, nil, status)
		client.request(t, "POST", "/incidents/bulk-delete", map[string]any{"ids": []string{id}}, nil, status)
	}
	rejectDeletion(admin, http.StatusConflict)
	admin.request(t, "POST", path+"/actions", map[string]string{"action": "acknowledge"}, nil, http.StatusOK)
	rejectDeletion(admin, http.StatusConflict)
	admin.request(t, "POST", path+"/actions", map[string]string{"action": "resolve"}, nil, http.StatusOK)

	// Populate real queues without calling an external provider or destination.
	candidate.Fingerprint, candidate.Title = "deletion/other", "Keep this incident"
	if err = store.UpsertIncident(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	others, _, err := store.Incidents(ctx, "OPEN", "Keep this", 10, 0)
	if err != nil || len(others) != 1 {
		t.Fatalf("other incident: %+v, %v", others, err)
	}
	otherID := others[0].ID
	store.Config.LLM.Enabled = true
	for _, target := range []string{id, otherID} {
		if _, err = store.QueueAnalysis(ctx, target, true); err != nil {
			t.Fatal(err)
		}
	}
	delivered := make(chan alerts.Message, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message alerts.Message
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			t.Error(err)
		}
		delivered <- message
	}))
	defer receiver.Close()
	if err = store.PutEntity(ctx, "destinations", "receiver", alerts.Destination{Name: "Local receiver", Kind: "webhook", URL: receiver.URL}); err != nil {
		t.Fatal(err)
	}
	if err = store.PutEntity(ctx, "alert_rules", "rule", alerts.Rule{Name: "Deletion fixture", Enabled: true, Recovery: true, CooldownSeconds: 1, Destinations: []string{"receiver"}}); err != nil {
		t.Fatal(err)
	}
	if err = store.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	_, queued, err := store.Deliveries(ctx, 10, 0)
	if err != nil || queued != 2 {
		t.Fatalf("fixture queues missing: %d, %v", queued, err)
	}
	anonymous := operatorClient{client: &http.Client{}, base: server.URL}
	rejectDeletion(anonymous, http.StatusUnauthorized)
	for _, role := range []string{"operator", "viewer"} {
		client := login(role, "local-role-test-password")
		rejectDeletion(client, http.StatusForbidden)
	}
	for _, csrf := range []string{"", "incorrect-token"} {
		client := admin
		client.csrf = csrf
		rejectDeletion(client, http.StatusForbidden)
	}
	admin.request(t, "POST", "/incidents/bulk-delete", map[string]any{"ids": []string{id, otherID}}, nil, http.StatusConflict)
	admin.request(t, "POST", "/incidents/bulk-delete", map[string]any{"ids": []string{id, "missing"}}, nil, http.StatusNotFound)
	for _, ids := range [][]string{nil, {}, make([]string, 1001)} {
		admin.request(t, "POST", "/incidents/bulk-delete", map[string]any{"ids": ids}, nil, http.StatusBadRequest)
	}
	var before storage.Incident
	admin.request(t, "GET", path, nil, &before, http.StatusOK)
	if before.Status != "RESOLVED" {
		t.Fatalf("rejected deletions changed the incident: %+v", before)
	}
	admin.request(t, "DELETE", path, nil, nil, http.StatusOK)
	admin.request(t, "GET", path, nil, nil, http.StatusNotFound)
	admin.request(t, "DELETE", path, nil, nil, http.StatusNotFound)
	timeline, err := store.Timeline(ctx, id, 10, 0)
	if err != nil || len(timeline) != 0 {
		t.Fatalf("deleted timeline retained: %+v, %v", timeline, err)
	}
	analyses, err := store.Analyses(ctx, id, 10, 0)
	if err != nil || len(analyses) != 0 {
		t.Fatalf("deleted analyses retained: %+v, %v", analyses, err)
	}
	analyses, err = store.Analyses(ctx, otherID, 10, 0)
	if err != nil || len(analyses) != 1 {
		t.Fatalf("unrelated analysis deleted: %+v, %v", analyses, err)
	}
	deliveries, total, err := store.Deliveries(ctx, 10, 0)
	if err != nil || total != 1 || deliveries[0].IncidentID == nil || *deliveries[0].IncidentID != otherID {
		t.Fatalf("wrong delivery history deleted: %+v, %v", deliveries, err)
	}
	if worked, err := store.DeliverOne(ctx); err != nil || !worked {
		t.Fatalf("remaining notification: %v, %v", worked, err)
	}
	if message := <-delivered; message.IncidentID != otherID {
		t.Fatal("a deleted incident was still sent")
	}
	if worked, err := store.DeliverOne(ctx); err != nil || worked {
		t.Fatalf("deleted notification still queued: %v, %v", worked, err)
	}
	// A successful bulk request deletes the complete selection and accepts
	// duplicate IDs without treating them as missing inventory.
	candidate.Fingerprint, candidate.Title = "deletion/third", "Another resolved incident"
	if err = store.UpsertIncident(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	third, _, err := store.Incidents(ctx, "OPEN", "Another resolved", 10, 0)
	if err != nil || len(third) != 1 {
		t.Fatalf("bulk fixture: %+v, %v", third, err)
	}
	for _, target := range []string{otherID, third[0].ID} {
		admin.request(t, "POST", "/incidents/"+target+"/actions", map[string]string{"action": "resolve"}, nil, http.StatusOK)
	}
	admin.request(t, "POST", "/incidents/bulk-delete", map[string]any{"ids": []string{third[0].ID, otherID, otherID}}, nil, http.StatusOK)
	_, total, err = store.Incidents(ctx, "", "", 10, 0)
	if err != nil || total != 0 {
		t.Fatalf("bulk deletion was incomplete: %d, %v", total, err)
	}
	analyses, err = store.Analyses(ctx, otherID, 10, 0)
	if err != nil || len(analyses) != 0 {
		t.Fatalf("bulk deletion retained analyses: %+v, %v", analyses, err)
	}
	_, total, err = store.Deliveries(ctx, 10, 0)
	if err != nil || total != 0 {
		t.Fatalf("bulk deletion retained delivery history: %d, %v", total, err)
	}
}
