package orchestrator_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"go.temporal.io/sdk/testsuite"
)

func TestFactoryManagerWorkflowDebouncesDoneSignalsAndRunsPeriodic(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	var calls []orchestrator.RunManagerCheckInput

	acts := &orchestrator.Activities{
		RunFactoryManagerCheckFn: func(_ context.Context, in orchestrator.RunManagerCheckInput) (orchestrator.RunManagerCheckResult, error) {
			mu.Lock()
			calls = append(calls, in)
			mu.Unlock()
			return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusReady, RunID: "run-1"}, nil
		},
	}
	env.RegisterWorkflow(orchestrator.FactoryManagerWorkflow)
	env.RegisterActivity(acts)

	// Two tickets enter Done 2 seconds apart -> should debounce into a single Done check.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalManagerTicketDone, orchestrator.ManagerTicketDoneSignal{TicketID: "t-1"})
	}, 2*time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalManagerTicketDone, orchestrator.ManagerTicketDoneSignal{TicketID: "t-2"})
	}, 4*time.Second)

	// Cancel workflow after periodic tick has also fired (interval = 30s).
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 65*time.Second)

	env.ExecuteWorkflow(orchestrator.FactoryManagerWorkflow, orchestrator.FactoryManagerWorkflowInput{
		Enabled:             true,
		IntervalSeconds:     30,
		CheckOnDone:         true,
		DoneDebounceSeconds: 5,
		HeartbeatSeconds:    10,
	})

	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 2 {
		t.Fatalf("expected at least 2 manager checks (1 debounced done + 1 periodic), got %d: %+v", len(calls), calls)
	}
	if calls[0].Trigger != board.ManagerTriggerDone {
		t.Fatalf("expected first check to be done, got %q", calls[0].Trigger)
	}
	if len(calls[0].TicketIDs) != 2 || calls[0].TicketIDs[0] != "t-1" || calls[0].TicketIDs[1] != "t-2" {
		t.Fatalf("expected debounced ticket IDs [t-1 t-2], got %+v", calls[0].TicketIDs)
	}
	foundPeriodic := false
	for _, c := range calls[1:] {
		if c.Trigger == board.ManagerTriggerPeriodic {
			foundPeriodic = true
		}
	}
	if !foundPeriodic {
		t.Fatalf("expected a periodic check after done check, got %+v", calls)
	}
}

func TestFactoryManagerWorkflowDefersWhenInteractiveChatActiveAndRetries(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	var mu sync.Mutex
	attempt := 0
	acts := &orchestrator.Activities{
		RunFactoryManagerCheckFn: func(_ context.Context, in orchestrator.RunManagerCheckInput) (orchestrator.RunManagerCheckResult, error) {
			mu.Lock()
			attempt++
			cur := attempt
			mu.Unlock()
			if cur == 1 {
				return orchestrator.RunManagerCheckResult{
					Status:                       board.ManagerStatusWaitingInput,
					DeferredDueToInteractiveChat: true,
				}, nil
			}
			return orchestrator.RunManagerCheckResult{
				Status: board.ManagerStatusReady,
				RunID:  "run-2",
			}, nil
		},
	}
	env.RegisterWorkflow(orchestrator.FactoryManagerWorkflow)
	env.RegisterActivity(acts)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(orchestrator.SignalManagerRunNow, orchestrator.ManagerRunNowSignal{})
	}, 1*time.Second)
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 20*time.Second)

	env.ExecuteWorkflow(orchestrator.FactoryManagerWorkflow, orchestrator.FactoryManagerWorkflowInput{
		Enabled:           false,
		IntervalSeconds:   0,
		CheckOnDone:       true,
		DeferRetrySeconds: 5,
		HeartbeatSeconds:  10,
	})

	mu.Lock()
	defer mu.Unlock()
	if attempt < 2 {
		t.Fatalf("expected deferred check to retry after backoff, got %d attempt(s)", attempt)
	}
}
