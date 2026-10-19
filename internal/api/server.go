package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

type Server struct {
	Store   *storage.Store
	Log     *slog.Logger
	Version string
}

type authKey struct{}

func (s *Server) Handler(frontend http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if s.Store.Pool.Ping(ctx) != nil {
			problem(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		respond(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("GET /api/v1/auth/me", s.operator("viewer", s.me))
	mux.HandleFunc("POST /api/v1/auth/logout", s.operator("viewer", s.logout))
	mux.HandleFunc("GET /api/v1/operators", s.operator("admin", s.operators))
	mux.HandleFunc("PUT /api/v1/operators/{id}", s.operator("admin", s.putOperator))
	mux.HandleFunc("GET /api/v1/version", s.operator("viewer", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]string{"version": s.Version})
	}))
	mux.HandleFunc("GET /api/v1/settings", s.operator("admin", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, s.Store.Config)
	}))
	mux.HandleFunc("PUT /api/v1/settings", s.operator("admin", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Store.Config
		if !decode(w, r, &cfg) {
			return
		}
		if err := cfg.Validate(); err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.Store.SaveSettings(r.Context(), cfg); err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]bool{"restart_required": true})
	}))
	mux.HandleFunc("GET /api/v1/endpoints", s.operator("viewer", s.endpoints))
	mux.HandleFunc("POST /api/v1/endpoints", s.operator("operator", s.putEndpoint))
	mux.HandleFunc("GET /api/v1/endpoints/{id}", s.operator("viewer", s.endpoint))
	mux.HandleFunc("PUT /api/v1/endpoints/{id}", s.operator("operator", s.putEndpoint))
	mux.HandleFunc("DELETE /api/v1/endpoints/{id}", s.operator("operator", s.deleteEndpoint))
	mux.HandleFunc("POST /api/v1/endpoints/bulk", s.operator("operator", s.bulkEndpoints))
	mux.HandleFunc("POST /api/v1/import/preview", s.operator("operator", s.importPreview))
	mux.HandleFunc("POST /api/v1/import/apply", s.operator("operator", s.importApply))
	mux.HandleFunc("GET /api/v1/endpoints/{id}/observations", s.operator("viewer", s.observations))
	mux.HandleFunc("GET /api/v1/endpoints/{id}/history", s.operator("viewer", s.history))
	mux.HandleFunc("GET /api/v1/agents", s.operator("viewer", s.agents))
	mux.HandleFunc("POST /api/v1/agents/provision", s.operator("admin", s.provision))
	mux.HandleFunc("PUT /api/v1/agents/{id}", s.operator("admin", s.updateAgent))
	mux.HandleFunc("POST /api/v1/agents/{id}/rotate", s.operator("admin", s.rotateAgent))
	mux.HandleFunc("GET /api/v1/agents/{id}/tasks", s.operator("viewer", s.agentTasks))
	mux.HandleFunc("POST /api/v1/agent/register", s.register)
	mux.HandleFunc("POST /api/v1/agent/heartbeat", s.agent(s.heartbeat))
	mux.HandleFunc("POST /api/v1/agent/tasks", s.agent(s.acquire))
	mux.HandleFunc("POST /api/v1/agent/results", s.agent(s.ingest))
	mux.HandleFunc("GET /api/v1/incidents", s.operator("viewer", s.incidents))
	mux.HandleFunc("GET /api/v1/incidents/{id}", s.operator("viewer", s.incident))
	mux.HandleFunc("DELETE /api/v1/incidents/{id}", s.operator("admin", s.deleteIncident))
	mux.HandleFunc("POST /api/v1/incidents/bulk-delete", s.operator("admin", s.bulkDeleteIncidents))
	mux.HandleFunc("GET /api/v1/incidents/{id}/timeline", s.operator("viewer", s.timeline))
	mux.HandleFunc("POST /api/v1/incidents/{id}/actions", s.operator("operator", s.incidentAction))
	for _, name := range []string{"groups", "policies", "alert_rules", "destinations", "maintenance"} {
		role := "operator"
		if name == "destinations" || name == "alert_rules" || name == "maintenance" {
			role = "admin"
		}
		mux.HandleFunc("GET /api/v1/"+name, s.operator("viewer", s.entities(name)))
		mux.HandleFunc("PUT /api/v1/"+name+"/{id}", s.operator(role, s.putEntity(name)))
		mux.HandleFunc("DELETE /api/v1/"+name+"/{id}", s.operator(role, s.deleteEntity(name)))
		mux.HandleFunc("POST /api/v1/"+name+"/bulk-delete", s.operator(role, s.bulkDeleteEntities(name)))
	}
	s.analysisRoutes(mux)
	s.alertRoutes(mux)
	s.metricsRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		problem(w, http.StatusNotFound, "API route not found")
	})
	mux.Handle("/", frontend)
	return s.middleware(mux)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) operator(required string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("nra_session")
		if err != nil {
			problem(w, http.StatusUnauthorized, "login required")
			return
		}
		o, err := s.Store.Session(r.Context(), cookie.Value)
		if err != nil {
			problem(w, http.StatusUnauthorized, "session expired")
			return
		}
		ranks := map[string]int{"viewer": 1, "operator": 2, "admin": 3}
		if ranks[o.Role] < ranks[required] {
			problem(w, http.StatusForbidden, "insufficient role")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			expected := storage.Hash("csrf:" + cookie.Value)
			if subtle.ConstantTimeCompare([]byte(expected), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
				problem(w, http.StatusForbidden, "invalid CSRF token")
				return
			}
		}
		next(w, r.WithContext(context.WithValue(r.Context(), authKey{}, o)))
	}
}

func (s *Server) agent(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		id, err := s.Store.AuthenticateAgent(r.Context(), token)
		if err != nil || len(token) != 64 {
			problem(w, http.StatusUnauthorized, "invalid agent credential")
			return
		}
		next(w, r, id)
	}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if media := strings.Split(r.Header.Get("Content-Type"), ";")[0]; media != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		problem(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		problem(w, http.StatusBadRequest, "expected one JSON value")
		return false
	}
	return true
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]any{"error": map[string]any{"status": status, "message": message}})
}

func (s *Server) failure(w http.ResponseWriter, err error) {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		problem(w, http.StatusNotFound, "record not found")
	case errors.Is(err, storage.ErrStaleLease):
		problem(w, http.StatusConflict, err.Error())
	case errors.Is(err, storage.ErrProtectedEntity):
		problem(w, http.StatusConflict, err.Error())
	case errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23503"):
		problem(w, http.StatusConflict, "duplicate record or referenced record missing/in use")
	default:
		s.Log.Error("request failed", "error", err)
		problem(w, http.StatusInternalServerError, "operation failed")
	}
}

func page(r *http.Request) (int, int) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if limit == 0 {
		limit = 50
	}
	return max(1, min(limit, 200)), max(0, min(offset, 10000000))
}

func collection(w http.ResponseWriter, items any, total, limit, offset int) {
	respond(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}
