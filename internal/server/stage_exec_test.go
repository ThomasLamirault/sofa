package server_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
)

type noOpStageOrchestrator struct{}

func (noOpStageOrchestrator) OnStageMoved(context.Context, board.Ticket, int) error { return nil }
func (noOpStageOrchestrator) OnRerun(context.Context, board.Ticket, int) error      { return nil }
func (noOpStageOrchestrator) OnArchive(context.Context, string) error               { return nil }

type queuedHeartbeatTestRunner struct {
	heldTicketID string
	firstStarted chan struct{}
	startedOnce  sync.Once
	releaseFirst <-chan struct{}
}

func (r *queuedHeartbeatTestRunner) Start(_ context.Context, spec runner.RunSpec) (runner.Session, error) {
	held := spec.Env["SOFA_TICKET_ID"] == r.heldTicketID
	if held {
		r.startedOnce.Do(func() { close(r.firstStarted) })
	}
	var releaseFirst <-chan struct{}
	if held {
		releaseFirst = r.releaseFirst
	}
	return &queuedHeartbeatTestSession{
		bridgeURL:    spec.Env["SOFA_BRIDGE_URL"],
		bridgeToken:  spec.Env["SOFA_BRIDGE_TOKEN"],
		releaseFirst: releaseFirst,
		done:         make(chan struct{}),
	}, nil
}

type queuedHeartbeatTestSession struct {
	bridgeURL    string
	bridgeToken  string
	releaseFirst <-chan struct{}
	done         chan struct{}
	waitOnce     sync.Once
	waitErr      error
}

func (s *queuedHeartbeatTestSession) Write(p []byte) (int, error) { return len(p), nil }
func (s *queuedHeartbeatTestSession) Resize(uint16, uint16) error { return nil }
func (s *queuedHeartbeatTestSession) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte)
	close(ch)
	return ch, func() {}
}
func (s *queuedHeartbeatTestSession) History() []byte { return nil }
func (s *queuedHeartbeatTestSession) Stop() error     { return nil }
func (s *queuedHeartbeatTestSession) Wait() error {
	s.waitOnce.Do(func() {
		if s.releaseFirst != nil {
			<-s.releaseFirst
		}
		req, err := http.NewRequest(http.MethodPost, s.bridgeURL, strings.NewReader(`{"status":"ready","tokens_in":5,"tokens_out":5}`))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+s.bridgeToken)
			req.Header.Set("Content-Type", "application/json")
			var resp *http.Response
			resp, err = http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					err = fmt.Errorf("bridge callback returned %s", resp.Status)
				}
			}
		}
		s.waitErr = err
		close(s.done)
	})
	<-s.done
	return s.waitErr
}

func TestExecuteStageRunHeartbeatsWhileQueuedBehindConcurrencyLimit(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseFirstOnce sync.Once
	release := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
	testRunner := &queuedHeartbeatTestRunner{
		firstStarted: firstStarted,
		releaseFirst: releaseFirst,
	}
	srv := server.New(server.Config{
		Store:        store,
		Runner:       testRunner,
		DataDir:      t.TempDir(),
		Orchestrator: noOpStageOrchestrator{},
	})

	// Create two tickets in Design (MaxConcurrency=1 by default)
	tk1, err := store.CreateTicket(ctx, board.CreateTicketInput{Title: "First ticket"})
	if err != nil {
		t.Fatal(err)
	}
	tk1, err = store.MoveTicket(ctx, tk1.ID, board.StageDesign)
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := store.CreateTicket(ctx, board.CreateTicketInput{Title: "Queued ticket"})
	if err != nil {
		t.Fatal(err)
	}
	tk2, err = store.MoveTicket(ctx, tk2.ID, board.StageDesign)
	if err != nil {
		t.Fatal(err)
	}
	testRunner.heldTicketID = tk1.ID

	// Start an HTTP test server for bridge callbacks.
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	// Keep tk1 in the slot until tk2 has emitted an initial and periodic
	// heartbeat. This tests the queue behavior without timing-dependent sleeps
	// in a fake subprocess or fire-and-forget curl callbacks.
	done1 := make(chan error, 1)
	firstJoined := false
	t.Cleanup(func() {
		release()
		if firstJoined {
			return
		}
		select {
		case err := <-done1:
			if err != nil {
				t.Errorf("first ticket failed during cleanup: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("first ticket did not finish during cleanup")
		}
	})
	go func() {
		_, execErr := srv.ExecuteStageRunWithHeartbeat(context.Background(), orchestrator.RunStageInput{
			TicketID:       tk1.ID,
			Stage:          board.StageDesign,
			SessionID:      "sess-1",
			TimeoutSeconds: 60,
		}, func(context.Context, any) {})
		done1 <- execErr
	}()

	// The runner starts only after tk1 acquired the single Design slot.
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first ticket did not start its runner in time")
	}

	var queuedHeartbeats atomic.Int32
	res, err := srv.ExecuteStageRunWithHeartbeat(context.Background(), orchestrator.RunStageInput{
		TicketID:       tk2.ID,
		Stage:          board.StageDesign,
		SessionID:      "sess-2",
		TimeoutSeconds: 60,
	}, func(_ context.Context, details any) {
		if details == "queued" && queuedHeartbeats.Add(1) >= 2 {
			release()
		}
	})
	if err != nil {
		_, lookupErr := store.GetTicket(ctx, tk2.ID)
		t.Fatalf("queued ticket ExecuteStageRun failed for ticket %s (lookup: %v): %v", tk2.ID, lookupErr, err)
	}
	if res.Status != board.StatusReady {
		t.Fatalf("expected queued ticket to finish ready, got %+v", res)
	}
	firstErr := <-done1
	firstJoined = true
	if firstErr != nil {
		t.Fatalf("first ticket failed: %v", firstErr)
	}
	if queuedHeartbeats.Load() < 2 {
		t.Fatalf("expected an initial and periodic heartbeat while queued in scheduler.Acquire, got %d", queuedHeartbeats.Load())
	}
}

func TestExecuteStageRunActivelyInvokesSelectedSkillsOnDesignColumn(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	// Create a real "grill" skill directory on disk.
	grillDir := filepath.Join(t.TempDir(), "grill")
	if err := os.MkdirAll(grillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const grillBody = "Interview the user relentlessly in numbered rounds (Q1, Q2) before finalizing design.md."
	if err := os.WriteFile(
		filepath.Join(grillDir, "SKILL.md"),
		[]byte("---\nname: grill\ndescription: Grill the user on design decisions\n---\n\n"+grillBody+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// Fake pi script that captures all CLI arguments to a file and reports ready.
	binDir := t.TempDir()
	argsFile := filepath.Join(binDir, "pi-args.txt")
	fakePi := filepath.Join(binDir, "fake-pi")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":10,"tokens_out":10}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create an Agent Profile with the grill skill selected and assign it to Design.
	prof, err := store.CreateAgentProfile(ctx, board.AgentProfileInput{
		Name:           "Design-Grill",
		Provider:       "anthropic",
		Model:          "claude-sonnet-4-5",
		SelectedSkills: []string{grillDir},
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	b, err := store.GetDefaultBoard(ctx, board.BoardFilter{})
	if err != nil {
		t.Fatalf("get board: %v", err)
	}
	var designColID string
	for _, col := range b.Columns {
		if col.Stage == board.StageDesign {
			designColID = col.ID
		}
	}
	if _, err := store.UpdateColumn(ctx, designColID, board.UpdateColumnInput{AgentProfileID: &prof.ID}); err != nil {
		t.Fatalf("assign profile to design: %v", err)
	}

	tk, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:       "Design new notification system",
		Description: "Need email and webhook alerts",
	})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	tk, err = store.MoveTicket(ctx, tk.ID, board.StageDesign)
	if err != nil {
		t.Fatalf("move ticket to design: %v", err)
	}

	srv := server.New(server.Config{
		Store:        store,
		Runner:       runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		DataDir:      t.TempDir(),
		Orchestrator: noOpStageOrchestrator{},
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	res, err := srv.ExecuteStageRunWithHeartbeat(ctx, orchestrator.RunStageInput{
		TicketID:       tk.ID,
		Stage:          board.StageDesign,
		SessionID:      "sess-grill",
		TimeoutSeconds: 60,
	}, func(context.Context, any) {})
	if err != nil {
		t.Fatalf("ExecuteStageRun failed: %v", err)
	}
	if res.Status != board.StatusReady {
		t.Fatalf("expected ready, got %+v", res)
	}

	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	argsStr := string(rawArgs)
	for _, want := range []string{
		"--skill\n" + grillDir,
		"## Active Skills (MANDATORY)",
		"### Skill: grill",
		grillBody,
		"ActiveSkills (MANDATORY — apply immediately using their full workflow): grill",
	} {
		if !strings.Contains(argsStr, want) {
			t.Fatalf("expected %q in pi args:\n%s", want, argsStr)
		}
	}
}
