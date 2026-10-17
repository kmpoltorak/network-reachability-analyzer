package api

import (
	"net/http"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	items, total, err := s.Store.Agents(r.Context(), limit, offset)
	if err != nil {
		s.failure(w, err)
		return
	}
	collection(w, items, total, limit, offset)
}

func (s *Server) provision(w http.ResponseWriter, r *http.Request) {
	var agent model.Agent
	if !decode(w, r, &agent) {
		return
	}
	if agent.Labels == nil {
		agent.Labels = map[string]string{}
	}
	if agent.Capabilities == nil {
		agent.Capabilities = []string{"tcp"}
	}
	if err := agent.Validate(); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	token, err := s.Store.Provision(r.Context(), agent)
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusCreated, map[string]any{"provision_token": token, "expires_in_seconds": 3600})
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.Token) != 64 {
		problem(w, http.StatusUnauthorized, "invalid provisioning token")
		return
	}
	agent, token, err := s.Store.Register(r.Context(), input.Token)
	if err != nil {
		problem(w, http.StatusUnauthorized, "invalid or expired provisioning token")
		return
	}
	respond(w, http.StatusCreated, map[string]any{"agent": agent, "token": token})
}

func (s *Server) updateAgent(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.Store.SetAgentEnabled(r.Context(), r.PathValue("id"), input.Enabled); err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) rotateAgent(w http.ResponseWriter, r *http.Request) {
	token, err := s.Store.RotateAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) agentTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := page(r)
	items, err := s.Store.AgentTasks(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		LastError string `json:"last_error"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.Store.Heartbeat(r.Context(), id, input.LastError); err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) acquire(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		Limit int `json:"limit"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Limit < 1 || input.Limit > 512 {
		problem(w, http.StatusBadRequest, "limit must be 1..512")
		return
	}
	tasks, err := s.Store.Acquire(r.Context(), id, input.Limit)
	if err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) ingest(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		Results []model.Result `json:"results"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.Results) == 0 || len(input.Results) > s.Store.Config.BatchSize {
		problem(w, http.StatusBadRequest, "result batch outside configured limits")
		return
	}
	for _, result := range input.Results {
		if err := result.Validate(); err != nil {
			problem(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.Store.Ingest(r.Context(), id, input.Results); err != nil {
		s.failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}
