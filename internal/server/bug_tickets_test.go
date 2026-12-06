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
	"sync"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
)

type spyOrchestrator struct {
	mu    sync.Mutex
	moved []board.Ticket
}

func (s *spyOrchestrator) OnStageMoved(_ context.Context, ticket board.Ticket, _ int) error {
	s.mu.Lock()
	s.moved = append(s.moved, ticket)
	s.mu.Unlock()
	return nil
}

func (s *spyOrchestrator) OnRerun(_ context.Context, _ board.Ticket, _ int) error { return nil }
func (s *spyOrchestrator) OnArchive(_ context.Context, _ string) error            { return nil }

func TestTestAgentCreatesBugTicketInImplementWithProjectInheritance(t *testing.T) {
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
	fakePi := filepath.Join(binDir, "fake-pi")
	statusFile := filepath.Join(binDir, "bug-status.txt")
	argsFile := filepath.Join(binDir, "prompt-args.txt")

	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
UNAUTH=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$SOFA_BUG_TICKET_URL" \
  -H "Authorization: Bearer wrong-token" \
  -H "Content-Type: application/json" \
  -d '{"title":"x","description":"y"}')
CREATED=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$SOFA_BUG_TICKET_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title":"Dark theme resets on refresh","description":"localStorage key is ignored on reload","priority":"high","tags":["ui"]}')
printf 'UNAUTH=%s CREATED=%s\n' "$UNAUTH" "$CREATED" > "` + statusFile + `"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":200,"tokens_out":80}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	orch := &spyOrchestrator{}
	srv := server.New(server.Config{
		Store:   store,
		Runner:  runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		DataDir: t.TempDir(),
		// Keep Orchestrator nil during rerun so handleRerunTicket starts fakePi synchronously,
		// or test directly with ExecuteStageRun. Using nil orchestrator for fakePi + checking board state,
		// and also testing with spyOrchestrator via ExecuteStageRun!
	})
	_ = orch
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

	// 1. Create a Project and a parent Ticket linked to it, then move to Test
	code, raw := doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name":        "SoFa App",
		"description": "Main app",
		"repository":  "",
	})
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %s", code, raw)
	}
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &proj)

	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Dark theme feature",
		"priority":   "medium",
		"project_id": proj.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create parent ticket: %d %s", code, raw)
	}
	var parent struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &parent)

	code, _ = doJSON(http.MethodPost, "/api/tickets/"+parent.ID+"/move", map[string]any{"stage": "test"})
	if code != http.StatusOK {
		t.Fatalf("move parent ticket to test: %d", code)
	}

	// 2. Run the Test agent
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+parent.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun test stage: %d %s", code, raw)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		_, runsRaw := doJSON(http.MethodGet, "/api/tickets/"+parent.ID+"/runs", nil)
		if strings.Contains(string(runsRaw), `"status":"ready"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for test run ready: %s", runsRaw)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 3. Verify HTTP status codes seen by fake-pi (401 on wrong token, 201 on valid bridge token)
	statusRaw, err := os.ReadFile(statusFile)
	if err != nil {
		t.Fatalf("read bug status file: %v", err)
	}
	if !strings.Contains(string(statusRaw), "UNAUTH=401 CREATED=201") {
		t.Fatalf("expected UNAUTH=401 CREATED=201, got %q", string(statusRaw))
	}

	// 4. Verify Test stage system prompt instructs the agent about report_bug_ticket
	argsRaw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read prompt args: %v", err)
	}
	if !strings.Contains(string(argsRaw), "report_bug_ticket") {
		t.Fatalf("expected Test stage prompt to mention report_bug_ticket, got:\n%s", string(argsRaw))
	}

	// 5. Verify Board now has the bug ticket in Implement (inheriting Project) while parent stays in Test
	code, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	if code != http.StatusOK {
		t.Fatalf("get board: %d %s", code, boardRaw)
	}
	var b board.Board
	if err := json.Unmarshal(boardRaw, &b); err != nil {
		t.Fatalf("decode board: %v", err)
	}

	var foundBug *board.Ticket
	var foundParentInTest bool
	for _, col := range b.Columns {
		if col.Stage == board.StageImplement {
			for i := range col.Tickets {
				if col.Tickets[i].Title == "Dark theme resets on refresh" {
					foundBug = &col.Tickets[i]
				}
			}
		}
		if col.Stage == board.StageTest {
			for _, tk := range col.Tickets {
				if tk.ID == parent.ID {
					foundParentInTest = true
				}
			}
		}
	}
	if !foundParentInTest {
		t.Fatalf("expected parent ticket to remain in Test stage")
	}
	if foundBug == nil {
		t.Fatalf("expected bug ticket in Implement column, board=%s", string(boardRaw))
	}
	if foundBug.ProjectID == nil || *foundBug.ProjectID != proj.ID || foundBug.ProjectName != "SoFa App" {
		t.Fatalf("expected bug ticket to inherit Project SoFa App, got %+v", foundBug)
	}
	if foundBug.Priority != board.PriorityHigh {
		t.Fatalf("expected high priority, got %q", foundBug.Priority)
	}
	hasBugTag := false
	hasUITag := false
	for _, tg := range foundBug.Tags {
		if tg == "bug" {
			hasBugTag = true
		}
		if tg == "ui" {
			hasUITag = true
		}
	}
	if !hasBugTag || !hasUITag {
		t.Fatalf("expected tags [bug, ui], got %v", foundBug.Tags)
	}
	if !strings.Contains(foundBug.Description, "localStorage key is ignored on reload") ||
		!strings.Contains(foundBug.Description, parent.ID) {
		t.Fatalf("expected bug description to keep details and reference parent ticket, got %q", foundBug.Description)
	}
}
