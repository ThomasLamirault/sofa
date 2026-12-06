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
	"github.com/ThomasLamirault/SoFa/internal/gate"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
)

type scriptedGateEvaluator struct {
	mu      sync.Mutex
	results []gate.EvaluationResult
	calls   int
}

func (s *scriptedGateEvaluator) Evaluate(_ context.Context, _ gate.EvaluationRequest) gate.EvaluationResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls >= len(s.results) {
		return gate.EvaluationResult{Verdict: board.VerdictEscalate, Confidence: 0, Reason: "no scripted result"}
	}
	r := s.results[s.calls]
	s.calls++
	return r
}

func TestProjectTransitionGatesAdvanceRejectAntiLoopCapAndRejectionHandoff(t *testing.T) {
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
	promptDump := filepath.Join(binDir, "prompt.txt")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + promptDump + `"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":10,"tokens_out":5}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	eval := &scriptedGateEvaluator{
		results: []gate.EvaluationResult{
			// 1. Design -> Implement: high-confidence advance
			{Verdict: board.VerdictAdvance, Confidence: 0.93, Reason: "Design complete"},
			// 2. Implement -> Draft: reject #1
			{Verdict: board.VerdictReject, Confidence: 0.88, Reason: "Missing error handling"},
			// 3. Test -> Implement: reject #2 (after manual move to Test? Wait: manual move resets counter!
			//    So let's test consecutive rejects without manual moves via MoveTicketByGate / EvaluateTransitionGate!)
			{Verdict: board.VerdictReject, Confidence: 0.85, Reason: "Still broken #2"},
			{Verdict: board.VerdictReject, Confidence: 0.85, Reason: "Still broken #3"},
			// 5. 4th consecutive reject -> must escalate due to anti-loop cap (3)!
			{Verdict: board.VerdictReject, Confidence: 0.90, Reason: "Still broken #4"},
		},
	}

	srv := server.New(server.Config{
		Store:         store,
		Runner:        runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		GateEvaluator: eval,
		DataDir:       t.TempDir(),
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

	// 1. Create Project with Laya Transition Gates on Design & Implement (fallback = Draft / Design)
	code, raw := doJSON(http.MethodPost, "/api/projects", map[string]any{
		"name": "Gated App",
		"transition_gates": map[string]any{
			"design": map[string]any{
				"mode":                 "laya",
				"fallback_stage":       "draft",
				"confidence_threshold": 0.75,
				"criteria":             "Spec must include acceptance criteria",
			},
			"implement": map[string]any{
				"mode":                 "laya",
				"fallback_stage":       "implement",
				"confidence_threshold": 0.75,
			},
		},
	})
	if code != http.StatusCreated {
		t.Fatalf("create project with transition_gates: %d %s", code, raw)
	}
	var proj board.Project
	_ = json.Unmarshal(raw, &proj)
	if proj.TransitionGates[board.StageDesign].Mode != board.GateModeLaya {
		t.Fatalf("expected laya gate on design, got %+v", proj.TransitionGates)
	}

	// 2. Create Ticket linked to Project, move to Design, and evaluate gate -> advances to Implement
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Build gate engine",
		"priority":   "high",
		"project_id": proj.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var tk board.Ticket
	_ = json.Unmarshal(raw, &tk)

	code, _ = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/move", map[string]any{"stage": "design"})
	if code != http.StatusOK {
		t.Fatalf("move to design: %d", code)
	}

	res1, err := srv.EvaluateTransitionGate(ctx, orchestrator.EvaluateTransitionGateInput{
		TicketID:  tk.ID,
		FromStage: board.StageDesign,
	})
	if err != nil {
		t.Fatalf("evaluate design gate: %v", err)
	}
	if res1.Action != "advance" || res1.MovedToStage != board.StageImplement {
		t.Fatalf("expected advance -> implement, got %+v", res1)
	}

	// 3. Reject #1 in Implement (fallback -> Implement)
	res2, err := srv.EvaluateTransitionGate(ctx, orchestrator.EvaluateTransitionGateInput{
		TicketID:  tk.ID,
		FromStage: board.StageImplement,
	})
	if err != nil || res2.Action != "reject" || res2.MovedToStage != board.StageImplement {
		t.Fatalf("expected reject #1 -> implement, got %+v (err=%v)", res2, err)
	}

	// Run Implement stage via rerun and verify rejection feedback is injected in the agent's prompt!
	// Note: temporarily swap gate evaluator to avoid consuming scripted results on async non-temporal hook?
	// Even better: check prompt right after startTicketRun finishes.
	code, _ = doJSON(http.MethodPost, "/api/tickets/"+tk.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("rerun implement: %d", code)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if b, err := os.ReadFile(promptDump); err == nil && strings.Contains(string(b), "Missing error handling") {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(promptDump)
			t.Fatalf("expected rejection feedback in agent prompt, got:\n%s", string(b))
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Wait briefly for non-temporal async gate eval from rerun (#2) or drive remaining rejects to hit cap=3
	deadline = time.Now().Add(3 * time.Second)
	for {
		cur, _ := store.GetTicket(ctx, tk.ID)
		if cur.AutoRejectCount >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected async gate evaluation to record reject #2, got count=%d", cur.AutoRejectCount)
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Trigger reject #3 (still allowed, count -> 3)
	res3, err := srv.EvaluateTransitionGate(ctx, orchestrator.EvaluateTransitionGateInput{
		TicketID:  tk.ID,
		FromStage: board.StageImplement,
	})
	if err != nil || res3.Action != "reject" {
		t.Fatalf("expected reject #3, got %+v (err=%v)", res3, err)
	}

	// Trigger reject #4 -> MUST escalate due to anti-loop cap (3)!
	res4, err := srv.EvaluateTransitionGate(ctx, orchestrator.EvaluateTransitionGateInput{
		TicketID:  tk.ID,
		FromStage: board.StageImplement,
	})
	if err != nil || res4.Action != "escalate" || res4.MovedToStage != "" {
		t.Fatalf("expected 4th consecutive reject to escalate, got %+v (err=%v)", res4, err)
	}

	finalTicket, err := store.GetTicket(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !finalTicket.GateNeedsReview {
		t.Fatalf("expected ticket.GateNeedsReview=true after escalation, got %+v", finalTicket)
	}

	// 4. Verify GET /api/tickets/{id}/decisions returns full audit trail
	code, decRaw := doJSON(http.MethodGet, "/api/tickets/"+tk.ID+"/decisions", nil)
	if code != http.StatusOK {
		t.Fatalf("GET decisions: %d %s", code, decRaw)
	}
	var decisions []board.GateDecision
	if err := json.Unmarshal(decRaw, &decisions); err != nil {
		t.Fatalf("decode decisions: %v", err)
	}
	if len(decisions) < 5 {
		t.Fatalf("expected at least 5 recorded gate decisions, got %d: %+v", len(decisions), decisions)
	}
	if decisions[0].Verdict != board.VerdictEscalate || !strings.Contains(decisions[0].Reason, "maximum consecutive automatic rejections") {
		t.Fatalf("expected latest decision to be anti-loop escalation, got %+v", decisions[0])
	}
}

type cancellingGateEvaluator struct {
	started chan struct{}
}

func (c *cancellingGateEvaluator) Evaluate(ctx context.Context, _ gate.EvaluationRequest) gate.EvaluationResult {
	close(c.started)
	<-ctx.Done()
	return gate.EvaluationResult{
		Verdict:    board.VerdictEscalate,
		Confidence: 0,
		Reason:     "decision engine \"laya\" error: context canceled — escalated for human review",
	}
}

func TestEvaluateTransitionGateCancelledContextDoesNotRecordBogusEscalation(t *testing.T) {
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

	eval := &cancellingGateEvaluator{started: make(chan struct{})}
	srv := server.New(server.Config{
		Store:         store,
		GateEvaluator: eval,
		DataDir:       t.TempDir(),
	})

	proj, err := store.CreateProject(ctx, board.ProjectInput{
		Name: "Cancel Test",
		TransitionGates: map[board.Stage]board.TransitionGate{
			board.StageImplement: {
				Mode:                board.GateModeLaya,
				FallbackStage:       board.StageDraft,
				ConfidenceThreshold: 0.75,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:     "Manual move during gate",
		ProjectID: &proj.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	tk, err = store.MoveTicket(ctx, tk.ID, board.StageImplement)
	if err != nil {
		t.Fatal(err)
	}

	evalCtx, cancel := context.WithCancel(ctx)
	go func() {
		<-eval.started
		cancel()
	}()

	_, err = srv.EvaluateTransitionGate(evalCtx, orchestrator.EvaluateTransitionGateInput{
		TicketID:  tk.ID,
		FromStage: board.StageImplement,
	})
	if err == nil {
		t.Fatalf("expected context cancellation error from EvaluateTransitionGate")
	}

	got, err := store.GetTicket(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GateNeedsReview {
		t.Fatalf("cancelled gate must not set GateNeedsReview=true")
	}
	decisions, err := store.ListGateDecisions(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 0 {
		t.Fatalf("cancelled gate must not persist bogus escalation decision, got %+v", decisions)
	}
}
