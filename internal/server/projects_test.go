package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
)

func TestProjectsVaultVariablesTicketAssociationAndAgentContext(t *testing.T) {
	lockTestVault(t)
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	// Create a real local git repository for the Project
	localRepo := filepath.Join(t.TempDir(), "demo-project")
	if err := os.MkdirAll(localRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@sofa.local"},
		{"config", "user.name", "SoFa Test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = localRepo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(localRepo, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = localRepo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}

	// Fake pi captures CLI args and verifies Vault project env vars, while printing them so we can verify redaction
	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi")
	capturedArgs := filepath.Join(binDir, "args.txt")
	capturedEnv := filepath.Join(binDir, "env.txt")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + capturedArgs + `"
printf 'STAGING_API_KEY=%s\nSOFA_PROJECT_VAR_TEST_DB_DSN=%s\nSOFA_PROJECT_NAME=%s\n' "$STAGING_API_KEY" "$SOFA_PROJECT_VAR_TEST_DB_DSN" "$SOFA_PROJECT_NAME" > "` + capturedEnv + `"
printf 'LEAK_CHECK=%s\n' "$STAGING_API_KEY"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":100,"tokens_out":25}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	vClient := openTestVaultClient(t)
	credFile := filepath.Join(os.TempDir(), "sofa-openbao-test-creds.json")
	st, err := vClient.Status(ctx)
	if err != nil {
		t.Fatalf("vault status: %v", err)
	}
	if !st.Initialized {
		initRes, err := vClient.Init(ctx)
		if err != nil {
			t.Fatalf("vault init: %v", err)
		}
		rawCreds, _ := json.Marshal(initRes)
		_ = os.WriteFile(credFile, rawCreds, 0o600)
		if _, err := vClient.Unseal(ctx, initRes.UnsealKey, initRes.RootToken); err != nil {
			t.Fatalf("vault unseal: %v", err)
		}
	} else {
		saved, err := os.ReadFile(credFile)
		if err != nil {
			t.Fatalf("read test vault creds %s: %v", credFile, err)
		}
		var initRes struct {
			UnsealKey string `json:"unseal_key"`
			RootToken string `json:"root_token"`
		}
		if err := json.Unmarshal(saved, &initRes); err != nil {
			t.Fatalf("decode test vault creds: %v", err)
		}
		if _, err := vClient.Unseal(ctx, initRes.UnsealKey, initRes.RootToken); err != nil {
			t.Fatalf("vault unseal: %v", err)
		}
	}

	dataDir := t.TempDir()
	srv := server.New(server.Config{
		Store:   store,
		Vault:   vClient,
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

	// 1. Create a Deploy Target + Project
	code, raw := doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":        "staging-box",
		"target_type": "ssh",
		"config":      map[string]any{"host": "10.0.0.5"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create deploy target: %d %s", code, raw)
	}
	var dt struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &dt)

	code, raw = doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name":                     "SoFa App",
		"description":              "Kanban AI software factory",
		"repository":               localRepo,
		"default_deploy_target_id": dt.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/projects expected 201, got %d: %s", code, raw)
	}
	var proj struct {
		ID                    string   `json:"id"`
		Name                  string   `json:"name"`
		Repository            string   `json:"repository"`
		DefaultDeployTargetID *string  `json:"default_deploy_target_id"`
		VariableNames         []string `json:"variable_names"`
	}
	_ = json.Unmarshal(raw, &proj)
	if proj.ID == "" || proj.Repository != localRepo {
		t.Fatalf("unexpected created project: %+v", proj)
	}
	if proj.DefaultDeployTargetID != nil {
		t.Fatalf("legacy default_deploy_target_id should be ignored on POST /api/projects, got %s", raw)
	}

	// 2. Store Project variables in OpenBao Vault (never leaked in API response)
	code, raw = doJSON(http.MethodPut, "/api/projects/"+proj.ID+"/variables/STAGING_API_KEY", map[string]any{
		"value": "super-secret-staging-42",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT project variable expected 200, got %d: %s", code, raw)
	}
	if strings.Contains(string(raw), "super-secret-staging-42") {
		t.Fatalf("project variable secret leaked in HTTP response: %s", raw)
	}
	code, raw = doJSON(http.MethodPut, "/api/projects/"+proj.ID+"/variables/TEST_DB_DSN", map[string]any{
		"value": "postgres://staging-secret",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT second project variable expected 200, got %d: %s", code, raw)
	}

	code, listRaw := doJSON(http.MethodGet, "/api/projects", nil)
	if code != http.StatusOK || !strings.Contains(string(listRaw), "STAGING_API_KEY") || !strings.Contains(string(listRaw), "TEST_DB_DSN") {
		t.Fatalf("GET /api/projects expected variable names, got %d: %s", code, listRaw)
	}
	if strings.Contains(string(listRaw), "super-secret-staging-42") {
		t.Fatalf("GET /api/projects leaked raw secret value: %s", listRaw)
	}

	// 3. Link a ticket to the project. Repository inheritance remains, but legacy deploy target IDs are not copied onto new tickets.
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":            "Add light theme",
		"priority":         "high",
		"project_id":       proj.ID,
		"deploy_target_id": dt.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket with project_id: %d %s", code, raw)
	}
	var ticket struct {
		ID             string  `json:"id"`
		ProjectID      *string `json:"project_id"`
		ProjectName    string  `json:"project_name"`
		Repository     string  `json:"repository"`
		DeployTargetID *string `json:"deploy_target_id"`
	}
	_ = json.Unmarshal(raw, &ticket)
	if ticket.ProjectID == nil || *ticket.ProjectID != proj.ID || ticket.ProjectName != "SoFa App" {
		t.Fatalf("expected ticket linked to project SoFa App, got %+v", ticket)
	}
	if ticket.Repository != localRepo {
		t.Fatalf("expected ticket to inherit project repository %q, got %q", localRepo, ticket.Repository)
	}
	if ticket.DeployTargetID != nil {
		t.Fatalf("new ticket unexpectedly inherited a legacy deploy target ID: %+v", ticket.DeployTargetID)
	}

	// Filter board by project_id
	code, boardRaw := doJSON(http.MethodGet, "/api/board?project_id="+proj.ID, nil)
	if code != http.StatusOK || !strings.Contains(string(boardRaw), "Add light theme") {
		t.Fatalf("GET /api/board?project_id expected ticket, got %d: %s", code, boardRaw)
	}

	// 4. Move Ticket to Design & run agent -> verify Project context + Vault env vars + PTY redaction
	code, _ = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/move", map[string]any{"stage": "design"})
	if code != http.StatusOK {
		t.Fatalf("move ticket to design failed: %d", code)
	}
	code, runRaw := doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun ticket failed: %d %s", code, runRaw)
	}
	var runResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(runRaw, &runResp); err != nil {
		t.Fatalf("decode rerun response: %v (%s)", err, runRaw)
	}
	if runResp.ID == "" {
		t.Fatalf("rerun response did not include a run ID: %s", runRaw)
	}

	// The rerun response identifies the run synchronously, but the fake agent's
	// ready event is persisted asynchronously. Wait for that exact run rather
	// than accepting any ready run.
	waitForTestCondition(t, "project ticket run ready", func() (bool, string) {
		code, runsRaw := doJSON(http.MethodGet, "/api/tickets/"+ticket.ID+"/runs", nil)
		if code != http.StatusOK {
			return false, fmt.Sprintf("list ticket runs returned %d: %s", code, runsRaw)
		}
		var runs []struct {
			ID           string `json:"id"`
			Status       string `json:"status"`
			ErrorMessage string `json:"error_message"`
		}
		if err := json.Unmarshal(runsRaw, &runs); err != nil {
			return false, fmt.Sprintf("decode ticket runs: %v (%s)", err, runsRaw)
		}
		for _, run := range runs {
			if run.ID != runResp.ID {
				continue
			}
			if run.Status == "failed" || run.Status == "cancelled" {
				return false, fmt.Sprintf("run %s ended with status %s: %s", run.ID, run.Status, run.ErrorMessage)
			}
			return run.Status == "ready", string(runsRaw)
		}
		return false, string(runsRaw)
	})

	argsBytes, err := os.ReadFile(capturedArgs)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	argsStr := string(argsBytes)
	for _, want := range []string{"Project: SoFa App", "Kanban AI software factory", "STAGING_API_KEY", "TEST_DB_DSN"} {
		if !strings.Contains(argsStr, want) {
			t.Fatalf("expected agent prompt context to include %q; got:\n%s", want, argsStr)
		}
	}
	if strings.Contains(argsStr, "super-secret-staging-42") {
		t.Fatalf("agent CLI prompt must NOT include raw secret values; got:\n%s", argsStr)
	}

	envBytes, err := os.ReadFile(capturedEnv)
	if err != nil {
		t.Fatalf("read captured env: %v", err)
	}
	envStr := string(envBytes)
	if !strings.Contains(envStr, "STAGING_API_KEY=super-secret-staging-42") ||
		!strings.Contains(envStr, "SOFA_PROJECT_VAR_TEST_DB_DSN=postgres://staging-secret") ||
		!strings.Contains(envStr, "SOFA_PROJECT_NAME=SoFa App") {
		t.Fatalf("expected Vault project env vars in agent process, got:\n%s", envStr)
	}

	// Persisted terminal.log must redact the project secret!
	logPath := filepath.Join(dataDir, "tickets", ticket.ID, "runs", runResp.ID, "terminal.log")
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read terminal.log: %v", err)
	}
	if strings.Contains(string(logRaw), "super-secret-staging-42") || !strings.Contains(string(logRaw), "[REDACTED]") {
		t.Fatalf("expected project variable to be redacted in terminal.log, got:\n%s", string(logRaw))
	}

	// 5. Delete variable and delete project
	code, raw = doJSON(http.MethodDelete, "/api/projects/"+proj.ID+"/variables/STAGING_API_KEY", nil)
	if code != http.StatusOK || strings.Contains(string(raw), "STAGING_API_KEY") {
		t.Fatalf("DELETE project variable failed: %d %s", code, raw)
	}
	code, _ = doJSON(http.MethodDelete, "/api/projects/"+proj.ID, nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE /api/projects/{id} expected 204, got %d", code)
	}
}

func TestProjectDeploymentConfigPersistenceValidationAndRuntimeUpdates(t *testing.T) {
	store := openIsolatedTestStore(t)

	binDir := t.TempDir()
	argsDump := filepath.Join(binDir, "args.txt")
	fakePi := filepath.Join(binDir, "fake-pi")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsDump + `"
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

	// 1. Secret-like keys and embedded secret values in deployment_config are rejected (400).
	for _, badCfg := range []map[string]any{
		{"host": "10.0.0.5", "password": "hunter2"},
		{"host": "10.0.0.5", "token": "ghp_SECRET"},
		{"endpoint": "https://user:pass@example.com"},
	} {
		code, raw := doJSON(http.MethodPost, "/api/projects", map[string]any{
			"name": "BadSecretProject",
			"deployment_config": map[string]any{
				"target_type": "ssh",
				"config":      badCfg,
			},
		})
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 for secret-like deployment_config %v, got %d: %s", badCfg, code, raw)
		}
	}

	// 2. POST /api/projects round-trip with require_confirmation omitted (defaults to true)
	// and legitimate non-secret keys (auth_method, secret_name) accepted; legacy default_deploy_target_id ignored.
	code, raw := doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name":                     "LightsailApp",
		"repository":               "",
		"default_deploy_target_id": "00000000-0000-0000-0000-000000000099",
		"deployment_config": map[string]any{
			"target_type": "lightsail",
			"config": map[string]any{
				"host":        "10.0.0.10",
				"user":        "ubuntu",
				"region":      "eu-west-3",
				"port":        22,
				"auth_method": "key",
				"secret_name": "prod-ssh-key",
			},
			"instructions":    "  deploy v1  ",
			"allowed_secrets": []string{"prod-ssh-key", " prod-ssh-key "},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/projects expected 201, got %d: %s", code, raw)
	}
	var created struct {
		ID                    string  `json:"id"`
		Name                  string  `json:"name"`
		DefaultDeployTargetID *string `json:"default_deploy_target_id"`
		DeploymentConfig      *struct {
			TargetType          string         `json:"target_type"`
			Config              map[string]any `json:"config"`
			Instructions        string         `json:"instructions"`
			RequireConfirmation *bool          `json:"require_confirmation"`
			AllowedSecrets      []string       `json:"allowed_secrets"`
		} `json:"deployment_config"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode created project: %v", err)
	}
	if created.DefaultDeployTargetID != nil {
		t.Fatalf("expected default_deploy_target_id ignored on create, got %s", raw)
	}
	if created.DeploymentConfig == nil || created.DeploymentConfig.TargetType != "lightsail" ||
		created.DeploymentConfig.Config["host"] != "10.0.0.10" ||
		created.DeploymentConfig.Instructions != "deploy v1" ||
		created.DeploymentConfig.RequireConfirmation == nil || !*created.DeploymentConfig.RequireConfirmation ||
		len(created.DeploymentConfig.AllowedSecrets) != 1 || created.DeploymentConfig.AllowedSecrets[0] != "prod-ssh-key" {
		t.Fatalf("unexpected deployment_config on create: %s", raw)
	}

	// Verify GET /api/projects returns identical deployment_config.
	code, raw = doJSON(http.MethodGet, "/api/projects", nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"host":"10.0.0.10"`) || !strings.Contains(string(raw), `"require_confirmation":true`) {
		t.Fatalf("GET /api/projects did not round-trip deployment_config: %d %s", code, raw)
	}

	// 3. PATCH with invalid target_type returns 400 and does NOT modify stored config.
	code, raw = doJSON(http.MethodPatch, "/api/projects/"+created.ID, map[string]any{
		"deployment_config": map[string]any{"target_type": "bogus"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid target_type expected 400, got %d: %s", code, raw)
	}
	_, raw = doJSON(http.MethodGet, "/api/projects", nil)
	if !strings.Contains(string(raw), `"host":"10.0.0.10"`) {
		t.Fatalf("invalid PATCH mutated stored deployment_config: %s", raw)
	}

	// 4. Inline project deployment_config is persisted, but it is not an implicit
	// deploy target. Deploy without an explicit Test-gate target must fail before
	// invoking the agent, even when deployment_config is populated.
	code, raw = doJSON(http.MethodPatch, "/api/projects/"+created.ID, map[string]any{
		"deployment_config": map[string]any{
			"target_type":          "ssh",
			"config":               map[string]any{"host": "10.0.0.20", "user": "deploy"},
			"instructions":         "inline config must not deploy",
			"require_confirmation": false,
			"allowed_secrets":      []string{},
		},
	})
	if code != http.StatusOK || !strings.Contains(string(raw), `"name":"LightsailApp"`) || !strings.Contains(string(raw), `"host":"10.0.0.20"`) {
		t.Fatalf("PATCH deployment_config failed: %d %s", code, raw)
	}

	code, raw = doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":     "Deploy-Updater-Bot",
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
	_, _ = doJSON(http.MethodPatch, "/api/columns/"+deployColID, map[string]any{"agent_profile_id": prof.ID})
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Deploy without an explicit target",
		"project_id": created.ID,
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
	if code != http.StatusInternalServerError || !strings.Contains(string(raw), "deployment is not configured for this project") {
		t.Fatalf("expected inline config not to configure Deploy, got %d %s", code, raw)
	}
	if _, err := os.Stat(argsDump); !os.IsNotExist(err) {
		t.Fatalf("runner executed without an explicit gate target (stat error %v)", err)
	}

	// An explicit Test-gate target remains supported and takes precedence over
	// the project's inline deployment_config.
	code, raw = doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":                 "explicit-gate-target",
		"target_type":          "ssh",
		"config":               map[string]any{"host": "10.0.0.30", "user": "gate-deploy"},
		"instructions":         "explicit gate target instructions",
		"require_confirmation": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("create explicit gate target: %d %s", code, raw)
	}
	var target struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &target)
	code, raw = doJSON(http.MethodPatch, "/api/projects/"+created.ID, map[string]any{
		"transition_gates": map[string]any{
			"test": map[string]any{"mode": "human", "deploy_target_id": target.ID},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("configure Test-gate deploy target: %d %s", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun deploy with explicit gate target: %d %s", code, raw)
	}
	waitForTestCondition(t, "explicit Test-gate target injected into Deploy run", func() (bool, string) {
		b, err := os.ReadFile(argsDump)
		if err != nil {
			return false, err.Error()
		}
		s := string(b)
		return strings.Contains(s, "10.0.0.30") && strings.Contains(s, "explicit gate target instructions") &&
			!strings.Contains(s, "10.0.0.20") && !strings.Contains(s, "inline config must not deploy"), s
	})

	// 5. PATCH {"clear_deployment": true} clears deployment_config to null (both PATCH response and GET).
	code, raw = doJSON(http.MethodPatch, "/api/projects/"+created.ID, map[string]any{
		"clear_deployment": true,
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH clear_deployment expected 200, got %d: %s", code, raw)
	}
	var cleared struct {
		DeploymentConfig any `json:"deployment_config"`
	}
	_ = json.Unmarshal(raw, &cleared)
	if cleared.DeploymentConfig != nil {
		t.Fatalf("expected deployment_config nil after clear_deployment, got %s", raw)
	}
	_, raw = doJSON(http.MethodGet, "/api/projects", nil)
	if strings.Contains(string(raw), `"deployment_config":{`) {
		t.Fatalf("expected deployment_config omitted/null in GET /api/projects after clear, got %s", raw)
	}
}
