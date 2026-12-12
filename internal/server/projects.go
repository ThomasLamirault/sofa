package server

import (
	"encoding/json"
	"net/http"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

func (s *Server) registerProjectRoutes() {
	s.mux.HandleFunc("GET /api/projects", s.handleListProjects)
	s.mux.HandleFunc("POST /api/projects", s.handleCreateProject)
	s.mux.HandleFunc("PATCH /api/projects/{id}", s.handleUpdateProject)
	s.mux.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	s.mux.HandleFunc("PUT /api/projects/{id}/variables/{name}", s.handlePutProjectVariable)
	s.mux.HandleFunc("DELETE /api/projects/{id}/variables/{name}", s.handleDeleteProjectVariable)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	items, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	for i := range items {
		items[i] = redactProject(items[i], secrets)
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.ProjectInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	if in.DeploymentConfig != nil && deployConfigContainsVaultSecret(in.DeploymentConfig.Config, in.DeploymentConfig.Instructions, secrets) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project deployment configuration must not contain Vault secret values"})
		return
	}
	item, err := s.store.CreateProject(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, redactProject(item, secrets))
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.UpdateProjectInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	secrets := s.bestEffortVaultSecretValues(r.Context())
	if in.DeploymentConfig != nil && deployConfigContainsVaultSecret(in.DeploymentConfig.Config, in.DeploymentConfig.Instructions, secrets) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project deployment configuration must not contain Vault secret values"})
		return
	}
	item, err := s.store.UpdateProject(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, redactProject(item, secrets))
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	id := r.PathValue("id")
	if s.vault != nil {
		if proj, err := s.store.GetProject(r.Context(), id); err == nil {
			for _, varName := range proj.VariableNames {
				_ = s.vault.DeleteProjectVariable(r.Context(), proj.ID, varName)
			}
		}
	}
	if err := s.store.DeleteProject(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePutProjectVariable(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	if s.vault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "vault not configured"})
		return
	}
	projectID := r.PathValue("id")
	varName := r.PathValue("name")

	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeStoreError(w, err)
		return
	}

	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "value is required"})
		return
	}

	if err := s.vault.PutProjectVariable(r.Context(), projectID, varName, body.Value); err != nil {
		writeVaultError(w, err)
		return
	}

	updated, err := s.store.AddProjectVariableName(r.Context(), projectID, varName)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteProjectVariable(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	projectID := r.PathValue("id")
	varName := r.PathValue("name")

	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		writeStoreError(w, err)
		return
	}
	if s.vault != nil {
		if err := s.vault.DeleteProjectVariable(r.Context(), projectID, varName); err != nil {
			writeVaultError(w, err)
			return
		}
	}
	updated, err := s.store.RemoveProjectVariableName(r.Context(), projectID, varName)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
