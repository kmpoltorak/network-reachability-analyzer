package api

import (
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.Username) > 100 || len(input.Password) > 72 {
		problem(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	// Ignore forwarded addresses: only a configured trusted proxy could vouch for them.
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	token, operator, err := s.Store.Login(r.Context(), input.Username, input.Password, remote)
	if errors.Is(err, storage.ErrCredentials) {
		problem(w, http.StatusUnauthorized, err.Error())
		return
	}
	if errors.Is(err, storage.ErrRateLimited) {
		w.Header().Set("Retry-After", "900")
		problem(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if err != nil {
		s.failure(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "nra_session", Value: token, Path: "/", HttpOnly: true,
		Secure: s.Store.Config.SecureCookies, SameSite: http.SameSiteStrictMode,
		MaxAge: 8 * 3600, Expires: time.Now().Add(8 * time.Hour),
	})
	respond(w, http.StatusOK, map[string]any{"operator": operator, "csrf_token": storage.Hash("csrf:" + token)})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie("nra_session")
	respond(w, http.StatusOK, map[string]any{
		"operator":   r.Context().Value(authKey{}),
		"csrf_token": storage.Hash("csrf:" + cookie.Value),
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie("nra_session")
	if err := s.Store.Logout(r.Context(), cookie.Value); err != nil {
		s.failure(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "nra_session", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.Store.Config.SecureCookies, SameSite: http.SameSiteStrictMode,
	})
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) operators(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.Operators(r.Context())
	if err != nil {
		s.failure(w, err)
		return
	}
	collection(w, items, len(items), 1000, 0)
}

func (s *Server) putOperator(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
		Disabled bool   `json:"disabled"`
	}
	if !decode(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if id == "new" {
		id = model.ID()
	}
	operator := r.Context().Value(authKey{}).(storage.Operator)
	if id == operator.ID && (input.Disabled || input.Role != "admin") {
		problem(w, http.StatusBadRequest, "cannot disable or demote the active administrator")
		return
	}
	err := s.Store.PutOperator(r.Context(), storage.Operator{
		ID: id, Username: input.Username, Role: input.Role, Disabled: input.Disabled,
	}, input.Password)
	if err != nil {
		problem(w, http.StatusBadRequest, "operator could not be saved; check username, role and password length (12..72 bytes)")
		return
	}
	respond(w, http.StatusOK, map[string]string{"id": id})
}
