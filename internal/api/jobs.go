package api

import (
	"errors"
	"net/http"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func (s *Server) analysisRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/incidents/{id}/analyses", s.operator("viewer", func(w http.ResponseWriter, r *http.Request) {
		limit, offset := page(r)
		items, err := s.Store.Analyses(r.Context(), r.PathValue("id"), limit, offset)
		if err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"items": items})
	}))
	mux.HandleFunc("POST /api/v1/incidents/{id}/analyses", s.operator("operator", func(w http.ResponseWriter, r *http.Request) {
		id, err := s.Store.QueueAnalysis(r.Context(), r.PathValue("id"), true)
		switch {
		case errors.Is(err, storage.ErrAnalysisDisabled):
			problem(w, http.StatusServiceUnavailable, err.Error())
		case errors.Is(err, storage.ErrAnalysisCooldown):
			problem(w, http.StatusTooManyRequests, err.Error())
		case err != nil:
			s.failure(w, err)
		default:
			respond(w, http.StatusAccepted, map[string]string{"id": id})
		}
	}))
}

func (s *Server) alertRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/deliveries", s.operator("viewer", func(w http.ResponseWriter, r *http.Request) {
		limit, offset := page(r)
		items, total, err := s.Store.Deliveries(r.Context(), limit, offset)
		if err != nil {
			s.failure(w, err)
			return
		}
		collection(w, items, total, limit, offset)
	}))
	mux.HandleFunc("POST /api/v1/destinations/{id}/test", s.operator("admin", func(w http.ResponseWriter, r *http.Request) {
		id, err := s.Store.TestNotification(r.Context(), r.PathValue("id"))
		if err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusAccepted, map[string]string{"id": id})
	}))
}
