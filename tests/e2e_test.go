package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/agent"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/api"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func fixture(t *testing.T) (*storage.Store, *httptest.Server) {
	t.Helper()
	dsn := os.Getenv("NRA_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set NRA_TEST_DATABASE_URL for end-to-end PostgreSQL/HTTP tests")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + model.ID()
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(dsn)
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	cfg := config.Defaults()
	cfg.DatabaseURL, cfg.AdminPassword, cfg.SecureCookies = u.String(), "local-test-password", false
	store, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &api.Server{Store: store, Log: log, Version: "test"}
	server := httptest.NewServer(s.Handler(http.NotFoundHandler()))
	t.Cleanup(func() {
		server.Close()
		store.Close()
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		pool.Close()
	})
	return store, server
}

type operatorClient struct {
	client *http.Client
	base   string
	csrf   string
}

func (c *operatorClient) request(t *testing.T, method, path string, input, output any, expected int) {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", c.csrf)
	response, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != expected {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.StatusCode, expected, body)
	}
	if output != nil {
		if err := json.NewDecoder(response.Body).Decode(output); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFullHTTPMonitoringAndAuthorization(t *testing.T) {
	store, server := fixture(t)
	ctx := context.Background()
	jar, _ := cookiejar.New(nil)
	operator := operatorClient{client: &http.Client{Jar: jar}, base: server.URL}
	operator.request(t, "GET", "/endpoints", nil, nil, http.StatusUnauthorized)
	var login struct {
		CSRF string `json:"csrf_token"`
	}
	operator.request(t, "POST", "/auth/login", map[string]string{"username": "admin", "password": "local-test-password"}, &login, http.StatusOK)
	operator.request(t, "POST", "/endpoints", model.Endpoint{Host: "example.com", Port: 443}, nil, http.StatusForbidden)
	operator.csrf = login.CSRF

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connection.Close()
		}
	}()
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	var endpoint model.Endpoint
	operator.request(t, "POST", "/endpoints", model.Endpoint{Host: host, Port: port, Enabled: true}, &endpoint, http.StatusOK)
	var provision struct {
		Token string `json:"provision_token"`
	}
	operator.request(t, "POST", "/agents/provision", model.Agent{Name: "Test agent", Region: "west", Network: "test", Capacity: 4, Labels: map[string]string{}}, &provision, http.StatusCreated)
	client, err := agent.New(agent.Config{
		Controller: server.URL, AllowHTTP: true, Concurrency: 4, BatchSize: 4,
		PollSeconds: 1, StateFile: filepath.Join(t.TempDir(), "agent.json"),
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Register(ctx, provision.Token); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"UP", "DOWN"} {
		if expected == "DOWN" {
			listener.Close()
			if _, err = store.Pool.Exec(ctx, "UPDATE endpoints SET next_due = now() WHERE id = $1", endpoint.ID); err != nil {
				t.Fatal(err)
			}
		}
		if err = store.Schedule(ctx); err != nil {
			t.Fatal(err)
		}
		if err = client.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		if err = store.RefreshEndpoint(ctx, endpoint.ID); err != nil {
			t.Fatal(err)
		}
		var got model.Endpoint
		operator.request(t, "GET", "/endpoints/"+endpoint.ID, nil, &got, http.StatusOK)
		if got.State != expected {
			t.Fatalf("got %s, want %s", got.State, expected)
		}
	}
	var incidents struct {
		Items []storage.Incident `json:"items"`
	}
	operator.request(t, "GET", "/incidents?status=OPEN", nil, &incidents, http.StatusOK)
	if len(incidents.Items) != 1 || incidents.Items[0].Classification != "POSSIBLE_ENDPOINT_FAILURE" {
		t.Fatalf("missing incident: %+v", incidents)
	}
	id := incidents.Items[0].ID
	operator.request(t, "POST", "/incidents/"+id+"/actions", map[string]string{"action": "acknowledge", "note": "Investigating"}, nil, http.StatusOK)
	operator.request(t, "POST", "/incidents/"+id+"/actions", map[string]string{"action": "resolve", "note": "Manual test resolution"}, nil, http.StatusOK)

	// Agent bearer credentials cannot cross the operator authorization boundary.
	req, _ := http.NewRequest("GET", server.URL+"/api/v1/endpoints", nil)
	req.Header.Set("Authorization", "Bearer "+client.State.Token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatal("agent could access operator inventory")
	}
	if err = store.PutOperator(ctx, storage.Operator{ID: "viewer", Username: "viewer", Role: "viewer"}, "viewer-local-password"); err != nil {
		t.Fatal(err)
	}
	viewerJar, _ := cookiejar.New(nil)
	viewer := operatorClient{client: &http.Client{Jar: viewerJar}, base: server.URL}
	viewer.request(t, "POST", "/auth/login", map[string]string{"username": "viewer", "password": "viewer-local-password"}, &login, http.StatusOK)
	viewer.csrf = login.CSRF
	viewer.request(t, "GET", "/endpoints", nil, nil, http.StatusOK)
	viewer.request(t, "POST", "/endpoints", model.Endpoint{Host: "example.net", Port: 443}, nil, http.StatusForbidden)
	viewer.request(t, "GET", "/settings", nil, nil, http.StatusForbidden)
}
