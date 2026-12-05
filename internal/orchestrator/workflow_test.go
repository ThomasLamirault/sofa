package orchestrator_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

func TestTicketWorkflowManualTransitionsReopenFromDoneAndArchive(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	var executed []orchestrator.RunStageInput
	cleanedTickets := []string{}

	acts := &orchestrator.Activities{
		RunStageFn: func(_ context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			mu.Lock()
			executed = append(executed, in)
			mu.Unlock()
			return orchestrator.RunStageResult{Status: board.StatusReady}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, ticketID string) error {
			mu.Lock()
			cleanedTickets = append(cleanedTickets, ticketID)
			mu.Unlock()
			return nil
		},
	}

	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	// Schedule manual user signals:
	// 1. Starts in Design -> waits (never auto-moves!)
	// 2. Move to Done -> runs Done and stays alive
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageDone,
			TimeoutSeconds: 1800,
		})
	}, 2*time.Second)

	// 3. Reopen from Done back into Implement
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageImplement,
			TimeoutSeconds: 1800,
		})
	}, 4*time.Second)

	// 4. Rerun inside Implement -> fresh SessionID
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalRerunStage, orchestrator.RerunStageSignal{
			TimeoutSeconds: 1800,
		})
	}, 6*time.Second)

	// 5. Archive from Implement -> cleans workspace and terminates workflow
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 8*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:       "ticket-42",
		InitialStage:   board.StageDesign,
		TimeoutSeconds: 1800,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("expected workflow to complete after archive signal")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	wantStages := []board.Stage{
		board.StageDesign,
		board.StageDone,
		board.StageImplement,
		board.StageImplement,
	}
	if len(executed) != len(wantStages) {
		t.Fatalf("expected %d stage runs, got %d: %+v", len(wantStages), len(executed), executed)
	}
	for i, want := range wantStages {
		if executed[i].Stage != want {
			t.Fatalf("run %d stage mismatch: got %q, want %q", i, executed[i].Stage, want)
		}
	}
	// Rerun in Implement must allocate a fresh SessionID
	if executed[2].SessionID == executed[3].SessionID {
		t.Fatalf("expected rerun to use a fresh SessionID, both were %q", executed[2].SessionID)
	}
	// CleanupWorkspace must have been called on archive
	if len(cleanedTickets) != 1 || cleanedTickets[0] != "ticket-42" {
		t.Fatalf("expected workspace cleanup for ticket-42, got %v", cleanedTickets)
	}
}

func TestTicketWorkflowRetriesTransientFailureWithSameSessionIDAndCancelsOnMove(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	var designSessions []string
	var cancelledImplement bool
	var ranTest bool

	acts := &orchestrator.Activities{
		RunStageFn: func(ctx context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			switch in.Stage {
			case board.StageDesign:
				mu.Lock()
				designSessions = append(designSessions, in.SessionID)
				attempt := len(designSessions)
				mu.Unlock()
				if attempt == 1 {
					return orchestrator.RunStageResult{}, errors.New("transient process crash")
				}
				return orchestrator.RunStageResult{Status: board.StatusReady}, nil

			case board.StageImplement:
				// Simulate long-running activity heartbeating until cancelled by Temporal
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						mu.Lock()
						cancelledImplement = true
						mu.Unlock()
						return orchestrator.RunStageResult{Status: board.StatusCancelled}, ctx.Err()
					case <-ticker.C:
						activity.RecordHeartbeat(ctx, "working")
					}
				}

			case board.StageTest:
				mu.Lock()
				ranTest = true
				mu.Unlock()
				return orchestrator.RunStageResult{Status: board.StatusReady}, nil
			}
			return orchestrator.RunStageResult{Status: board.StatusReady}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, _ string) error {
			return nil
		},
	}

	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	// Move into Implement after Design retries and succeeds
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageImplement,
			TimeoutSeconds: 1800,
		})
	}, 5*time.Second)

	// Drag out of Implement mid-run into Test -> cancels Implement activity cleanly
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageTest,
			TimeoutSeconds: 1800,
		})
	}, 7*time.Second)

	// Archive to complete workflow
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 10*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:         "ticket-99",
		InitialStage:     board.StageDesign,
		TimeoutSeconds:   1800,
		HeartbeatSeconds: 1,
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(designSessions) != 2 {
		t.Fatalf("expected 2 attempts for Design retry, got %d", len(designSessions))
	}
	if designSessions[0] == "" || designSessions[0] != designSessions[1] {
		t.Fatalf("expected retry to reuse same SessionID, got %v", designSessions)
	}
	if !cancelledImplement {
		t.Fatalf("expected in-flight Implement activity to be cancelled on manual move")
	}
	if !ranTest {
		t.Fatalf("expected Test stage to execute after cancelling Implement")
	}
}

func TestTicketWorkflowInitialDraftWithImmediateMoveRunsOnce(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	runs := 0
	acts := &orchestrator.Activities{
		RunStageFn: func(_ context.Context, _ orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			mu.Lock()
			runs++
			mu.Unlock()
			return orchestrator.RunStageResult{Status: board.StatusReady}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, _ string) error { return nil },
	}
	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	// Simulate SignalWithStartWorkflow: InitialStage=Draft + immediate StageMovedSignal(Design)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageDesign,
			TimeoutSeconds: 1800,
		})
	}, 0)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 2*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:       "ticket-single",
		InitialStage:   board.StageDraft,
		TimeoutSeconds: 1800,
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if runs != 1 {
		t.Fatalf("expected exactly 1 stage run on SignalWithStart, got %d", runs)
	}
}

func TestTicketWorkflowAutomatedTransitionGateAdvanceRejectAndEscalate(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	var executed []board.Stage

	acts := &orchestrator.Activities{
		RunStageFn: func(_ context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			mu.Lock()
			executed = append(executed, in.Stage)
			mu.Unlock()
			return orchestrator.RunStageResult{Status: board.StatusReady, RunID: "run-" + string(in.Stage)}, nil
		},
		EvaluateTransitionGateFn: func(_ context.Context, in orchestrator.EvaluateTransitionGateInput) (orchestrator.EvaluateTransitionGateResult, error) {
			switch in.FromStage {
			case board.StageDesign:
				// Auto-advance Design -> Implement
				return orchestrator.EvaluateTransitionGateResult{
					Action:             "advance",
					MovedToStage:       board.StageImplement,
					NextTimeoutSeconds: 1800,
				}, nil
			case board.StageImplement:
				// Auto-reject Implement -> Draft (must stop running in Draft!)
				return orchestrator.EvaluateTransitionGateResult{
					Action:       "reject",
					MovedToStage: board.StageDraft,
				}, nil
			case board.StageTest:
				// Escalate -> stay in Test waiting for human
				return orchestrator.EvaluateTransitionGateResult{
					Action: "escalate",
				}, nil
			}
			return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, _ string) error { return nil },
	}

	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	// After Design->Implement->Draft stops in Draft, human manually moves to Test (which escalates and stays in Test)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageTest,
			TimeoutSeconds: 1800,
		})
	}, 2*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 4*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:       "ticket-gated",
		InitialStage:   board.StageDesign,
		TimeoutSeconds: 1800,
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []board.Stage{board.StageDesign, board.StageImplement, board.StageTest}
	if len(executed) != len(want) {
		t.Fatalf("expected stages %v, got %v", want, executed)
	}
	for i := range want {
		if executed[i] != want[i] {
			t.Fatalf("stage %d mismatch: got %q, want %q", i, executed[i], want[i])
		}
	}
}

func TestTicketWorkflowLegacyPreGateWorkflowSkipsTransitionGate(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	// Simulate an existing workflow started on 2026-11-28 (before Transition Gates existed).
	env.SetStartTime(time.Date(2026, 11, 28, 18, 36, 56, 0, time.UTC))

	var mu sync.Mutex
	var gateCalls int
	var executed []board.Stage

	acts := &orchestrator.Activities{
		RunStageFn: func(_ context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			mu.Lock()
			executed = append(executed, in.Stage)
			mu.Unlock()
			return orchestrator.RunStageResult{Status: board.StatusReady, RunID: "run-" + string(in.Stage)}, nil
		},
		EvaluateTransitionGateFn: func(_ context.Context, _ orchestrator.EvaluateTransitionGateInput) (orchestrator.EvaluateTransitionGateResult, error) {
			mu.Lock()
			gateCalls++
			mu.Unlock()
			return orchestrator.EvaluateTransitionGateResult{
				Action:       "advance",
				MovedToStage: board.StageImplement,
			}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, _ string) error { return nil },
	}

	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 2*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:       "ticket-legacy",
		InitialStage:   board.StageDesign,
		TimeoutSeconds: 1800,
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gateCalls != 0 {
		t.Fatalf("expected legacy pre-gate workflow to skip EvaluateTransitionGate, got %d calls", gateCalls)
	}
	if len(executed) != 1 || executed[0] != board.StageDesign {
		t.Fatalf("expected only Design to execute, got %v", executed)
	}
}

func TestTicketWorkflowCancelsInFlightTransitionGateOnManualMove(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2026, 12, 5, 19, 5, 34, 0, time.UTC))

	var mu sync.Mutex
	var gateCancelled bool
	var ranTest bool

	acts := &orchestrator.Activities{
		RunStageFn: func(_ context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
			if in.Stage == board.StageTest {
				mu.Lock()
				ranTest = true
				mu.Unlock()
			}
			return orchestrator.RunStageResult{Status: board.StatusReady, RunID: "run-" + string(in.Stage)}, nil
		},
		EvaluateTransitionGateFn: func(ctx context.Context, in orchestrator.EvaluateTransitionGateInput) (orchestrator.EvaluateTransitionGateResult, error) {
			if in.FromStage == board.StageImplement {
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						mu.Lock()
						gateCancelled = true
						mu.Unlock()
						return orchestrator.EvaluateTransitionGateResult{Action: "human"}, ctx.Err()
					case <-ticker.C:
						activity.RecordHeartbeat(ctx, "evaluating")
					}
				}
			}
			return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
		},
		CleanupWorkspaceFn: func(_ context.Context, _ string) error { return nil },
	}

	env.RegisterWorkflow(orchestrator.TicketWorkflow)
	env.RegisterActivity(acts)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalStageMoved, orchestrator.StageMovedSignal{
			Stage:          board.StageTest,
			TimeoutSeconds: 1800,
		})
	}, 2*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalArchiveTicket, orchestrator.ArchiveTicketSignal{})
	}, 5*time.Second)

	env.ExecuteWorkflow(orchestrator.TicketWorkflow, orchestrator.TicketWorkflowInput{
		TicketID:         "ticket-cancel-gate",
		InitialStage:     board.StageImplement,
		TimeoutSeconds:   1800,
		HeartbeatSeconds: 1,
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !gateCancelled {
		t.Fatalf("expected in-flight EvaluateTransitionGate to be cancelled promptly on manual move")
	}
	if !ranTest {
		t.Fatalf("expected Test stage to run after cancelling in-flight gate")
	}
}
