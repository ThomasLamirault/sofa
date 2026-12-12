package server_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestExecuteStageRunHeartbeatsWhileQueuedBehindConcurrencyLimit(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi")
	holdStartedFile := filepath.Join(binDir, "hold-started")
	// First ticket holds the slot for ~4.2s before signalling ready; second ticket waits in queue.
	script := `#!/bin/sh
if [ "$SOFA_TICKET_ID" = "$HOLD_TICKET_ID" ]; then
  : > "$HOLD_STARTED_FILE"
  sleep 4
fi
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":5,"tokens_out":5}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{
		Store:        store,
		Runner:       runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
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

	t.Setenv("HOLD_TICKET_ID", tk1.ID)
	t.Setenv("HOLD_STARTED_FILE", holdStartedFile)

	// Start an HTTP test server for bridge callbacks
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	// Run tk1 in background to occupy the single Design concurrency slot for ~4s.
	done1 := make(chan error, 1)
	firstJoined := false
	t.Cleanup(func() {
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

	// Wait until the first runner has actually launched, proving it owns the slot.
	startDeadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(holdStartedFile); err == nil {
			break
		}
		if time.Now().After(startDeadline) {
			t.Fatal("first ticket did not start its runner in time")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Use a direct heartbeat callback to assert the periodic queued heartbeat. The
	// Temporal test environment batches heartbeats and can flush after activity
	// teardown, obscuring this activity-level behavior with a test-harness race.
	var queuedHeartbeats atomic.Int32
	res, err := srv.ExecuteStageRunWithHeartbeat(context.Background(), orchestrator.RunStageInput{
		TicketID:       tk2.ID,
		Stage:          board.StageDesign,
		SessionID:      "sess-2",
		TimeoutSeconds: 60,
	}, func(_ context.Context, details any) {
		if details == "queued" {
			queuedHeartbeats.Add(1)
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
