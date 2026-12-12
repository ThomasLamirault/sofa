package orchestrator

import (
	"context"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	FactoryManagerWorkflowID   = "factory-manager"
	SignalManagerConfigUpdated = "manager-config-updated"
	SignalManagerTicketDone    = "manager-ticket-done"
	SignalManagerRunNow        = "manager-run-now"
)

type FactoryManagerWorkflowInput struct {
	Enabled             bool
	IntervalSeconds     int
	CheckOnDone         bool
	DoneDebounceSeconds int
	DeferRetrySeconds   int
	HeartbeatSeconds    int
}

type ManagerConfigSignal struct {
	Enabled         bool
	IntervalSeconds int
	CheckOnDone     bool
}

type ManagerTicketDoneSignal struct {
	TicketID string
}

type ManagerRunNowSignal struct{}

type RunManagerCheckInput struct {
	Trigger   board.ManagerTrigger
	TicketIDs []string
}

type RunManagerCheckResult struct {
	Status                       board.ManagerRunStatus
	RunID                        string
	DeferredDueToInteractiveChat bool
}

type RunningWorkflowInfo struct {
	WorkflowID string
	RunID      string
	TicketID   string
	StartTime  time.Time
}

func (a *Activities) RunFactoryManagerCheck(ctx context.Context, in RunManagerCheckInput) (RunManagerCheckResult, error) {
	if a.RunFactoryManagerCheckFn == nil {
		return RunManagerCheckResult{Status: board.ManagerStatusReady}, nil
	}
	return a.RunFactoryManagerCheckFn(ctx, in)
}

func FactoryManagerWorkflow(ctx workflow.Context, in FactoryManagerWorkflowInput) error {
	configCh := workflow.GetSignalChannel(ctx, SignalManagerConfigUpdated)
	doneCh := workflow.GetSignalChannel(ctx, SignalManagerTicketDone)
	runNowCh := workflow.GetSignalChannel(ctx, SignalManagerRunNow)

	enabled := in.Enabled
	intervalSec := in.IntervalSeconds
	checkOnDone := in.CheckOnDone
	debounceSec := in.DoneDebounceSeconds
	if debounceSec <= 0 {
		debounceSec = 10
	}
	deferRetrySec := in.DeferRetrySeconds
	if deferRetrySec <= 0 {
		deferRetrySec = 15
	}
	heartbeatSec := in.HeartbeatSeconds
	if heartbeatSec < 1 {
		heartbeatSec = 20
	}

	var acts *Activities
	var actFuture workflow.Future
	var periodicTimer workflow.Future
	var periodicCancel workflow.CancelFunc
	var doneTimer workflow.Future
	var doneCancel workflow.CancelFunc
	var deferTimer workflow.Future
	var deferCancel workflow.CancelFunc

	var pendingTrigger board.ManagerTrigger
	pendingDoneIDs := make([]string, 0)
	pendingDoneSeen := make(map[string]struct{})

	addDoneID := func(id string) {
		if id == "" {
			return
		}
		if _, ok := pendingDoneSeen[id]; ok {
			return
		}
		pendingDoneSeen[id] = struct{}{}
		pendingDoneIDs = append(pendingDoneIDs, id)
	}

	cancelPeriodic := func() {
		if periodicCancel != nil {
			periodicCancel()
			periodicCancel = nil
		}
		periodicTimer = nil
	}
	armPeriodic := func() {
		cancelPeriodic()
		if enabled && intervalSec > 0 {
			tCtx, cancel := workflow.WithCancel(ctx)
			periodicCancel = cancel
			periodicTimer = workflow.NewTimer(tCtx, time.Duration(intervalSec)*time.Second)
		}
	}

	cancelDoneTimer := func() {
		if doneCancel != nil {
			doneCancel()
			doneCancel = nil
		}
		doneTimer = nil
	}
	armDoneDebounce := func() {
		cancelDoneTimer()
		tCtx, cancel := workflow.WithCancel(ctx)
		doneCancel = cancel
		doneTimer = workflow.NewTimer(tCtx, time.Duration(debounceSec)*time.Second)
	}

	cancelDeferTimer := func() {
		if deferCancel != nil {
			deferCancel()
			deferCancel = nil
		}
		deferTimer = nil
	}
	armDeferRetry := func() {
		cancelDeferTimer()
		tCtx, cancel := workflow.WithCancel(ctx)
		deferCancel = cancel
		deferTimer = workflow.NewTimer(tCtx, time.Duration(deferRetrySec)*time.Second)
	}

	// Merge triggers by priority: manual > done > periodic.
	queueTrigger := func(tr board.ManagerTrigger) {
		switch tr {
		case board.ManagerTriggerManual:
			pendingTrigger = board.ManagerTriggerManual
		case board.ManagerTriggerDone:
			if pendingTrigger != board.ManagerTriggerManual {
				pendingTrigger = board.ManagerTriggerDone
			}
		case board.ManagerTriggerPeriodic:
			if pendingTrigger == "" {
				pendingTrigger = board.ManagerTriggerPeriodic
			}
		}
	}

	startCheck := func(tr board.ManagerTrigger) {
		ids := make([]string, len(pendingDoneIDs))
		copy(ids, pendingDoneIDs)
		pendingDoneIDs = pendingDoneIDs[:0]
		clear(pendingDoneSeen)
		pendingTrigger = ""
		cancelDoneTimer()
		cancelDeferTimer()

		actOpts := workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Minute,
			HeartbeatTimeout:    time.Duration(heartbeatSec) * time.Second,
			WaitForCancellation: true,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    2 * time.Second,
				BackoffCoefficient: 2.0,
				MaximumInterval:    30 * time.Second,
				MaximumAttempts:    2,
			},
		}
		actCtx := workflow.WithActivityOptions(ctx, actOpts)
		actFuture = workflow.ExecuteActivity(actCtx, acts.RunFactoryManagerCheck, RunManagerCheckInput{
			Trigger:   tr,
			TicketIDs: ids,
		})
	}

	armPeriodic()

	const maxIterationsBeforeContinueAsNew = 400
	for iter := 0; iter < maxIterationsBeforeContinueAsNew; iter++ {
		if actFuture == nil && pendingTrigger != "" && deferTimer == nil {
			startCheck(pendingTrigger)
		}

		sel := workflow.NewSelector(ctx)

		if actFuture != nil {
			f := actFuture
			sel.AddFuture(f, func(fut workflow.Future) {
				var res RunManagerCheckResult
				err := fut.Get(ctx, &res)
				actFuture = nil
				if err == nil && res.DeferredDueToInteractiveChat {
					// User is actively chatting in the terminal: keep one coalesced check pending and retry shortly.
					queueTrigger(board.ManagerTriggerPeriodic)
					armDeferRetry()
					return
				}
				armPeriodic()
			})
		}

		if periodicTimer != nil {
			pt := periodicTimer
			sel.AddFuture(pt, func(fut workflow.Future) {
				err := fut.Get(ctx, nil)
				periodicTimer = nil
				periodicCancel = nil
				if err != nil {
					return
				}
				if enabled && intervalSec > 0 {
					queueTrigger(board.ManagerTriggerPeriodic)
					if actFuture != nil {
						armPeriodic()
					}
				}
			})
		}

		if doneTimer != nil {
			dt := doneTimer
			sel.AddFuture(dt, func(fut workflow.Future) {
				err := fut.Get(ctx, nil)
				doneTimer = nil
				doneCancel = nil
				if err != nil {
					return
				}
				queueTrigger(board.ManagerTriggerDone)
			})
		}

		if deferTimer != nil {
			ft := deferTimer
			sel.AddFuture(ft, func(fut workflow.Future) {
				err := fut.Get(ctx, nil)
				deferTimer = nil
				deferCancel = nil
				if err != nil {
					return
				}
				if pendingTrigger == "" {
					queueTrigger(board.ManagerTriggerPeriodic)
				}
			})
		}

		sel.AddReceive(configCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig ManagerConfigSignal
			c.Receive(ctx, &sig)
			enabled = sig.Enabled
			intervalSec = sig.IntervalSeconds
			checkOnDone = sig.CheckOnDone
			armPeriodic()
		})

		sel.AddReceive(doneCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig ManagerTicketDoneSignal
			c.Receive(ctx, &sig)
			if !checkOnDone {
				return
			}
			addDoneID(sig.TicketID)
			armDoneDebounce()
		})

		sel.AddReceive(runNowCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig ManagerRunNowSignal
			c.Receive(ctx, &sig)
			cancelDeferTimer()
			queueTrigger(board.ManagerTriggerManual)
		})

		sel.Select(ctx)
	}

	// Drain in-flight activity before ContinueAsNew.
	if actFuture != nil {
		_ = actFuture.Get(ctx, nil)
	}
	return workflow.NewContinueAsNewError(ctx, FactoryManagerWorkflow, FactoryManagerWorkflowInput{
		Enabled:             enabled,
		IntervalSeconds:     intervalSec,
		CheckOnDone:         checkOnDone,
		DoneDebounceSeconds: debounceSec,
		DeferRetrySeconds:   deferRetrySec,
		HeartbeatSeconds:    heartbeatSec,
	})
}
