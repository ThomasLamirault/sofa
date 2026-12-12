package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
)

type confirmationTestRequest func(method, path string, payload any) (int, []byte)

func newDeployConfirmationFixture(t *testing.T, requireConfirmation bool) (confirmationTestRequest, string, string) {
	t.Helper()
	store := openIsolatedTestStore(t)
	marker := filepath.Join(t.TempDir(), "agent-started")
	fakeAgent := filepath.Join(t.TempDir(), "fake-agent")
	script := `#!/bin/sh
: > "` + marker + `"
curl -s -X POST "$SOFA_BRIDGE_URL" -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" -H "Content-Type: application/json" -d '{"status":"ready"}' >/dev/null
`
	if err := os.WriteFile(fakeAgent, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{
		Store:   store,
		Runner:  runner.NewPiDriver(runner.PiDriverConfig{Binary: fakeAgent}),
		DataDir: t.TempDir(),
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	srv.SetBridgeBaseURL(ts.URL)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req, err := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var raw bytes.Buffer
		_, _ = raw.ReadFrom(resp.Body)
		return resp.StatusCode, raw.Bytes()
	}

	code, raw := doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":                 "confirmation-target",
		"target_type":          "ssh",
		"config":               map[string]any{"host": "example.test", "user": "deploy"},
		"instructions":         "deploy",
		"require_confirmation": requireConfirmation,
	})
	if code != http.StatusCreated {
		t.Fatalf("create deploy target: %d %s", code, raw)
	}
	var target struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &target); err != nil {
		t.Fatal(err)
	}

	code, raw = doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name": "confirmation-project",
		"transition_gates": map[string]any{
			"test": map[string]any{"mode": "human", "deploy_target_id": target.ID},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %s", code, raw)
	}
	var project struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}

	code, raw = doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":     "confirmation-agent",
		"provider": "github-copilot",
		"model":    "gpt-5-mini",
	})
	if code != http.StatusCreated {
		t.Fatalf("create agent profile: %d %s", code, raw)
	}
	var profile struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}

	_, raw = doJSON(http.MethodGet, "/api/board", nil)
	var boardResponse struct {
		Columns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(raw, &boardResponse); err != nil {
		t.Fatal(err)
	}
	var deployColumnID string
	for _, column := range boardResponse.Columns {
		if column.Stage == string(board.StageDeploy) {
			deployColumnID = column.ID
			break
		}
	}
	if deployColumnID == "" {
		t.Fatal("Deploy column not found")
	}
	code, raw = doJSON(http.MethodPatch, "/api/columns/"+deployColumnID, map[string]any{"agent_profile_id": profile.ID})
	if code != http.StatusOK {
		t.Fatalf("assign deploy profile: %d %s", code, raw)
	}

	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{"title": "confirmation test", "project_id": project.ID})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var ticket struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &ticket); err != nil {
		t.Fatal(err)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/move", map[string]string{"stage": "deploy"})
	if code != http.StatusOK {
		t.Fatalf("move ticket to Deploy: %d %s", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun ticket: %d %s", code, raw)
	}
	return doJSON, ticket.ID, marker
}

func waitForRunStatus(t *testing.T, doJSON confirmationTestRequest, ticketID string, expected board.ExecutionStatus) board.StageRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var latest board.StageRun
	for time.Now().Before(deadline) {
		code, raw := doJSON(http.MethodGet, "/api/tickets/"+ticketID+"/runs", nil)
		if code != http.StatusOK {
			t.Fatalf("list runs: %d %s", code, raw)
		}
		var runs []board.StageRun
		if err := json.Unmarshal(raw, &runs); err != nil {
			t.Fatal(err)
		}
		if len(runs) > 0 {
			latest = runs[0]
			if latest.Status == expected {
				return latest
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("run did not reach %s; latest run=%+v", expected, latest)
	return board.StageRun{}
}

func TestPendingDeployConfirmationCancelledWhenTicketMovesAway(t *testing.T) {
	doJSON, ticketID, marker := newDeployConfirmationFixture(t, true)
	pendingRun := waitForRunStatus(t, doJSON, ticketID, board.StatusWaitingInput)

	code, raw := doJSON(http.MethodPost, "/api/tickets/"+ticketID+"/move", map[string]string{"stage": "done"})
	if code != http.StatusOK {
		t.Fatalf("move ticket away from Deploy: %d %s", code, raw)
	}
	waitForRunStatus(t, doJSON, ticketID, board.StatusCancelled)

	code, raw = doJSON(http.MethodPost, "/api/runs/"+pendingRun.ID+"/confirmation", map[string]bool{"approved": true})
	if code != http.StatusConflict || !bytes.Contains(raw, []byte("no pending confirmation")) {
		t.Fatalf("approval after moving away should return 409 no pending confirmation, got %d: %s", code, raw)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("agent started despite cancelled confirmation; marker stat error=%v", err)
	}
}

func TestRejectedDeployConfirmationDoesNotStartAgent(t *testing.T) {
	doJSON, ticketID, marker := newDeployConfirmationFixture(t, true)
	pendingRun := waitForRunStatus(t, doJSON, ticketID, board.StatusWaitingInput)

	code, raw := doJSON(http.MethodPost, "/api/runs/"+pendingRun.ID+"/confirmation", map[string]bool{"approved": false})
	if code != http.StatusAccepted {
		t.Fatalf("reject deploy confirmation: %d %s", code, raw)
	}
	waitForRunStatus(t, doJSON, ticketID, board.StatusFailed)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("agent started despite rejected confirmation; marker stat error=%v", err)
	}
}

func TestDeployWithoutRequiredConfirmationStartsImmediately(t *testing.T) {
	doJSON, ticketID, marker := newDeployConfirmationFixture(t, false)
	waitForRunStatus(t, doJSON, ticketID, board.StatusReady)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected agent to start when confirmation is disabled: %v", err)
	}
}
