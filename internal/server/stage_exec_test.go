package server_test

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
	"github.com/ThomasLamirault/SoFa/internal/server"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
)

func TestExecuteStageRunHeartbeatsWhileQueuedBehindConcurrencyLimit(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi")
	holdStartedFile := filepath.Join(binDir, "hold-started")
	// First ticket holds the slot for ~3s before signalling ready; second ticket waits in queue.
	script := `#!/bin/sh
if [ "$SOFA_TICKET_ID" = "$HOLD_TICKET_ID" ]; then
  : > "$HOLD_STARTED_FILE"
  sleep 3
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
		Store:   store,
		Runner:  runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		DataDir: t.TempDir(),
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

	// Run tk1 in background to occupy the single Design concurrency slot for ~3s
	done1 := make(chan error, 1)
	go func() {
		var s1 testsuite.WorkflowTestSuite
		env1 := s1.NewTestActivityEnvironment()
		env1.RegisterActivity(srv.ExecuteStageRun)
		_, execErr := env1.ExecuteActivity(srv.ExecuteStageRun, orchestrator.RunStageInput{
			TicketID:       tk1.ID,
			Stage:          board.StageDesign,
			SessionID:      "sess-1",
			TimeoutSeconds: 60,
		})
		done1 <- execErr
	}()

	// Wait until the first agent process has started. At this point tk1 has
	// necessarily acquired the Design slot, so tk2 will exercise the queue path.
	startDeadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(holdStartedFile); err == nil {
			break
		}
		if time.Now().After(startDeadline) {
			t.Fatal("timed out waiting for first fake-pi process to acquire the slot")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Run tk2 inside a Temporal TestActivityEnvironment and verify it heartbeats WHILE queued!
	var s2 testsuite.WorkflowTestSuite
	env2 := s2.NewTestActivityEnvironment()
	var queuedHeartbeats atomic.Int32
	env2.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
		var phase string
		if details != nil && details.Get(&phase) == nil && phase == "queued" {
			queuedHeartbeats.Add(1)
		}
	})
	env2.RegisterActivity(srv.ExecuteStageRun)

	val, err := env2.ExecuteActivity(srv.ExecuteStageRun, orchestrator.RunStageInput{
		TicketID:       tk2.ID,
		Stage:          board.StageDesign,
		SessionID:      "sess-2",
		TimeoutSeconds: 60,
	})
	if err != nil {
		t.Fatalf("queued ticket ExecuteStageRun failed: %v", err)
	}
	var res orchestrator.RunStageResult
	if err := val.Get(&res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Status != board.StatusReady {
		t.Fatalf("expected queued ticket to finish ready, got %+v", res)
	}
	if err := <-done1; err != nil {
		t.Fatalf("first ticket failed: %v", err)
	}
	if queuedHeartbeats.Load() < 1 {
		t.Fatalf("expected at least 1 Temporal heartbeat while queued in scheduler.Acquire, got %d", queuedHeartbeats.Load())
	}
}
