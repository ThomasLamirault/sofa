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

// transitionGatesIntroducedAt marks when EvaluateTransitionGate was added to TicketWorkflow.
// Workflows started prior to this timestamp have event histories without EvaluateTransitionGate
// activities, so skipping gate scheduling for them preserves deterministic Temporal replay ([TMPRL1100]).
var transitionGatesIntroducedAt = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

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

type EvaluateTransitionGateInput struct {
	TicketID  string
	FromStage board.Stage
	RunID     string
}

type EvaluateTransitionGateResult struct {
	Action             string      // "human", "advance", "reject", "escalate"
	MovedToStage       board.Stage // non-empty when the gate moved the ticket
	NextTimeoutSeconds int
}

type Activities struct {
	RunStageFn               func(ctx context.Context, in RunStageInput) (RunStageResult, error)
	EvaluateTransitionGateFn func(ctx context.Context, in EvaluateTransitionGateInput) (EvaluateTransitionGateResult, error)
	CleanupWorkspaceFn       func(ctx context.Context, ticketID string) error
	RunFactoryManagerCheckFn func(ctx context.Context, in RunManagerCheckInput) (RunManagerCheckResult, error)
}

func (a *Activities) RunStage(ctx context.Context, in RunStageInput) (RunStageResult, error) {
	if a.RunStageFn == nil {
		return RunStageResult{Status: board.StatusReady}, nil
	}
	return a.RunStageFn(ctx, in)
}

func (a *Activities) EvaluateTransitionGate(ctx context.Context, in EvaluateTransitionGateInput) (EvaluateTransitionGateResult, error) {
	if a.EvaluateTransitionGateFn == nil {
		return EvaluateTransitionGateResult{Action: "human"}, nil
	}
	return a.EvaluateTransitionGateFn(ctx, in)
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
		heartbeatSec = 20
	}

	var acts *Activities
	workflowStart := workflow.Now(ctx)
	legacyPreGateWorkflow := workflowStart.Year() >= 2020 && workflowStart.Before(transitionGatesIntroducedAt)
	runSeq := 0
	shouldRun := currentStage != board.StageDraft
	archived := false

	for !archived {
		var actFuture workflow.Future
		var actCancel workflow.CancelFunc
		var gateFuture workflow.Future
		var gateCancel workflow.CancelFunc

		cancelInFlight := func() {
			if actCancel != nil && actFuture != nil {
				actCancel()
				_ = actFuture.Get(ctx, nil)
				actFuture = nil
				actCancel = nil
			}
			if gateCancel != nil && gateFuture != nil {
				gateCancel()
				_ = gateFuture.Get(ctx, nil)
				gateFuture = nil
				gateCancel = nil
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

		// Wait for the active stage run, its Transition Gate evaluation, OR a manual user signal.
		for !archived && !shouldRun {
			sel := workflow.NewSelector(ctx)

			if actFuture != nil {
				f := actFuture
				sel.AddFuture(f, func(fut workflow.Future) {
					var res RunStageResult
					runErr := fut.Get(ctx, &res)
					actFuture = nil
					actCancel = nil

					// Trigger Transition Gate only when the stage run reached ready (never on failed/cancelled),
					// and only for workflows started after Transition Gates were introduced.
					if !legacyPreGateWorkflow && runErr == nil && res.Status == board.StatusReady && board.IsGateableStage(currentStage) {
						gCtx, gCancel := workflow.WithCancel(ctx)
						gateCancel = gCancel
						gCtx = workflow.WithActivityOptions(gCtx, workflow.ActivityOptions{
							StartToCloseTimeout: 10 * time.Minute,
							HeartbeatTimeout:    time.Duration(heartbeatSec) * time.Second,
							WaitForCancellation: true,
							RetryPolicy: &temporal.RetryPolicy{
								InitialInterval: time.Second,
								MaximumAttempts: 2,
							},
						})
						gateFuture = workflow.ExecuteActivity(gCtx, acts.EvaluateTransitionGate, EvaluateTransitionGateInput{
							TicketID:  in.TicketID,
							FromStage: currentStage,
							RunID:     res.RunID,
						})
					}
				})
			}

			if gateFuture != nil {
				gf := gateFuture
				sel.AddFuture(gf, func(fut workflow.Future) {
					var gateRes EvaluateTransitionGateResult
					err := fut.Get(ctx, &gateRes)
					gateFuture = nil
					gateCancel = nil
					if err == nil && gateRes.MovedToStage != "" && gateRes.MovedToStage != currentStage {
						currentStage = gateRes.MovedToStage
						if gateRes.NextTimeoutSeconds >= 30 {
							timeoutSec = gateRes.NextTimeoutSeconds
						}
						shouldRun = currentStage != board.StageDraft
					}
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
