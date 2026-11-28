package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/jackc/pgx/v5"
)

func (s *Store) GetColumnByID(ctx context.Context, id string) (board.Column, error) {
	var c board.Column
	var stageKey string
	err := s.pool.QueryRow(ctx,
		`SELECT c.id, c.board_id, c.stage_key, c.name, c.position,
		        c.agent_profile_id, COALESCE(ap.name, ''), c.stage_prompt,
		        c.max_concurrency, c.timeout_seconds
		 FROM columns c
		 LEFT JOIN agent_profiles ap ON ap.id = c.agent_profile_id
		 WHERE c.id = $1`,
		id,
	).Scan(
		&c.ID, &c.BoardID, &stageKey, &c.Name, &c.Position,
		&c.AgentProfileID, &c.AgentProfileName, &c.StagePrompt,
		&c.MaxConcurrency, &c.TimeoutSeconds,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.Column{}, board.ErrNotFound
		}
		return board.Column{}, err
	}
	c.Stage = board.Stage(stageKey)
	c.Tickets = []board.Ticket{}
	return c, nil
}

func (s *Store) SetTicketExecutionStatus(ctx context.Context, ticketID string, status board.ExecutionStatus) error {
	_, err := s.pool.Exec(ctx, `UPDATE tickets SET execution_status = $2, updated_at = now() WHERE id = $1`, ticketID, string(status))
	return err
}

func (s *Store) CreateStageRun(ctx context.Context, ticketID string, stage board.Stage, profileID *string, sessionID string) (board.StageRun, error) {
	var r board.StageRun
	var stageKey, status string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO stage_runs (ticket_id, stage_key, agent_profile_id, session_id, status)
		 VALUES ($1, $2, $3, $4, 'running')
		 RETURNING id, ticket_id, stage_key, agent_profile_id, session_id, status, tokens_in, tokens_out, error_message, started_at, ended_at`,
		ticketID, string(stage), profileID, sessionID,
	).Scan(
		&r.ID, &r.TicketID, &stageKey, &r.AgentProfileID, &r.SessionID,
		&status, &r.TokensIn, &r.TokensOut, &r.ErrorMessage, &r.StartedAt, &r.EndedAt,
	)
	if err != nil {
		return board.StageRun{}, fmt.Errorf("insert stage run: %w", err)
	}
	r.Stage = board.Stage(stageKey)
	r.Status = board.ExecutionStatus(status)
	_, _ = s.pool.Exec(ctx, `UPDATE tickets SET execution_status = 'running', updated_at = now() WHERE id = $1`, ticketID)
	return r, nil
}

func (s *Store) UpdateStageRun(ctx context.Context, runID string, status board.ExecutionStatus, tokensIn, tokensOut int, errMsg string, finished bool) (board.StageRun, error) {
	var r board.StageRun
	var stageKey, statusStr string
	err := s.pool.QueryRow(ctx,
		`UPDATE stage_runs
		 SET status = $2,
		     tokens_in = CASE WHEN $3 > 0 THEN $3 ELSE tokens_in END,
		     tokens_out = CASE WHEN $4 > 0 THEN $4 ELSE tokens_out END,
		     error_message = CASE WHEN $5 <> '' THEN $5 ELSE error_message END,
		     ended_at = CASE WHEN $6 THEN now() ELSE ended_at END
		 WHERE id = $1
		 RETURNING id, ticket_id, stage_key, agent_profile_id, session_id, status, tokens_in, tokens_out, error_message, started_at, ended_at`,
		runID, string(status), tokensIn, tokensOut, errMsg, finished,
	).Scan(
		&r.ID, &r.TicketID, &stageKey, &r.AgentProfileID, &r.SessionID,
		&statusStr, &r.TokensIn, &r.TokensOut, &r.ErrorMessage, &r.StartedAt, &r.EndedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.StageRun{}, board.ErrNotFound
		}
		return board.StageRun{}, fmt.Errorf("update stage run: %w", err)
	}
	r.Stage = board.Stage(stageKey)
	r.Status = board.ExecutionStatus(statusStr)
	_, _ = s.pool.Exec(ctx, `UPDATE tickets SET execution_status = $2, updated_at = now() WHERE id = $1`, r.TicketID, string(status))
	return r, nil
}

func (s *Store) ListStageRuns(ctx context.Context, ticketID string) ([]board.StageRun, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, ticket_id, stage_key, agent_profile_id, session_id, status, tokens_in, tokens_out, error_message, started_at, ended_at
		 FROM stage_runs
		 WHERE ticket_id = $1
		 ORDER BY started_at DESC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("list stage runs: %w", err)
	}
	defer rows.Close()

	out := []board.StageRun{}
	for rows.Next() {
		var r board.StageRun
		var stageKey, statusStr string
		if err := rows.Scan(
			&r.ID, &r.TicketID, &stageKey, &r.AgentProfileID, &r.SessionID,
			&statusStr, &r.TokensIn, &r.TokensOut, &r.ErrorMessage, &r.StartedAt, &r.EndedAt,
		); err != nil {
			return nil, err
		}
		r.Stage = board.Stage(stageKey)
		r.Status = board.ExecutionStatus(statusStr)
		out = append(out, r)
	}
	return out, rows.Err()
}
