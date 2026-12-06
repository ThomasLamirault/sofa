package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
)

func TestStageHandoffsTestMetricsDeterministicDoneReportAndArchiveRead(t *testing.T) {
	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}
	ctx := context.Background()
	store, err := storage.OpenForTest(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("reset store: %v", err)
	}

	binDir := t.TempDir()
	handoffCapture := filepath.Join(binDir, "implement-prompt.txt")
	fakePi := filepath.Join(binDir, "fake-pi")
	script := `#!/bin/sh
case "$SOFA_STAGE" in
  design)
    printf '# Design: OAuth\n- Req 1: PKCE\n- Req 2: Refresh\n' > "$SOFA_ARTIFACTS_DIR/design.md"
    ;;
  implement)
    printf '%s\n' "$@" > "` + handoffCapture + `"
    printf '# Implementation\nAdded OAuth PKCE handler.\n' > "$SOFA_ARTIFACTS_DIR/implementation.md"
    ;;
  test)
    printf '# Test Report\nAll 18 tests passed.\n' > "$SOFA_ARTIFACTS_DIR/test-report.md"
    printf '{"tests_passed":18,"tests_failed":0,"code_coverage_pct":87.5,"functional_passed":2,"functional_total":2}\n' > "$SOFA_ARTIFACTS_DIR/test-metrics.json"
    ;;
esac
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":500,"tokens_out":200}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi})
	srv := server.New(server.Config{
		Store:   store,
		Runner:  drv,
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

	// 1. Create DeployTarget and AgentProfile; assign profile to Design/Implement/Test (leave Done unassigned for Go fallback)
	code, raw := doJSON(http.MethodPost, "/api/deploy-targets", map[string]any{
		"name":        "prod-vm",
		"target_type": "ssh",
		"config":      map[string]any{"host": "10.0.0.8"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create deploy target: %d %s", code, raw)
	}
	var dt struct{ ID string `json:"id"` }
	_ = json.Unmarshal(raw, &dt)

	code, raw = doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":     "Worker-Bot",
		"provider": "anthropic",
		"model":    "claude-sonnet-4-5",
	})
	if code != http.StatusCreated {
		t.Fatalf("create profile: %d %s", code, raw)
	}
	var prof struct{ ID string `json:"id"` }
	_ = json.Unmarshal(raw, &prof)

	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var boardData struct {
		Columns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &boardData)
	for _, col := range boardData.Columns {
		if col.Stage == "design" || col.Stage == "implement" || col.Stage == "test" {
			code, raw = doJSON(http.MethodPatch, "/api/columns/"+col.ID, map[string]any{
				"agent_profile_id": prof.ID,
			})
			if code != http.StatusOK {
				t.Fatalf("assign profile to %s: %d %s", col.Stage, code, raw)
			}
		}
	}

	// 2. Create Ticket with DeployTarget assigned
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":            "OAuth PKCE",
		"description":      "Add PKCE flow",
		"priority":         "high",
		"deploy_target_id": dt.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var ticket struct {
		ID             string  `json:"id"`
		DeployTargetID *string `json:"deploy_target_id"`
	}
	_ = json.Unmarshal(raw, &ticket)
	if ticket.DeployTargetID == nil || *ticket.DeployTargetID != dt.ID {
		t.Fatalf("expected deploy_target_id=%s, got %s", dt.ID, raw)
	}

	runStageAndWait := func(stage string) {
		t.Helper()
		c, r := doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/move", map[string]any{"stage": stage})
		if c != http.StatusOK {
			t.Fatalf("move to %s: %d %s", stage, c, r)
		}
		c, r = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/rerun", nil)
		if c != http.StatusAccepted {
			t.Fatalf("rerun %s: %d %s", stage, c, r)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, runsRaw := doJSON(http.MethodGet, "/api/tickets/"+ticket.ID+"/runs", nil)
			var runs []struct {
				Stage  string `json:"stage"`
				Status string `json:"status"`
			}
			_ = json.Unmarshal(runsRaw, &runs)
			if len(runs) > 0 && runs[0].Stage == stage && runs[0].Status == "ready" {
				// Allow post-wait artifact indexing goroutine a brief moment
				time.Sleep(120 * time.Millisecond)
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s ready; runs=%s", stage, runsRaw)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}

	// 3. Run Design -> Implement -> Test
	runStageAndWait("design")
	runStageAndWait("implement")
	runStageAndWait("test")

	// Verify Implement received Design handoff content
	capturedPrompt, err := os.ReadFile(handoffCapture)
	if err != nil {
		t.Fatalf("read captured implement prompt: %v", err)
	}
	if !strings.Contains(string(capturedPrompt), "Req 1: PKCE") {
		t.Fatalf("expected Implement prompt to include design.md handoff, got:\n%s", capturedPrompt)
	}

	// Verify Test metrics surfaced on GET /api/board
	_, boardRaw = doJSON(http.MethodGet, "/api/board", nil)
	if !strings.Contains(string(boardRaw), `"code_coverage_pct":87.5`) || !strings.Contains(string(boardRaw), `"functional_passed":2`) {
		t.Fatalf("expected test_metrics on GET /api/board, got:\n%s", boardRaw)
	}

	// 4. Move to Done (no AI profile assigned) -> deterministic Go final-report.md generated
	runStageAndWait("done")

	code, artRaw := doJSON(http.MethodGet, "/api/tickets/"+ticket.ID+"/artifacts", nil)
	if code != http.StatusOK {
		t.Fatalf("GET artifacts expected 200, got %d: %s", code, artRaw)
	}
	for _, kind := range []string{"design.md", "implementation.md", "test-report.md", "test-metrics.json", "final-report.md"} {
		if !strings.Contains(string(artRaw), kind) {
			t.Fatalf("expected artifact %q in %s", kind, artRaw)
		}
	}

	// Export Markdown report
	resp, err := http.Get(ts.URL + "/api/tickets/" + ticket.ID + "/report")
	if err != nil {
		t.Fatalf("GET report: %v", err)
	}
	var reportBuf bytes.Buffer
	_, _ = reportBuf.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/markdown") {
		t.Fatalf("expected 200 text/markdown, got %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	reportStr := reportBuf.String()
	for _, want := range []string{"OAuth PKCE", "Req 1: PKCE", "Added OAuth PKCE handler", "87.5%", "2/2"} {
		if !strings.Contains(reportStr, want) {
			t.Fatalf("expected final report to contain %q, got:\n%s", want, reportStr)
		}
	}

	// Archive ticket -> artifacts and report remain readable!
	if c, r := doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/archive", nil); c != http.StatusOK {
		t.Fatalf("archive ticket: %d %s", c, r)
	}
	resp2, err := http.Get(ts.URL + "/api/tickets/" + ticket.ID + "/report")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected archived ticket report to stay readable, got %d", resp2.StatusCode)
	}
}
