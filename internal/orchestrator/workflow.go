package orchestrator

import (
	"context"
	"fmt"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	TaskQueue           = "sofa-tickets"
	SignalStageMoved    = "stage-moved"
	SignalRerunStage    = "rerun-stage"
	SignalArchiveTicket = "archive-ticket"
)

type TicketWorkflowInput struct {
	TicketID         string
	InitialStage     board.Stage
	TimeoutSeconds   int
	HeartbeatSeconds int
}

type StageMovedSignal struct {
	Stage          board.Stage
	TimeoutSeconds int
}

type RerunStageSignal struct {
	TimeoutSeconds int
}

type ArchiveTicketSignal struct{}

type RunStageInput struct {
	TicketID       string
	Stage          board.Stage
	SessionID      string
	TimeoutSeconds int
}

type RunStageResult struct {
	Status board.ExecutionStatus
	RunID  string
}

type Activities struct {
	RunStageFn         func(ctx context.Context, in RunStageInput) (RunStageResult, error)
	CleanupWorkspaceFn func(ctx context.Context, ticketID string) error
}

func (a *Activities) RunStage(ctx context.Context, in RunStageInput) (RunStageResult, error) {
	if a.RunStageFn == nil {
		return RunStageResult{Status: board.StatusReady}, nil
	}
	return a.RunStageFn(ctx, in)
}

func (a *Activities) CleanupWorkspace(ctx context.Context, ticketID string) error {
	if a.CleanupWorkspaceFn == nil {
		return nil
	}
	return a.CleanupWorkspaceFn(ctx, ticketID)
}

func WorkflowIDForTicket(ticketID string) string {
	return "ticket-" + ticketID
}

func TicketWorkflow(ctx workflow.Context, in TicketWorkflowInput) error {
	moveCh := workflow.GetSignalChannel(ctx, SignalStageMoved)
	rerunCh := workflow.GetSignalChannel(ctx, SignalRerunStage)
	archiveCh := workflow.GetSignalChannel(ctx, SignalArchiveTicket)

	currentStage := in.InitialStage
	timeoutSec := in.TimeoutSeconds
	if timeoutSec < 30 {
		timeoutSec = 1800
	}
	heartbeatSec := in.HeartbeatSeconds
	if heartbeatSec < 1 {
		heartbeatSec = 10
	}

	var acts *Activities
	runSeq := 0
	shouldRun := currentStage != board.StageDraft
	archived := false

	for !archived {
		var actFuture workflow.Future
		var actCancel workflow.CancelFunc

		cancelInFlight := func() {
			if actCancel != nil && actFuture != nil {
				actCancel()
				_ = actFuture.Get(ctx, nil)
				actFuture = nil
				actCancel = nil
			}
		}

		if shouldRun && currentStage != board.StageDraft {
			runSeq++
			shouldRun = false
			sessionID := fmt.Sprintf("%s-%s-%d", in.TicketID, currentStage, runSeq)

			actCtx, cancel := workflow.WithCancel(ctx)
			actCancel = cancel
			// StartToCloseTimeout is set generously (24h) because active execution
			// timeout is tracked inside RunStage so it pauses while waiting_input (ADR-0003);
			// HeartbeatTimeout enforces liveness continuously.
			actOpts := workflow.ActivityOptions{
				StartToCloseTimeout: 24 * time.Hour,
				HeartbeatTimeout:    time.Duration(heartbeatSec) * time.Second,
				WaitForCancellation: true,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    2 * time.Second,
					BackoffCoefficient: 2.0,
					MaximumInterval:    30 * time.Second,
					MaximumAttempts:    3,
				},
			}
			actCtx = workflow.WithActivityOptions(actCtx, actOpts)
			actFuture = workflow.ExecuteActivity(actCtx, acts.RunStage, RunStageInput{
				TicketID:       in.TicketID,
				Stage:          currentStage,
				SessionID:      sessionID,
				TimeoutSeconds: timeoutSec,
			})
		}

		// Wait for either the active stage run to finish OR a manual user signal.
		for !archived && !shouldRun {
			sel := workflow.NewSelector(ctx)

			if actFuture != nil {
				f := actFuture
				sel.AddFuture(f, func(fut workflow.Future) {
					var res RunStageResult
					_ = fut.Get(ctx, &res)
					actFuture = nil
					actCancel = nil
				})
			}

			sel.AddReceive(moveCh, func(c workflow.ReceiveChannel, _ bool) {
				var sig StageMovedSignal
				c.Receive(ctx, &sig)
				cancelInFlight()
				currentStage = sig.Stage
				if sig.TimeoutSeconds >= 30 {
					timeoutSec = sig.TimeoutSeconds
				}
				shouldRun = currentStage != board.StageDraft
			})

			sel.AddReceive(rerunCh, func(c workflow.ReceiveChannel, _ bool) {
				var sig RerunStageSignal
				c.Receive(ctx, &sig)
				cancelInFlight()
				if sig.TimeoutSeconds >= 30 {
					timeoutSec = sig.TimeoutSeconds
				}
				shouldRun = currentStage != board.StageDraft
			})

			sel.AddReceive(archiveCh, func(c workflow.ReceiveChannel, _ bool) {
				var sig ArchiveTicketSignal
				c.Receive(ctx, &sig)
				cancelInFlight()
				archived = true
			})

			sel.Select(ctx)
		}
	}

	cleanupCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second,
			MaximumAttempts: 3,
		},
	})
	return workflow.ExecuteActivity(cleanupCtx, acts.CleanupWorkspace, in.TicketID).Get(ctx, nil)
}
