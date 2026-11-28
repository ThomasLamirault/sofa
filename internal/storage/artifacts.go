package storage

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

func (s *Store) GetDeployTarget(ctx context.Context, id string) (board.DeployTarget, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, name, target_type, config, instructions, require_confirmation, allowed_secrets, default_repository, created_at, updated_at
		 FROM deploy_targets WHERE id = $1`,
		id,
	)
	return scanDeployTarget(row)
}

func (s *Store) SaveArtifact(ctx context.Context, ticketID, runID string, stage board.Stage, kind, filePath, content string) (board.Artifact, error) {
	var a board.Artifact
	var stageKey string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO ticket_artifacts (ticket_id, stage_run_id, stage_key, kind, file_path, content)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, ticket_id, stage_run_id, stage_key, kind, file_path, content, created_at`,
		ticketID, runID, string(stage), kind, filePath, content,
	).Scan(&a.ID, &a.TicketID, &a.StageRunID, &stageKey, &a.Kind, &a.FilePath, &a.Content, &a.CreatedAt)
	if err != nil {
		return board.Artifact{}, fmt.Errorf("insert artifact: %w", err)
	}
	a.Stage = board.Stage(stageKey)
	return a, nil
}

func (s *Store) ListArtifacts(ctx context.Context, ticketID string) ([]board.Artifact, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, ticket_id, stage_run_id, stage_key, kind, file_path, content, created_at
		 FROM ticket_artifacts
		 WHERE ticket_id = $1
		 ORDER BY created_at DESC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	defer rows.Close()

	out := []board.Artifact{}
	for rows.Next() {
		var a board.Artifact
		var stageKey string
		if err := rows.Scan(&a.ID, &a.TicketID, &a.StageRunID, &stageKey, &a.Kind, &a.FilePath, &a.Content, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Stage = board.Stage(stageKey)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) LatestArtifactsByKind(ctx context.Context, ticketID string) (map[string]board.Artifact, error) {
	all, err := s.ListArtifacts(ctx, ticketID)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]board.Artifact)
	for _, a := range all {
		if _, exists := latest[a.Kind]; !exists {
			latest[a.Kind] = a
		}
	}
	return latest, nil
}

func (s *Store) UpdateTicketDelivery(ctx context.Context, ticketID, branchName, prURL string, metrics *board.TestMetrics) error {
	var metricsRaw []byte
	if metrics != nil {
		var err error
		metricsRaw, err = json.Marshal(metrics)
		if err != nil {
			return err
		}
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE tickets
		 SET branch_name = CASE WHEN $2 <> '' THEN $2 ELSE branch_name END,
		     pr_url = CASE WHEN $3 <> '' THEN $3 ELSE pr_url END,
		     test_metrics = COALESCE($4::jsonb, test_metrics),
		     updated_at = now()
		 WHERE id = $1`,
		ticketID, branchName, prURL, metricsRaw,
	)
	if err != nil {
		return fmt.Errorf("update ticket delivery: %w", err)
	}
	return nil
}
