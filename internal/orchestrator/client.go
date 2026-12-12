package orchestrator

import (
	"context"
	"errors"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

type TemporalOrchestrator struct {
	client client.Client
}

func NewTemporalOrchestrator(c client.Client) *TemporalOrchestrator {
	return &TemporalOrchestrator{client: c}
}

func (o *TemporalOrchestrator) OnStageMoved(ctx context.Context, ticket board.Ticket, timeoutSeconds int) error {
	if ticket.Stage == board.StageDraft {
		// If workflow exists, signal move back to draft; if not started yet, nothing to do.
		err := o.client.SignalWorkflow(ctx, WorkflowIDForTicket(ticket.ID), "", SignalStageMoved, StageMovedSignal{
			Stage:          board.StageDraft,
			TimeoutSeconds: timeoutSeconds,
		})
		if isNotFound(err) {
			return nil
		}
		return err
	}

	opts := client.StartWorkflowOptions{
		ID:        WorkflowIDForTicket(ticket.ID),
		TaskQueue: TaskQueue,
	}
	// Pass InitialStage=StageDraft so the bundled StageMoved signal triggers exactly one StageRun.
	_, err := o.client.SignalWithStartWorkflow(
		ctx,
		WorkflowIDForTicket(ticket.ID),
		SignalStageMoved,
		StageMovedSignal{
			Stage:          ticket.Stage,
			TimeoutSeconds: timeoutSeconds,
		},
		opts,
		TicketWorkflow,
		TicketWorkflowInput{
			TicketID:       ticket.ID,
			InitialStage:   board.StageDraft,
			TimeoutSeconds: timeoutSeconds,
		},
	)
	return err
}

func (o *TemporalOrchestrator) OnRerun(ctx context.Context, ticket board.Ticket, timeoutSeconds int) error {
	if ticket.Stage == board.StageDraft {
		return board.ErrInvalidInput
	}
	opts := client.StartWorkflowOptions{
		ID:        WorkflowIDForTicket(ticket.ID),
		TaskQueue: TaskQueue,
	}
	_, err := o.client.SignalWithStartWorkflow(
		ctx,
		WorkflowIDForTicket(ticket.ID),
		SignalStageMoved,
		StageMovedSignal{
			Stage:          ticket.Stage,
			TimeoutSeconds: timeoutSeconds,
		},
		opts,
		TicketWorkflow,
		TicketWorkflowInput{
			TicketID:       ticket.ID,
			InitialStage:   board.StageDraft,
			TimeoutSeconds: timeoutSeconds,
		},
	)
	return err
}

func (o *TemporalOrchestrator) OnArchive(ctx context.Context, ticketID string) error {
	err := o.client.SignalWorkflow(ctx, WorkflowIDForTicket(ticketID), "", SignalArchiveTicket, ArchiveTicketSignal{})
	if isNotFound(err) {
		return nil
	}
	return err
}

func (o *TemporalOrchestrator) EnsureFactoryManager(ctx context.Context, cfg board.FactoryManagerConfig) error {
	opts := client.StartWorkflowOptions{
		ID:        FactoryManagerWorkflowID,
		TaskQueue: TaskQueue,
	}
	_, err := o.client.SignalWithStartWorkflow(
		ctx,
		FactoryManagerWorkflowID,
		SignalManagerConfigUpdated,
		ManagerConfigSignal{
			Enabled:         cfg.Enabled,
			IntervalSeconds: cfg.IntervalSeconds,
			CheckOnDone:     cfg.CheckOnDone,
		},
		opts,
		FactoryManagerWorkflow,
		FactoryManagerWorkflowInput{
			Enabled:         cfg.Enabled,
			IntervalSeconds: cfg.IntervalSeconds,
			CheckOnDone:     cfg.CheckOnDone,
		},
	)
	return err
}

func (o *TemporalOrchestrator) OnManagerConfigUpdated(ctx context.Context, cfg board.FactoryManagerConfig) error {
	return o.EnsureFactoryManager(ctx, cfg)
}

func (o *TemporalOrchestrator) OnTicketEnteredDone(ctx context.Context, ticketID string) error {
	opts := client.StartWorkflowOptions{
		ID:        FactoryManagerWorkflowID,
		TaskQueue: TaskQueue,
	}
	_, err := o.client.SignalWithStartWorkflow(
		ctx,
		FactoryManagerWorkflowID,
		SignalManagerTicketDone,
		ManagerTicketDoneSignal{TicketID: ticketID},
		opts,
		FactoryManagerWorkflow,
		FactoryManagerWorkflowInput{
			Enabled:         false,
			IntervalSeconds: 1800,
			CheckOnDone:     true,
		},
	)
	return err
}

func (o *TemporalOrchestrator) TriggerManagerRunNow(ctx context.Context) error {
	opts := client.StartWorkflowOptions{
		ID:        FactoryManagerWorkflowID,
		TaskQueue: TaskQueue,
	}
	_, err := o.client.SignalWithStartWorkflow(
		ctx,
		FactoryManagerWorkflowID,
		SignalManagerRunNow,
		ManagerRunNowSignal{},
		opts,
		FactoryManagerWorkflow,
		FactoryManagerWorkflowInput{
			Enabled:         false,
			IntervalSeconds: 1800,
			CheckOnDone:     true,
		},
	)
	return err
}

func (o *TemporalOrchestrator) ListRunningTicketWorkflows(ctx context.Context) ([]RunningWorkflowInfo, error) {
	resp, err := o.client.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
		Query:    `ExecutionStatus="Running" AND WorkflowType="TicketWorkflow"`,
		PageSize: 200,
	})
	if err != nil {
		return nil, err
	}
	out := make([]RunningWorkflowInfo, 0, len(resp.Executions))
	for _, ex := range resp.Executions {
		if ex.Execution == nil {
			continue
		}
		wfID := ex.Execution.WorkflowId
		ticketID := strings.TrimPrefix(wfID, "ticket-")
		info := RunningWorkflowInfo{
			WorkflowID: wfID,
			RunID:      ex.Execution.RunId,
			TicketID:   ticketID,
		}
		if ex.StartTime != nil {
			info.StartTime = ex.StartTime.AsTime()
		}
		out = append(out, info)
	}
	return out, nil
}

func (o *TemporalOrchestrator) TerminateWorkflow(ctx context.Context, workflowID, reason string) error {
	err := o.client.TerminateWorkflow(ctx, workflowID, "", reason)
	if isNotFound(err) {
		return nil
	}
	return err
}

func NewWorker(c client.Client, acts *Activities) worker.Worker {
	w := worker.New(c, TaskQueue, worker.Options{})
	w.RegisterWorkflow(TicketWorkflow)
	w.RegisterWorkflow(FactoryManagerWorkflow)
	w.RegisterActivity(acts)
	return w
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var nf *serviceerror.NotFound
	return errors.As(err, &nf)
}
