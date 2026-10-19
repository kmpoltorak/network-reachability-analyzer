package api

import (
	"net/http"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

type group struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
}

func (s *Server) entities(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset := page(r)
		items, total, err := s.Store.Entities(r.Context(), table, limit, offset)
		if err != nil {
			s.failure(w, err)
			return
		}
		collection(w, items, total, limit, offset)
	}
}

func (s *Server) putEntity(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "new" {
			id = model.ID()
		}
		var value any
		var err error
		switch table {
		case "groups":
			var g group
			if !decode(w, r, &g) {
				return
			}
			if g.Name == "" || len(g.Name) > 100 {
				problem(w, http.StatusBadRequest, "group name required (max 100 bytes)")
				return
			}
			err, value = model.Labels(g.Labels), g
		case "policies":
			var p model.Policy
			if !decode(w, r, &p) {
				return
			}
			if p.Selector == nil {
				p.Selector = map[string]string{}
			}
			err, value = p.Validate(), p
		case "destinations":
			var d alerts.Destination
			if !decode(w, r, &d) {
				return
			}
			err, value = d.Validate(), d
		case "alert_rules":
			var rule alerts.Rule
			if !decode(w, r, &rule) {
				return
			}
			err, value = rule.Validate(), rule
		case "maintenance":
			var m alerts.Maintenance
			if !decode(w, r, &m) {
				return
			}
			err, value = m.Validate(), m
		}
		if err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
		if err = s.Store.PutEntity(r.Context(), table, id, value); err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) deleteEntity(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DeleteEntity(r.Context(), table, r.PathValue("id")); err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) bulkDeleteEntities(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			IDs []string `json:"ids"`
		}
		if !decode(w, r, &input) {
			return
		}
		if len(input.IDs) == 0 || len(input.IDs) > 1000 {
			problem(w, http.StatusBadRequest, "select 1..1000 entries")
			return
		}
		if err := s.Store.DeleteEntities(r.Context(), table, input.IDs); err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
