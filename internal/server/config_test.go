package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/vault"
)

func lockTestVault(t *testing.T) {
	t.Helper()

	lockPath := filepath.Join(os.TempDir(), "sofa-openbao-test.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open test vault lock %s: %v", lockPath, err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		_ = lockFile.Close()
		t.Fatalf("lock test vault %s: %v", lockPath, err)
	}
	t.Cleanup(func() {
		if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN); err != nil {
			t.Errorf("unlock test vault %s: %v", lockPath, err)
		}
		if err := lockFile.Close(); err != nil {
			t.Errorf("close test vault lock %s: %v", lockPath, err)
		}
	})
}

func openTestVaultClient(t *testing.T) *vault.Client {
	t.Helper()
	addr := os.Getenv("SOFA_TEST_OPENBAO_ADDR")
	if addr == "" {
		addr = "http://127.0.0.1:18200"
	}
	return vault.NewClient(addr)
}

func TestVaultInitUnsealAndSecretCRUD(t *testing.T) {
	lockTestVault(t)
	vc := openTestVaultClient(t)
	srv := server.New(server.Config{Vault: vc})

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	credFile := filepath.Join(os.TempDir(), "sofa-openbao-test-creds.json")

	// 1. Check initial status
	code, raw := doJSON(http.MethodGet, "/api/vault/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/vault/status expected 200, got %d: %s", code, raw)
	}
	var st struct {
		Initialized   bool `json:"initialized"`
		Sealed        bool `json:"sealed"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode vault status: %v", err)
	}

	// 2. Initialize if uninitialized (Shamir 1 key, threshold 1) and unseal
	if !st.Initialized {
		code, raw = doJSON(http.MethodPost, "/api/vault/init", nil)
		if code != http.StatusOK {
			t.Fatalf("POST /api/vault/init expected 200, got %d: %s", code, raw)
		}
		var initResp struct {
			UnsealKey string `json:"unseal_key"`
			RootToken string `json:"root_token"`
		}
		if err := json.Unmarshal(raw, &initResp); err != nil {
			t.Fatalf("decode init resp: %v", err)
		}
		if initResp.UnsealKey == "" || initResp.RootToken == "" {
			t.Fatalf("expected non-empty unseal_key and root_token, got %+v", initResp)
		}
		_ = os.WriteFile(credFile, raw, 0o600)

		code, raw = doJSON(http.MethodPost, "/api/vault/unseal", map[string]string{
			"unseal_key": initResp.UnsealKey,
			"token":      initResp.RootToken,
		})
		if code != http.StatusOK {
			t.Fatalf("POST /api/vault/unseal expected 200, got %d: %s", code, raw)
		}
	} else if !st.Authenticated || st.Sealed {
		saved, err := os.ReadFile(credFile)
		if err != nil {
			t.Fatalf("openbao-test already initialized but missing cached creds at %s (restart openbao-test): %v", credFile, err)
		}
		var initResp struct {
			UnsealKey string `json:"unseal_key"`
			RootToken string `json:"root_token"`
		}
		_ = json.Unmarshal(saved, &initResp)
		code, raw = doJSON(http.MethodPost, "/api/vault/unseal", map[string]string{
			"unseal_key": initResp.UnsealKey,
			"token":      initResp.RootToken,
		})
		if code != http.StatusOK {
			t.Fatalf("POST /api/vault/unseal with cached creds expected 200, got %d: %s", code, raw)
		}
	}

	// Verify unsealed
	code, raw = doJSON(http.MethodGet, "/api/vault/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/vault/status after unseal: %d %s", code, raw)
	}
	_ = json.Unmarshal(raw, &st)
	if !st.Initialized || st.Sealed {
		t.Fatalf("expected vault initialized and unsealed, got %+v", st)
	}

	// 3. Put a secret under KV v2
	code, raw = doJSON(http.MethodPut, "/api/vault/secrets/anthropic-api-key", map[string]string{
		"value": "sk-ant-super-secret-value",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT secret expected 200, got %d: %s", code, raw)
	}

	// 4. List secrets — returns names only, never raw secret values!
	code, raw = doJSON(http.MethodGet, "/api/vault/secrets", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/vault/secrets expected 200, got %d: %s", code, raw)
	}
	if bytes.Contains(raw, []byte("sk-ant-super-secret-value")) {
		t.Fatalf("GET /api/vault/secrets must never leak secret values, got: %s", raw)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatalf("decode secret names: %v", err)
	}
	found := false
	for _, n := range names {
		if n == "anthropic-api-key" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected anthropic-api-key in %v", names)
	}

	// 5. Delete secret and confirm removal
	code, raw = doJSON(http.MethodDelete, "/api/vault/secrets/anthropic-api-key", nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE secret expected 204, got %d: %s", code, raw)
	}
	_, raw = doJSON(http.MethodGet, "/api/vault/secrets", nil)
	_ = json.Unmarshal(raw, &names)
	for _, n := range names {
		if n == "anthropic-api-key" {
			t.Fatalf("expected deleted secret to be absent from %v", names)
		}
	}
}

func TestSkillLibraryScanAndOllamaModelDiscovery(t *testing.T) {
	// Fake Ollama HTTP boundary returning /api/tags
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen2.5-coder:32b"},{"name":"llama3.3:latest"}]}`))
	}))
	defer fakeOllama.Close()

	// Real temp Skill Library directory with two SKILL.md folders and one non-skill folder
	libDir := t.TempDir()
	skill1Dir := filepath.Join(libDir, "grill-with-docs")
	skill2Dir := filepath.Join(libDir, "tdd")
	noiseDir := filepath.Join(libDir, "not-a-skill")
	for _, d := range []string{skill1Dir, skill2Dir, noiseDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(skill1Dir, "SKILL.md"), []byte("---\nname: grill-with-docs\ndescription: Stress-test specs with documentation\n---\n# Body\n"), 0o644)
	_ = os.WriteFile(filepath.Join(skill2Dir, "SKILL.md"), []byte("---\nname: tdd\ndescription: Red green loop\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(noiseDir, "README.md"), []byte("ignored"), 0o644)

	srv := openTestServer(t)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// Register Skill Library
	code, raw := doJSON(http.MethodPost, "/api/skill-libraries", map[string]string{
		"label": "Personal Skills",
		"path":  libDir,
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/skill-libraries expected 201, got %d: %s", code, raw)
	}
	var lib struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &lib)

	// Discover skills across registered libraries
	code, raw = doJSON(http.MethodGet, "/api/skills", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/skills expected 200, got %d: %s", code, raw)
	}
	var discovered []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Path        string `json:"path"`
		LibraryID   string `json:"library_id"`
	}
	if err := json.Unmarshal(raw, &discovered); err != nil {
		t.Fatalf("decode skills: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("expected 2 skills, got %d: %+v", len(discovered), discovered)
	}
	if discovered[0].Name != "grill-with-docs" || discovered[0].Description != "Stress-test specs with documentation" || discovered[0].Path != skill1Dir {
		t.Fatalf("unexpected first skill: %+v", discovered[0])
	}
	if discovered[1].Name != "tdd" {
		t.Fatalf("unexpected second skill: %+v", discovered[1])
	}

	// Discover Ollama models via proxy endpoint
	code, raw = doJSON(http.MethodGet, "/api/providers/ollama/models?base_url="+fakeOllama.URL, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/providers/ollama/models expected 200, got %d: %s", code, raw)
	}
	var models []string
	if err := json.Unmarshal(raw, &models); err != nil {
		t.Fatalf("decode ollama models: %v", err)
	}
	if len(models) != 2 || models[0] != "llama3.3:latest" || models[1] != "qwen2.5-coder:32b" {
		t.Fatalf("unexpected ollama models: %v", models)
	}

	// Delete Skill Library -> skills list becomes empty
	code, _ = doJSON(http.MethodDelete, "/api/skill-libraries/"+lib.ID, nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE /api/skill-libraries expected 204, got %d", code)
	}
	_, raw = doJSON(http.MethodGet, "/api/skills", nil)
	_ = json.Unmarshal(raw, &discovered)
	if len(discovered) != 0 {
		t.Fatalf("expected 0 skills after deleting library, got %+v", discovered)
	}
}

func TestAgentProfilesAndProjectDeploymentConfiguration(t *testing.T) {
	srv := openTestServer(t)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// 1. Create an Agent Profile referencing OpenBao secret names (never raw values)
	code, raw := doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":                "Claude-Architect",
		"runner_type":         "pi",
		"provider":            "anthropic",
		"model":               "claude-sonnet-4-5",
		"api_key_secret_name": "anthropic-api-key",
		"thinking_level":      "high",
		"token_budget":        120000,
		"system_prompt":       "Focus on domain modeling.",
		"selected_skills":     []string{"/Users/thomaslamirault/.gemini/config/skills/grill-with-docs"},
		"allowed_secrets":     []string{"anthropic-api-key", "github-pat"},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/agent-profiles expected 201, got %d: %s", code, raw)
	}
	var profile struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &profile)
	if profile.ID == "" || profile.Name != "Claude-Architect" {
		t.Fatalf("unexpected profile: %s", raw)
	}

	// Update Agent Profile
	code, raw = doJSON(http.MethodPatch, "/api/agent-profiles/"+profile.ID, map[string]any{
		"token_budget": 150000,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH /api/agent-profiles expected 200, got %d: %s", code, raw)
	}

	// 2. Create a Deploy Target (Lightsail/SSH)
	code, raw = doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":                 "prod-lightsail",
		"target_type":          "lightsail",
		"config":               map[string]any{"host": "10.0.0.5", "user": "ubuntu", "region": "eu-west-3"},
		"instructions":         "Build linux/amd64 binary and restart systemd unit.",
		"require_confirmation": true,
		"allowed_secrets":      []string{"prod-ssh-key", "aws-lightsail-key"},
		"default_repository":   "https://github.com/ThomasLamirault/sofa",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/deploy-targets expected 201, got %d: %s", code, raw)
	}
	var target struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &target)
	if target.ID == "" || target.Name != "prod-lightsail" {
		t.Fatalf("unexpected deploy target: %s", raw)
	}
	code, raw = doJSON(http.MethodPatch, "/api/deploy-targets/"+target.ID, map[string]any{
		"require_confirmation": false,
		"instructions":         "Updated deploy instructions",
	})
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"require_confirmation":false`)) {
		t.Fatalf("PATCH /api/deploy-targets expected 200 with updated confirmation, got %d: %s", code, raw)
	}

	// 3. Assign the Agent Profile to the Design column by ID and set prompt/concurrency/timeout
	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var b struct {
		Columns []struct {
			ID               string  `json:"id"`
			Stage            string  `json:"stage"`
			AgentProfileID   *string `json:"agent_profile_id"`
			AgentProfileName string  `json:"agent_profile_name"`
			StagePrompt      string  `json:"stage_prompt"`
			MaxConcurrency   int     `json:"max_concurrency"`
			TimeoutSeconds   int     `json:"timeout_seconds"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &b)
	var designColID string
	for _, col := range b.Columns {
		if col.Stage == "design" {
			designColID = col.ID
		}
	}

	code, raw = doJSON(http.MethodPatch, "/api/columns/"+designColID, map[string]any{
		"agent_profile_id": profile.ID,
		"stage_prompt":     "Produce design.md with verifiable requirements.",
		"max_concurrency":  2,
		"timeout_seconds":  2400,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH /api/columns expected 200, got %d: %s", code, raw)
	}

	// Verify GET /api/board reflects the assigned AgentProfile name & settings
	_, boardRaw = doJSON(http.MethodGet, "/api/board", nil)
	_ = json.Unmarshal(boardRaw, &b)
	for _, col := range b.Columns {
		if col.Stage == "design" {
			if col.AgentProfileName != "Claude-Architect" || col.MaxConcurrency != 2 || col.TimeoutSeconds != 2400 || col.StagePrompt != "Produce design.md with verifiable requirements." {
				t.Fatalf("design column config not reflected in GET /api/board: %+v", col)
			}
		}
	}

	// 4. Delete Deploy Target and Agent Profile
	if c, _ := doJSON(http.MethodDelete, "/api/deploy-targets/"+target.ID, nil); c != http.StatusNoContent {
		t.Fatalf("DELETE deploy target expected 204, got %d", c)
	}
	if c, _ := doJSON(http.MethodDelete, "/api/agent-profiles/"+profile.ID, nil); c != http.StatusNoContent {
		t.Fatalf("DELETE agent profile expected 204, got %d", c)
	}

	// 5. Update and read global app settings (repositories_root)
	code, raw = doJSON(http.MethodPatch, "/api/settings", map[string]string{
		"repositories_root": "~/Workspaces/WorkspaceDev",
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH /api/settings expected 200, got %d: %s", code, raw)
	}
	code, raw = doJSON(http.MethodGet, "/api/settings", nil)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"repositories_root":"~/Workspaces/WorkspaceDev"`)) {
		t.Fatalf("GET /api/settings expected repositories_root persisted, got %d: %s", code, raw)
	}
}

func TestAgentProfileDeployTargetCRUDAndRuntimeInjection(t *testing.T) {
	store := openIsolatedTestStore(t)

	binDir := t.TempDir()
	envDump := filepath.Join(binDir, "env.txt")
	fakePi := filepath.Join(binDir, "fake-pi")
	script := `#!/bin/sh
printf 'TARGET=%s\nTYPE=%s\nARGS=%s\n' "$SOFA_DEPLOY_TARGET" "$SOFA_DEPLOY_TARGET_TYPE" "$*" > "` + envDump + `"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":5,"tokens_out":5}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{
		Store:   store,
		Runner:  runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		DataDir: t.TempDir(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 1. Create a Deploy Target
	code, raw := doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":                 "staging-ssh",
		"target_type":          "ssh",
		"config":               map[string]any{"host": "10.0.0.5", "user": "deploy"},
		"instructions":         "Deploy via docker compose up -d",
		"require_confirmation": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("create deploy target: %d %s", code, raw)
	}
	var dt struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &dt)

	// Configure deployment on the project; the legacy target remains only as historical test data.
	code, raw = doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name":       "deploy-project",
		"repository": "",
		"deployment_config": map[string]any{
			"target_type":     "ssh",
			"config":          map[string]any{"host": "10.0.0.5", "user": "deploy"},
			"instructions":    "Inline config is not the selected deploy target",
			"allowed_secrets": []string{},
			// Confirmation is covered in deploy_confirmation_test.go.
			"require_confirmation": false,
		},
		"transition_gates": map[string]any{
			"test": map[string]any{"mode": "human", "deploy_target_id": dt.ID},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create project deployment config: %d %s", code, raw)
	}
	var project struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &project)

	// 2. Create Agent Profile; its historical target assignment is not used by Deploy.
	code, raw = doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":             "Deployer-Bot",
		"provider":         "github-copilot",
		"model":            "gpt-5-mini",
		"deploy_target_id": dt.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create agent profile with deploy_target_id: %d %s", code, raw)
	}
	var prof struct {
		ID             string  `json:"id"`
		DeployTargetID *string `json:"deploy_target_id"`
	}
	_ = json.Unmarshal(raw, &prof)
	if prof.DeployTargetID != nil {
		t.Fatalf("legacy deploy_target_id should be ignored on profile create, got %s", raw)
	}

	// 3. Assign profile to Deploy and prove a legacy ticket target cannot override
	// the explicit Test-gate target.
	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var b struct {
		Columns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &b)
	var deployColID string
	for _, c := range b.Columns {
		if c.Stage == "deploy" {
			deployColID = c.ID
		}
	}
	code, raw = doJSON(http.MethodPatch, "/api/columns/"+deployColID, map[string]any{
		"agent_profile_id": prof.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("assign profile to deploy column: %d %s", code, raw)
	}

	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":            "Deploy using project config",
		"project_id":       project.ID,
		"deploy_target_id": dt.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var tk struct {
		ID             string  `json:"id"`
		DeployTargetID *string `json:"deploy_target_id"`
	}
	_ = json.Unmarshal(raw, &tk)
	if tk.DeployTargetID != nil {
		t.Fatalf("legacy deploy_target_id should be ignored on ticket create, got %s", raw)
	}
	code, raw = doJSON(http.MethodPatch, "/api/tickets/"+tk.ID, map[string]any{"deploy_target_id": dt.ID})
	if code != http.StatusOK {
		t.Fatalf("patch ticket with legacy deploy_target_id: %d %s", code, raw)
	}
	_ = json.Unmarshal(raw, &tk)
	if tk.DeployTargetID != nil {
		t.Fatalf("legacy deploy_target_id should be ignored on ticket update, got %s", raw)
	}

	code, raw = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/move", map[string]any{"stage": "deploy"})
	if code != http.StatusOK {
		t.Fatalf("move to deploy: %d %s", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun deploy: %d %s", code, raw)
	}

	waitForTestCondition(t, "profile deploy target runtime injection", func() (bool, string) {
		b, err := os.ReadFile(envDump)
		if err != nil {
			_, runs := doJSON(http.MethodGet, "/api/tickets/"+tk.ID+"/runs", nil)
			return false, fmt.Sprintf("environment dump not written: %v; runs: %s", err, runs)
		}
		ready := bytes.Contains(b, []byte("TARGET=staging-ssh")) && bytes.Contains(b, []byte("TYPE=ssh")) &&
			bytes.Contains(b, []byte("10.0.0.5")) && !bytes.Contains(b, []byte("Inline config is not the selected deploy target"))
		return ready, string(b)
	})

	// 4. Updating with the legacy field does not create a profile association.
	code, raw = doJSON(http.MethodPatch, "/api/agent-profiles/"+prof.ID, map[string]any{
		"deploy_target_id": dt.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("patch profile with legacy deploy_target_id: %d %s", code, raw)
	}
	var updated struct {
		DeployTargetID *string `json:"deploy_target_id"`
	}
	_ = json.Unmarshal(raw, &updated)
	if updated.DeployTargetID != nil {
		t.Fatalf("legacy deploy_target_id should be ignored on profile update, got %s", raw)
	}

	// A project without deployment configuration fails before invoking the runner.
	code, raw = doJSON(http.MethodPost, "/api/projects", map[string]any{"name": "unconfigured-project"})
	if code != http.StatusCreated {
		t.Fatalf("create project without deployment config: %d %s", code, raw)
	}
	var unconfigured struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &unconfigured)
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Deploy without project config",
		"project_id": unconfigured.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket for unconfigured project: %d %s", code, raw)
	}
	var missingConfigTicket struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &missingConfigTicket)
	_, _ = doJSON(http.MethodPost, "/api/tickets/"+missingConfigTicket.ID+"/move", map[string]any{"stage": "deploy"})
	before, _ := os.ReadFile(envDump)
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+missingConfigTicket.ID+"/rerun", nil)
	if code != http.StatusInternalServerError || !bytes.Contains(raw, []byte("deployment is not configured for this project")) {
		t.Fatalf("expected explicit missing deployment config error, got %d %s", code, raw)
	}
	after, _ := os.ReadFile(envDump)
	if !bytes.Equal(before, after) {
		t.Fatalf("runner executed despite missing deployment config: %s", after)
	}
}

func TestDeployRedactsLateAndJSONEscapedVaultSecretsInPromptsAPIAndLogs(t *testing.T) {
	lockTestVault(t)
	store := openIsolatedTestStore(t)
	vc := openTestVaultClient(t)

	// Ensure test OpenBao is initialized and unsealed using cached test creds.
	credFile := filepath.Join(os.TempDir(), "sofa-openbao-test-creds.json")
	st, err := vc.Status(t.Context())
	if err != nil {
		t.Fatalf("vault status: %v", err)
	}
	if !st.Initialized {
		initRes, err := vc.Init(t.Context())
		if err != nil {
			t.Fatalf("vault init: %v", err)
		}
		rawCreds, _ := json.Marshal(initRes)
		_ = os.WriteFile(credFile, rawCreds, 0o600)
		if _, err := vc.Unseal(t.Context(), initRes.UnsealKey, initRes.RootToken); err != nil {
			t.Fatalf("vault unseal: %v", err)
		}
	} else {
		saved, err := os.ReadFile(credFile)
		if err != nil {
			t.Fatalf("read cached openbao test creds %s: %v", credFile, err)
		}
		var initRes struct {
			UnsealKey string `json:"unseal_key"`
			RootToken string `json:"root_token"`
		}
		_ = json.Unmarshal(saved, &initRes)
		if _, err := vc.Unseal(t.Context(), initRes.UnsealKey, initRes.RootToken); err != nil {
			t.Fatalf("vault unseal with cached creds: %v", err)
		}
	}

	const (
		lateAmp   = `corp&host-01`
		lateAngle = `corp<host>`
		lateQuote = `corp"host`
		lateSlash = `corp\host`
	)
	// Remove values left by an interrupted prior run before exercising late insertion.
	for _, name := range []string{"late-amp-secret", "late-angle-secret", "late-quote-secret", "late-slash-secret"} {
		_ = vc.DeleteSecret(t.Context(), name)
	}

	binDir := t.TempDir()
	argsDump := filepath.Join(binDir, "args.txt")
	fakePi := filepath.Join(binDir, "fake-pi")
	// Echo both raw and JSON-escaped forms of the late Vault secrets to stdout to test terminal.log redaction.
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsDump + `"
printf 'ECHO_RAW=%s\n' 'corp&host-01'
printf 'ECHO_JSON=%s\n' 'corp\u0026host-01'
printf 'ECHO_ANGLE=%s\n' 'corp\u003chost\u003e'
printf 'ECHO_QUOTE=%s\n' 'corp\"host'
printf 'ECHO_SLASH=%s\n' 'corp\\host'
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":5,"tokens_out":5}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	srv := server.New(server.Config{
		Store:   store,
		Vault:   vc,
		Runner:  runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		DataDir: dataDir,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 1. Create project BEFORE the secrets exist in Vault (allowed_secrets is empty).
	code, raw := doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name": "late-secret-project",
		"deployment_config": map[string]any{
			"target_type": "ssh",
			"config": map[string]any{
				"host":     "203.0.113.10",
				"endpoint": "https://203.0.113.10",
				"path":     "/app",
				"user":     "ubuntu",
			},
			"instructions":         "Deploy to " + lateAmp + " " + lateAngle + " " + lateQuote + " " + lateSlash,
			"allowed_secrets":      []string{},
			"require_confirmation": false,
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create project before Vault secret: %d %s", code, raw)
	}
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &proj)

	// Create the explicit Test-gate target before storing the Vault values so its
	// persisted connection settings can exercise late-secret redaction.
	code, raw = doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":                 "late-secret-target",
		"target_type":          "ssh",
		"config":               map[string]any{"host": "203.0.113.10", "endpoint": "https://203.0.113.10", "path": "/app", "user": "ubuntu"},
		"instructions":         "Deploy to " + lateAmp + " " + lateAngle + " " + lateQuote + " " + lateSlash,
		"allowed_secrets":      []string{},
		"require_confirmation": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("create late-secret deploy target: %d %s", code, raw)
	}
	var target struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &target)
	code, raw = doJSON(http.MethodPatch, "/api/projects/"+proj.ID, map[string]any{
		"transition_gates": map[string]any{
			"test": map[string]any{"mode": "human", "deploy_target_id": target.ID},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("configure redaction Test-gate target: %d %s", code, raw)
	}

	// 2. Store the secrets in Vault AFTER project and target creation (not listed in allowed_secrets).
	secretNames := map[string]string{
		"late-amp-secret":   lateAmp,
		"late-angle-secret": lateAngle,
		"late-quote-secret": lateQuote,
		"late-slash-secret": lateSlash,
	}
	for name, value := range secretNames {
		secretName := name
		t.Cleanup(func() {
			_ = vc.DeleteSecret(context.Background(), secretName)
		})
		code, raw = doJSON(http.MethodPut, "/api/vault/secrets/"+secretName, map[string]string{"value": value})
		if code != http.StatusOK {
			t.Fatalf("PUT secret %s: %d %s", secretName, code, raw)
		}
	}

	// 3. GET /api/projects must redact all Vault values (raw and escaped).
	code, raw = doJSON(http.MethodGet, "/api/projects", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/projects: %d %s", code, raw)
	}
	forbidden := []string{
		lateAmp, `corp\u0026host-01`,
		lateAngle, `corp\u003chost\u003e`,
		lateQuote, `corp\"host`,
		lateSlash, `corp\\host`,
	}
	for _, leak := range forbidden {
		if bytes.Contains(raw, []byte(leak)) {
			t.Fatalf("GET /api/projects leaked %q:\n%s", leak, raw)
		}
	}
	if !bytes.Contains(raw, []byte("[REDACTED]")) {
		t.Fatalf("expected [REDACTED] in GET /api/projects:\n%s", raw)
	}

	// 4. POST /api/projects must reject a deployment_config containing an existing Vault secret.
	code, raw = doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name": "reject-secret-project",
		"deployment_config": map[string]any{
			"target_type": "ssh",
			"config":      map[string]any{"host": lateAmp},
		},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 when project deployment_config embeds a Vault secret, got %d: %s", code, raw)
	}

	// 5. Run Deploy stage and assert system prompt, initial prompt, and terminal.log leak nothing.
	code, raw = doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":     "Redaction-Bot",
		"provider": "github-copilot",
		"model":    "gpt-5-mini",
	})
	if code != http.StatusCreated {
		t.Fatalf("create profile: %d %s", code, raw)
	}
	var prof struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &prof)

	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var b struct {
		Columns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &b)
	var deployColID string
	for _, c := range b.Columns {
		if c.Stage == "deploy" {
			deployColID = c.ID
		}
	}
	code, raw = doJSON(http.MethodPatch, "/api/columns/"+deployColID, map[string]any{"agent_profile_id": prof.ID})
	if code != http.StatusOK {
		t.Fatalf("assign profile to deploy: %d %s", code, raw)
	}

	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Verify deploy redaction",
		"project_id": proj.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var tk struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &tk)
	_, _ = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/move", map[string]any{"stage": "deploy"})
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun deploy: %d %s", code, raw)
	}

	var capturedArgs []byte
	waitForTestCondition(t, "deploy args captured", func() (bool, string) {
		b, err := os.ReadFile(argsDump)
		if err != nil {
			return false, err.Error()
		}
		capturedArgs = b
		return bytes.Contains(b, []byte("[REDACTED]")), string(b)
	})
	for _, leak := range forbidden {
		if bytes.Contains(capturedArgs, []byte(leak)) {
			t.Fatalf("agent CLI args / deploy prompt leaked %q:\n%s", leak, capturedArgs)
		}
	}

	runsDir := filepath.Join(dataDir, "tickets", tk.ID, "runs")
	var terminalLog []byte
	waitForTestCondition(t, "deploy terminal.log flushed", func() (bool, string) {
		entries, err := os.ReadDir(runsDir)
		if err != nil {
			return false, err.Error()
		}
		for _, e := range entries {
			content, readErr := os.ReadFile(filepath.Join(runsDir, e.Name(), "terminal.log"))
			if readErr == nil && bytes.Contains(content, []byte("ECHO_SLASH=")) {
				terminalLog = content
				return true, string(content)
			}
		}
		return false, "waiting for ECHO_SLASH in terminal.log"
	})
	for _, leak := range forbidden {
		if bytes.Contains(terminalLog, []byte(leak)) {
			t.Fatalf("terminal.log leaked %q:\n%s", leak, terminalLog)
		}
	}
	if !bytes.Contains(terminalLog, []byte("ECHO_JSON=[REDACTED]")) || !bytes.Contains(terminalLog, []byte("ECHO_SLASH=[REDACTED]")) {
		t.Fatalf("expected JSON-escaped echoes to be redacted in terminal.log:\n%s", terminalLog)
	}
}
