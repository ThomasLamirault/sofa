package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/deploy"
	"github.com/ThomasLamirault/SoFa/internal/vault"
)

func (s *Server) registerConfigRoutes() {
	s.mux.HandleFunc("GET /api/agent-profiles", s.handleListAgentProfiles)
	s.mux.HandleFunc("POST /api/agent-profiles", s.handleCreateAgentProfile)
	s.mux.HandleFunc("PATCH /api/agent-profiles/{id}", s.handleUpdateAgentProfile)
	s.mux.HandleFunc("DELETE /api/agent-profiles/{id}", s.handleDeleteAgentProfile)

	s.mux.HandleFunc("GET /api/deploy-targets", s.handleListDeployTargets)
	s.mux.HandleFunc("POST /api/deploy-targets", s.handleCreateDeployTarget)
	s.mux.HandleFunc("PATCH /api/deploy-targets/{id}", s.handleUpdateDeployTarget)
	s.mux.HandleFunc("DELETE /api/deploy-targets/{id}", s.handleDeleteDeployTarget)

	s.mux.HandleFunc("PATCH /api/columns/{id}", s.handleUpdateColumn)
	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PATCH /api/settings", s.handleUpdateSettings)
}

func (s *Server) handleListAgentProfiles(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	items, err := s.store.ListAgentProfiles(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateAgentProfile(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.AgentProfileInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := s.store.CreateAgentProfile(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleUpdateAgentProfile(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.UpdateAgentProfileInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := s.store.UpdateAgentProfile(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteAgentProfile(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	if err := s.store.DeleteAgentProfile(r.Context(), r.PathValue("id")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListDeployTargets(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	items, err := s.store.ListDeployTargets(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	for i := range items {
		items[i] = redactDeployTarget(items[i], secrets)
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateDeployTarget(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.DeployTargetInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	if deployConfigContainsVaultSecret(in.Config, in.Instructions, secrets) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "deploy target connection settings must not contain Vault secret values"})
		return
	}
	item, err := s.store.CreateDeployTarget(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, redactDeployTarget(item, secrets))
}

func (s *Server) handleUpdateDeployTarget(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.UpdateDeployTargetInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	var cfg map[string]any
	if in.Config != nil {
		cfg = *in.Config
	}
	var instr string
	if in.Instructions != nil {
		instr = *in.Instructions
	}
	if deployConfigContainsVaultSecret(cfg, instr, secrets) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "deploy target connection settings must not contain Vault secret values"})
		return
	}
	item, err := s.store.UpdateDeployTarget(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, redactDeployTarget(item, secrets))
}

func (s *Server) allVaultSecretValues(ctx context.Context) ([]string, error) {
	if s.vault == nil {
		return nil, nil
	}
	names, err := s.vault.ListSecrets(ctx)
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(names))
	for _, name := range names {
		val, getErr := s.vault.GetSecret(ctx, name)
		if getErr != nil {
			if errors.Is(getErr, vault.ErrNotFound) {
				continue
			}
			return nil, getErr
		}
		if val != "" {
			values = append(values, val)
		}
	}
	return values, nil
}

func (s *Server) bestEffortVaultSecretValues(ctx context.Context) []string {
	values, err := s.allVaultSecretValues(ctx)
	if err != nil {
		return nil
	}
	return values
}

func deployConfigContainsVaultSecret(cfg map[string]any, instructions string, secrets []string) bool {
	if len(secrets) == 0 {
		return false
	}
	if deploy.ConfigContainsSecret(cfg, secrets) {
		return true
	}
	if instructions != "" {
		for _, form := range deploy.ExpandSecretForms(secrets) {
			if strings.Contains(instructions, form) {
				return true
			}
		}
	}
	return false
}

func redactDeployTarget(target board.DeployTarget, secrets []string) board.DeployTarget {
	if len(secrets) == 0 {
		return target
	}
	target.Config = deploy.RedactConfig(target.Config, secrets)
	target.Instructions = deploy.RedactSecretValues(target.Instructions, secrets)
	target.DefaultRepository = deploy.RedactSecretValues(target.DefaultRepository, secrets)
	return target
}

func redactProject(project board.Project, secrets []string) board.Project {
	if len(secrets) == 0 || project.DeploymentConfig == nil {
		return project
	}
	copied := *project.DeploymentConfig
	copied.Config = deploy.RedactConfig(copied.Config, secrets)
	copied.Instructions = deploy.RedactSecretValues(copied.Instructions, secrets)
	project.DeploymentConfig = &copied
	return project
}

func (s *Server) handleDeleteDeployTarget(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	if err := s.store.DeleteDeployTarget(r.Context(), r.PathValue("id")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateColumn(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.UpdateColumnInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	col, err := s.store.UpdateColumn(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.events.publish("column.updated", col)
	writeJSON(w, http.StatusOK, col)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	settings, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.AppSettings
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	settings, err := s.store.UpdateSettings(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
