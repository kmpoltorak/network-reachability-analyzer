package api

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/importer"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func (s *Server) endpoints(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	q := r.URL.Query()
	items, total, err := s.Store.Endpoints(r.Context(), q.Get("search"), q.Get("state"), q.Get("group"), q.Get("sort"), q.Get("direction") == "desc", limit, offset)
	if err != nil {
		s.failure(w, err)
		return
	}
	collection(w, items, total, limit, offset)
}

func (s *Server) endpoint(w http.ResponseWriter, r *http.Request) {
	e, err := s.Store.Endpoint(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, e)
}

func (s *Server) putEndpoint(w http.ResponseWriter, r *http.Request) {
	var e model.Endpoint
	if !decode(w, r, &e) {
		return
	}
	e.ID = r.PathValue("id")
	if e.ID == "" {
		e.ID = model.ID()
	}
	if e.PolicyID == "" {
		e.PolicyID = "default"
	}
	if err := e.Validate(); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.PutEndpoints(r.Context(), []model.Endpoint{e}); err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, e)
}

func (s *Server) deleteEndpoint(w http.ResponseWriter, r *http.Request) {
	deleted, err := s.Store.DeleteEndpoints(r.Context(), []string{r.PathValue("id")})
	if err != nil {
		s.failure(w, err)
		return
	}
	if deleted == 0 {
		s.failure(w, pgx.ErrNoRows)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) bulkEndpoints(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1000 {
		problem(w, http.StatusBadRequest, "select 1..1000 endpoints")
		return
	}
	var err error
	switch input.Action {
	case "delete":
		_, err = s.Store.DeleteEndpoints(r.Context(), input.IDs)
	case "enable", "disable":
		_, err = s.Store.Pool.Exec(r.Context(), `
			UPDATE endpoints SET enabled = $2, config = jsonb_set(config, '{enabled}', to_jsonb($2::boolean))
			WHERE id = ANY($1)`, input.IDs, input.Action == "enable")
	default:
		problem(w, http.StatusBadRequest, "action must be enable, disable or delete")
		return
	}
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) parseImport(w http.ResponseWriter, r *http.Request) (importer.Preview, bool) {
	var input importer.Request
	if !decode(w, r, &input) {
		return importer.Preview{}, false
	}
	preview, err := importer.Parse(input)
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return preview, false
	}
	// Query only the imported keys. Preview and apply use identical validation;
	// the database unique constraint closes a race with concurrent imports.
	keys := make([]string, len(preview.Endpoints))
	for i, e := range preview.Endpoints {
		keys[i] = e.Host
	}
	rows, err := s.Store.Pool.Query(r.Context(), "SELECT host, port FROM endpoints WHERE host = ANY($1)", keys)
	if err != nil {
		s.failure(w, err)
		return preview, false
	}
	defer rows.Close()
	existing := map[string]map[int]bool{}
	for rows.Next() {
		var host string
		var port int
		if err = rows.Scan(&host, &port); err != nil {
			s.failure(w, err)
			return preview, false
		}
		if existing[host] == nil {
			existing[host] = map[int]bool{}
		}
		existing[host][port] = true
	}
	if err = rows.Err(); err != nil {
		s.failure(w, err)
		return preview, false
	}
	filtered := preview.Endpoints[:0]
	for _, e := range preview.Endpoints {
		if existing[e.Host][e.Port] {
			preview.Duplicates++
		} else {
			filtered = append(filtered, e)
		}
	}
	preview.Endpoints = filtered
	return preview, true
}

func (s *Server) importPreview(w http.ResponseWriter, r *http.Request) {
	if preview, ok := s.parseImport(w, r); ok {
		respond(w, http.StatusOK, preview)
	}
}

func (s *Server) importApply(w http.ResponseWriter, r *http.Request) {
	preview, ok := s.parseImport(w, r)
	if !ok {
		return
	}
	if len(preview.Errors) > 0 {
		respond(w, http.StatusUnprocessableEntity, preview)
		return
	}
	if err := s.Store.PutEndpoints(r.Context(), preview.Endpoints); err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusCreated, preview)
}

func (s *Server) observations(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.Observations(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	items, err := s.Store.History(r.Context(), r.PathValue("id"), limit, offset)
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
}

func (s *Server) incidents(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	items, total, err := s.Store.Incidents(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("search"), limit, offset)
	if err != nil {
		s.failure(w, err)
		return
	}
	collection(w, items, total, limit, offset)
}

func (s *Server) incident(w http.ResponseWriter, r *http.Request) {
	i, err := s.Store.Incident(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, i)
}

func (s *Server) deleteIncident(w http.ResponseWriter, r *http.Request) {
	s.deleteIncidents(w, r, []string{r.PathValue("id")})
}

func (s *Server) bulkDeleteIncidents(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1000 {
		problem(w, http.StatusBadRequest, "select 1..1000 incidents")
		return
	}
	s.deleteIncidents(w, r, input.IDs)
}

func (s *Server) deleteIncidents(w http.ResponseWriter, r *http.Request, ids []string) {
	err := s.Store.DeleteIncidents(r.Context(), ids)
	if errors.Is(err, storage.ErrIncidentNotResolved) {
		problem(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	items, err := s.Store.Timeline(r.Context(), r.PathValue("id"), limit, offset)
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) incidentAction(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string `json:"action"`
		Note   string `json:"note"`
	}
	if !decode(w, r, &input) {
		return
	}
	actor := r.Context().Value(authKey{}).(storage.Operator).Username
	if err := s.Store.IncidentAction(r.Context(), r.PathValue("id"), input.Action, input.Note, actor); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.failure(w, err)
		} else {
			problem(w, http.StatusBadRequest, "invalid incident action or note")
		}
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}
