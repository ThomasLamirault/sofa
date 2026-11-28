package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ThomasLamirault/SoFa/internal/vault"
)

func (s *Server) registerVaultRoutes() {
	s.mux.HandleFunc("GET /api/vault/status", s.handleVaultStatus)
	s.mux.HandleFunc("POST /api/vault/init", s.handleVaultInit)
	s.mux.HandleFunc("POST /api/vault/unseal", s.handleVaultUnseal)
	s.mux.HandleFunc("GET /api/vault/secrets", s.handleVaultListSecrets)
	s.mux.HandleFunc("PUT /api/vault/secrets/{name}", s.handleVaultPutSecret)
	s.mux.HandleFunc("DELETE /api/vault/secrets/{name}", s.handleVaultDeleteSecret)
}

func (s *Server) handleVaultStatus(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	st, err := s.vault.Status(r.Context())
	if err != nil {
		writeVaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleVaultInit(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	res, err := s.vault.Init(r.Context())
	if err != nil {
		writeVaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleVaultUnseal(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	var body struct {
		UnsealKey string `json:"unseal_key"`
		Token     string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	st, err := s.vault.Unseal(r.Context(), body.UnsealKey, body.Token)
	if err != nil {
		writeVaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleVaultListSecrets(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	names, err := s.vault.ListSecrets(r.Context())
	if err != nil {
		writeVaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, names)
}

func (s *Server) handleVaultPutSecret(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	name := r.PathValue("name")
	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "value is required"})
		return
	}
	if err := s.vault.PutSecret(r.Context(), name, body.Value); err != nil {
		writeVaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

func (s *Server) handleVaultDeleteSecret(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	name := r.PathValue("name")
	if err := s.vault.DeleteSecret(r.Context(), name); err != nil {
		writeVaultError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeVaultError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vault.ErrInvalidSecretName):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, vault.ErrLocked):
		writeJSON(w, http.StatusLocked, map[string]string{"error": err.Error()})
	case errors.Is(err, vault.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
}
