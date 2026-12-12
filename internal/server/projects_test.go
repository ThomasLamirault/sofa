package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Repository    string   `json:"repository"`
		VariableNames []string `json:"variable_names"`
	}
	_ = json.Unmarshal(raw, &proj)
	if proj.ID == "" || proj.Repository != localRepo {
		t.Fatalf("unexpected created project: %+v", proj)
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
	// than accepting any ready run, and allow for slower -race/Postgres runs.
	deadline := time.Now().Add(30 * time.Second)
	for {
		code, runsRaw := doJSON(http.MethodGet, "/api/tickets/"+ticket.ID+"/runs", nil)
		if code != http.StatusOK {
			t.Fatalf("list ticket runs returned %d: %s", code, runsRaw)
		}
		var runs []struct {
			ID           string `json:"id"`
			Status       string `json:"status"`
			ErrorMessage string `json:"error_message"`
		}
		if err := json.Unmarshal(runsRaw, &runs); err != nil {
			t.Fatalf("decode ticket runs: %v (%s)", err, runsRaw)
		}
		ready := false
		for _, run := range runs {
			if run.ID != runResp.ID {
				continue
			}
			switch run.Status {
			case "ready":
				ready = true
			case "failed", "cancelled":
				t.Fatalf("run %s ended with status %s: %s", run.ID, run.Status, run.ErrorMessage)
			}
			break
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for run %s to become ready: %s", runResp.ID, runsRaw)
		}
		time.Sleep(50 * time.Millisecond)
	}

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
