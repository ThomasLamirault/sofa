package orchestrator

import (
	"context"
	"errors"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"go.temporal.io/api/serviceerror"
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

func NewWorker(c client.Client, acts *Activities) worker.Worker {
	w := worker.New(c, TaskQueue, worker.Options{})
	w.RegisterWorkflow(TicketWorkflow)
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
