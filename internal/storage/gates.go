package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/jackc/pgx/v5"
)

func (s *Store) RecordGateDecision(ctx context.Context, d board.GateDecision) (board.GateDecision, error) {
	var out board.GateDecision
	var fromStr, toStr, engStr, verdictStr string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO transition_decisions (ticket_id, stage_run_id, from_stage, to_stage, engine, verdict, confidence, reason)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id, ticket_id, stage_run_id, from_stage, to_stage, engine, verdict, confidence, reason, created_at`,
		d.TicketID, d.StageRunID, string(d.FromStage), string(d.ToStage), string(d.Engine), string(d.Verdict), d.Confidence, d.Reason,
	).Scan(
		&out.ID, &out.TicketID, &out.StageRunID, &fromStr, &toStr, &engStr, &verdictStr,
		&out.Confidence, &out.Reason, &out.CreatedAt,
	)
	if err != nil {
		return board.GateDecision{}, fmt.Errorf("insert gate decision: %w", err)
	}
	out.FromStage = board.Stage(fromStr)
	out.ToStage = board.Stage(toStr)
	out.Engine = board.TransitionGateMode(engStr)
	out.Verdict = board.GateVerdict(verdictStr)
	return out, nil
}

func (s *Store) ListGateDecisions(ctx context.Context, ticketID string) ([]board.GateDecision, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, ticket_id, stage_run_id, from_stage, to_stage, engine, verdict, confidence, reason, created_at
		 FROM transition_decisions
		 WHERE ticket_id = $1
		 ORDER BY created_at DESC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("list gate decisions: %w", err)
	}
	defer rows.Close()

	out := []board.GateDecision{}
	for rows.Next() {
		var d board.GateDecision
		var fromStr, toStr, engStr, verdictStr string
		if err := rows.Scan(
			&d.ID, &d.TicketID, &d.StageRunID, &fromStr, &toStr, &engStr, &verdictStr,
			&d.Confidence, &d.Reason, &d.CreatedAt,
		); err != nil {
			return nil, err
		}
		d.FromStage = board.Stage(fromStr)
		d.ToStage = board.Stage(toStr)
		d.Engine = board.TransitionGateMode(engStr)
		d.Verdict = board.GateVerdict(verdictStr)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SetTicketGateReview(ctx context.Context, ticketID string, needsReview bool) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tickets SET gate_needs_review = $2, updated_at = now() WHERE id = $1`,
		ticketID, needsReview,
	)
	return err
}

func (s *Store) MoveTicketByGate(ctx context.Context, id string, targetStage board.Stage, isRejection bool) (board.Ticket, error) {
	if !targetStage.Valid() {
		return board.Ticket{}, board.ErrInvalidInput
	}
	cur, err := s.GetTicket(ctx, id)
	if err != nil {
		return board.Ticket{}, err
	}
	if cur.ArchivedAt != nil {
		return board.Ticket{}, board.ErrArchived
	}

	var targetColID string
	err = s.pool.QueryRow(ctx,
		`SELECT id FROM columns WHERE board_id = $1 AND stage_key = $2`,
		cur.BoardID, string(targetStage),
	).Scan(&targetColID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.Ticket{}, board.ErrNotFound
		}
		return board.Ticket{}, fmt.Errorf("find target column: %w", err)
	}

	nextRejectCount := 0
	if isRejection {
		nextRejectCount = cur.AutoRejectCount + 1
	}

	_, err = s.pool.Exec(ctx,
		`UPDATE tickets
		 SET column_id = $2, column_entered_at = now(), execution_status = 'idle',
		     gate_needs_review = FALSE, auto_reject_count = $3, updated_at = now()
		 WHERE id = $1`,
		id, targetColID, nextRejectCount,
	)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("move ticket by gate: %w", err)
	}
	return s.GetTicket(ctx, id)
}
