package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/skills"
)

func (s *Server) registerSkillRoutes() {
	s.mux.HandleFunc("GET /api/skill-libraries", s.handleListSkillLibraries)
	s.mux.HandleFunc("POST /api/skill-libraries", s.handleCreateSkillLibrary)
	s.mux.HandleFunc("DELETE /api/skill-libraries/{id}", s.handleDeleteSkillLibrary)
	s.mux.HandleFunc("GET /api/skills", s.handleListSkills)
	s.mux.HandleFunc("GET /api/providers/ollama/models", s.handleOllamaModels)
	s.mux.HandleFunc("GET /api/providers/{provider}/models", s.handleProviderModels)
}

func (s *Server) handleListSkillLibraries(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	libs, err := s.store.ListSkillLibraries(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, libs)
}

func (s *Server) handleCreateSkillLibrary(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var body struct {
		Label string `json:"label"`
		Path  string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	lib, err := s.store.CreateSkillLibrary(r.Context(), body.Label, body.Path)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, lib)
}

func (s *Server) handleDeleteSkillLibrary(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	if err := s.store.DeleteSkillLibrary(r.Context(), r.PathValue("id")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	libs, err := s.store.ListSkillLibraries(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	all := []skills.Skill{}
	for _, lib := range libs {
		found, err := skills.ScanLibrary(lib)
		if err != nil {
			continue
		}
		all = append(all, found...)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Name == all[j].Name {
			return all[i].Path < all[j].Path
		}
		return all[i].Name < all[j].Name
	})
	writeJSON(w, http.StatusOK, all)
}

func (s *Server) handleOllamaModels(w http.ResponseWriter, r *http.Request) {
	baseURL := strings.TrimSpace(r.URL.Query().Get("base_url"))
	if baseURL == "" {
		baseURL = "http://127.0.0.1:11434"
	}
	baseURL = strings.TrimRight(baseURL, "/")

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "ollama returned non-200"})
		return
	}

	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid ollama response"})
		return
	}
	names := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		if m.Name != "" {
			names = append(names, m.Name)
		}
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, names)
}

func (s *Server) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if provider == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provider is required"})
		return
	}
	if provider == "ollama" {
		s.handleOllamaModels(w, r)
		return
	}

	piBin := strings.TrimSpace(os.Getenv("SOFA_PI_BIN"))
	if piBin == "" {
		piBin = "pi"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Run pi --offline --list-models <provider> in a temp dir with host auth.json symlinked
	// so OAuth subscriptions (like github-copilot or openai-codex) report their available models cleanly.
	tmpDir, err := os.MkdirTemp("", "sofa-pi-models-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer os.RemoveAll(tmpDir)

	authFile := os.Getenv("SOFA_PI_AUTH_PATH")
	if authFile == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil {
			authFile = filepath.Join(home, ".pi", "agent", "auth.json")
		}
	}
	if authFile != "" {
		if st, sErr := os.Stat(authFile); sErr == nil && !st.IsDir() {
			_ = os.Symlink(authFile, filepath.Join(tmpDir, "auth.json"))
		}
	}

	cmd := exec.CommandContext(ctx, piBin, "--offline", "--list-models", provider)
	cmd.Env = append(os.Environ(), "PI_CODING_AGENT_DIR="+tmpDir)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("pi list models failed: %v", err)})
		return
	}

	models := []string{}
	seen := map[string]struct{}{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], provider) {
			m := fields[1]
			if _, dup := seen[m]; !dup {
				seen[m] = struct{}{}
				models = append(models, m)
			}
		}
	}
	if len(models) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("No %s models available yet — run 'pi' and '/login %s' in your terminal first.", provider, provider),
		})
		return
	}
	sort.Strings(models)
	writeJSON(w, http.StatusOK, models)
}
