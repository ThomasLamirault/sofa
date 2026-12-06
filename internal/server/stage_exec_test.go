package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/storage"
)

type noOpStageOrchestrator struct{}

func (noOpStageOrchestrator) OnStageMoved(context.Context, board.Ticket, int) error { return nil }
func (noOpStageOrchestrator) OnRerun(context.Context, board.Ticket, int) error      { return nil }
func (noOpStageOrchestrator) OnArchive(context.Context, string) error               { return nil }

func TestExecuteStageRunHeartbeatsWhileQueuedBehindConcurrencyLimit(t *testing.T) {
	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("reset store: %v", err)
	}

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

	srv := New(Config{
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
		_, execErr := srv.executeStageRun(context.Background(), orchestrator.RunStageInput{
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
	res, err := srv.executeStageRun(context.Background(), orchestrator.RunStageInput{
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
