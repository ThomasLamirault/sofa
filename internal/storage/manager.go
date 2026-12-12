package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/jackc/pgx/v5"
)

const factoryManagerConfigID = "default"

func (s *Store) GetFactoryManagerConfig(ctx context.Context) (board.FactoryManagerConfig, error) {
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO factory_manager_config (id, enabled, interval_seconds, check_on_done)
		 VALUES ($1, FALSE, 1800, TRUE)
		 ON CONFLICT (id) DO NOTHING`,
		factoryManagerConfigID,
	); err != nil {
		return board.FactoryManagerConfig{}, fmt.Errorf("ensure factory manager config: %w", err)
	}

	var cfg board.FactoryManagerConfig
	var profileName *string
	err := s.pool.QueryRow(ctx, `
		SELECT c.enabled, c.agent_profile_id, ap.name, c.interval_seconds, c.check_on_done,
		       c.system_prompt, c.last_state_hash, c.last_checked_at, c.next_check_at, c.updated_at
		FROM factory_manager_config c
		LEFT JOIN agent_profiles ap ON ap.id = c.agent_profile_id
		WHERE c.id = $1`,
		factoryManagerConfigID,
	).Scan(
		&cfg.Enabled, &cfg.AgentProfileID, &profileName, &cfg.IntervalSeconds, &cfg.CheckOnDone,
		&cfg.SystemPrompt, &cfg.LastStateHash, &cfg.LastCheckedAt, &cfg.NextCheckAt, &cfg.UpdatedAt,
	)
	if err != nil {
		return board.FactoryManagerConfig{}, fmt.Errorf("get factory manager config: %w", err)
	}
	if profileName != nil {
		cfg.AgentProfileName = *profileName
	}
	return cfg, nil
}

func (s *Store) UpdateFactoryManagerConfig(ctx context.Context, in board.UpdateFactoryManagerConfigInput) (board.FactoryManagerConfig, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.FactoryManagerConfig{}, err
	}
	cur, err := s.GetFactoryManagerConfig(ctx)
	if err != nil {
		return board.FactoryManagerConfig{}, err
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.ClearProfile {
		cur.AgentProfileID = nil
	} else if in.AgentProfileID != nil {
		cur.AgentProfileID = in.AgentProfileID
	}
	if in.IntervalSeconds != nil {
		cur.IntervalSeconds = *in.IntervalSeconds
	}
	if in.CheckOnDone != nil {
		cur.CheckOnDone = *in.CheckOnDone
	}
	if in.SystemPrompt != nil {
		cur.SystemPrompt = *in.SystemPrompt
	}

	var nextCheck *time.Time
	if cur.Enabled && cur.IntervalSeconds > 0 {
		t := time.Now().UTC().Add(time.Duration(cur.IntervalSeconds) * time.Second)
		nextCheck = &t
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE factory_manager_config
		SET enabled = $2,
		    agent_profile_id = $3,
		    interval_seconds = $4,
		    check_on_done = $5,
		    system_prompt = $6,
		    next_check_at = $7,
		    updated_at = now()
		WHERE id = $1`,
		factoryManagerConfigID, cur.Enabled, cur.AgentProfileID,
		cur.IntervalSeconds, cur.CheckOnDone, cur.SystemPrompt, nextCheck,
	)
	if err != nil {
		return board.FactoryManagerConfig{}, fmt.Errorf("update factory manager config: %w", err)
	}
	return s.GetFactoryManagerConfig(ctx)
}

func (s *Store) UpdateFactoryManagerCheckTimestamps(ctx context.Context, stateHash string, checkedAt time.Time, nextCheck *time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE factory_manager_config
		SET last_state_hash = $2,
		    last_checked_at = $3,
		    next_check_at = $4,
		    updated_at = now()
		WHERE id = $1`,
		factoryManagerConfigID, stateHash, checkedAt, nextCheck,
	)
	if err != nil {
		return fmt.Errorf("update factory manager timestamps: %w", err)
	}
	return nil
}

func (s *Store) CreateManagerRun(ctx context.Context, trigger board.ManagerTrigger, triggerTicketID *string, stateHash string) (board.ManagerRun, error) {
	var run board.ManagerRun
	var trig, status string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO manager_runs (trigger, trigger_ticket_id, status, state_hash)
		VALUES ($1, $2, $3, $4)
		RETURNING id, trigger, trigger_ticket_id, status, state_hash, summary, audit_report, tokens_in, tokens_out, error_message, started_at, finished_at`,
		string(trigger), triggerTicketID, string(board.ManagerStatusRunning), stateHash,
	).Scan(
		&run.ID, &trig, &run.TriggerTicketID, &status, &run.StateHash, &run.Summary,
		&run.AuditReport, &run.TokensIn, &run.TokensOut, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt,
	)
	if err != nil {
		return board.ManagerRun{}, fmt.Errorf("create manager run: %w", err)
	}
	run.Trigger = board.ManagerTrigger(trig)
	run.Status = board.ManagerRunStatus(status)
	return run, nil
}

func (s *Store) UpdateManagerRun(ctx context.Context, id string, status board.ManagerRunStatus, summary, auditReport string, tokensIn, tokensOut int, errMsg string, finished bool) (board.ManagerRun, error) {
	var run board.ManagerRun
	var trig, st string
	err := s.pool.QueryRow(ctx, `
		UPDATE manager_runs
		SET status = $2,
		    summary = CASE WHEN $3 <> '' THEN $3 ELSE summary END,
		    audit_report = CASE WHEN $4 <> '' THEN $4 ELSE audit_report END,
		    tokens_in = GREATEST(tokens_in, $5),
		    tokens_out = GREATEST(tokens_out, $6),
		    error_message = CASE WHEN $7 <> '' THEN $7 ELSE error_message END,
		    finished_at = CASE WHEN $8 THEN now() ELSE finished_at END
		WHERE id = $1
		RETURNING id, trigger, trigger_ticket_id, status, state_hash, summary, audit_report, tokens_in, tokens_out, error_message, started_at, finished_at`,
		id, string(status), summary, auditReport, tokensIn, tokensOut, errMsg, finished,
	).Scan(
		&run.ID, &trig, &run.TriggerTicketID, &st, &run.StateHash, &run.Summary,
		&run.AuditReport, &run.TokensIn, &run.TokensOut, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return board.ManagerRun{}, board.ErrNotFound
	}
	if err != nil {
		return board.ManagerRun{}, fmt.Errorf("update manager run: %w", err)
	}
	run.Trigger = board.ManagerTrigger(trig)
	run.Status = board.ManagerRunStatus(st)
	return run, nil
}

func (s *Store) GetManagerRun(ctx context.Context, id string) (board.ManagerRun, error) {
	var run board.ManagerRun
	var trig, st string
	err := s.pool.QueryRow(ctx, `
		SELECT id, trigger, trigger_ticket_id, status, state_hash, summary, audit_report,
		       tokens_in, tokens_out, error_message, started_at, finished_at
		FROM manager_runs
		WHERE id = $1`, id,
	).Scan(
		&run.ID, &trig, &run.TriggerTicketID, &st, &run.StateHash, &run.Summary,
		&run.AuditReport, &run.TokensIn, &run.TokensOut, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return board.ManagerRun{}, board.ErrNotFound
	}
	if err != nil {
		return board.ManagerRun{}, fmt.Errorf("get manager run: %w", err)
	}
	run.Trigger = board.ManagerTrigger(trig)
	run.Status = board.ManagerRunStatus(st)
	return run, nil
}

func (s *Store) ListManagerRuns(ctx context.Context, limit int) ([]board.ManagerRun, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, trigger, trigger_ticket_id, status, state_hash, summary, audit_report,
		       tokens_in, tokens_out, error_message, started_at, finished_at
		FROM manager_runs
		ORDER BY started_at DESC
		LIMIT $1`, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list manager runs: %w", err)
	}
	defer rows.Close()

	runs := make([]board.ManagerRun, 0)
	for rows.Next() {
		var run board.ManagerRun
		var trig, st string
		if err := rows.Scan(
			&run.ID, &trig, &run.TriggerTicketID, &st, &run.StateHash, &run.Summary,
			&run.AuditReport, &run.TokensIn, &run.TokensOut, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt,
		); err != nil {
			return nil, fmt.Errorf("scan manager run: %w", err)
		}
		run.Trigger = board.ManagerTrigger(trig)
		run.Status = board.ManagerRunStatus(st)
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (s *Store) PruneOldManagerRuns(ctx context.Context, keepCount int) ([]string, error) {
	if keepCount <= 0 {
		keepCount = 50
	}
	rows, err := s.pool.Query(ctx, `
		DELETE FROM manager_runs
		WHERE id IN (
			SELECT id FROM manager_runs
			ORDER BY started_at DESC
			OFFSET $1
		)
		RETURNING id`, keepCount,
	)
	if err != nil {
		return nil, fmt.Errorf("prune old manager runs: %w", err)
	}
	defer rows.Close()

	var deleted []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan pruned manager run id: %w", err)
		}
		deleted = append(deleted, id)
	}
	return deleted, rows.Err()
}

func (s *Store) UpsertManagerProposal(ctx context.Context, in board.CreateManagerProposalInput) (board.ManagerProposal, bool, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.ManagerProposal{}, false, err
	}
	if in.Fingerprint == "" {
		in.Fingerprint = defaultProposalFingerprint(in)
	}

	// Check if this exact fingerprint was previously dismissed: suppress re-flagging.
	var dismissedID string
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM manager_proposals
		WHERE fingerprint = $1 AND status = $2
		ORDER BY resolved_at DESC NULLS LAST
		LIMIT 1`,
		in.Fingerprint, string(board.ProposalStatusDismissed),
	).Scan(&dismissedID)
	if err == nil {
		p, gErr := s.GetManagerProposal(ctx, dismissedID)
		return p, true, gErr
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return board.ManagerProposal{}, false, fmt.Errorf("check dismissed proposal: %w", err)
	}

	metaBytes, err := json.Marshal(in.Metadata)
	if err != nil || len(in.Metadata) == 0 {
		metaBytes = []byte("{}")
	}

	// If a pending proposal with the same fingerprint exists, refresh it in place.
	var existingID string
	err = s.pool.QueryRow(ctx, `
		SELECT id FROM manager_proposals
		WHERE fingerprint = $1 AND status = $2
		ORDER BY created_at DESC
		LIMIT 1`,
		in.Fingerprint, string(board.ProposalStatusPending),
	).Scan(&existingID)
	if err == nil {
		if _, uErr := s.pool.Exec(ctx, `
			UPDATE manager_proposals
			SET manager_run_id = COALESCE($2, manager_run_id),
			    title = $3,
			    reason = CASE WHEN $4 <> '' THEN $4 ELSE reason END,
			    repository = CASE WHEN $5 <> '' THEN $5 ELSE repository END,
			    branch_name = CASE WHEN $6 <> '' THEN $6 ELSE branch_name END,
			    worktree_path = CASE WHEN $7 <> '' THEN $7 ELSE worktree_path END,
			    workflow_id = CASE WHEN $8 <> '' THEN $8 ELSE workflow_id END,
			    metadata = $9::jsonb
			WHERE id = $1`,
			existingID, in.ManagerRunID, in.Title, in.Reason,
			in.Repository, in.BranchName, in.WorktreePath, in.WorkflowID, string(metaBytes),
		); uErr != nil {
			return board.ManagerProposal{}, false, fmt.Errorf("refresh pending proposal: %w", uErr)
		}
		p, gErr := s.GetManagerProposal(ctx, existingID)
		return p, false, gErr
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return board.ManagerProposal{}, false, fmt.Errorf("check pending proposal: %w", err)
	}

	var createdID string
	err = s.pool.QueryRow(ctx, `
		INSERT INTO manager_proposals
		  (manager_run_id, kind, status, fingerprint, title, reason, ticket_id, project_id,
		   repository, branch_name, worktree_path, workflow_id, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb)
		RETURNING id`,
		in.ManagerRunID, string(in.Kind), string(board.ProposalStatusPending), in.Fingerprint,
		in.Title, in.Reason, in.TicketID, in.ProjectID,
		in.Repository, in.BranchName, in.WorktreePath, in.WorkflowID, string(metaBytes),
	).Scan(&createdID)
	if err != nil {
		return board.ManagerProposal{}, false, fmt.Errorf("insert manager proposal: %w", err)
	}
	p, gErr := s.GetManagerProposal(ctx, createdID)
	return p, false, gErr
}

func defaultProposalFingerprint(in board.CreateManagerProposalInput) string {
	ticketID := ""
	if in.TicketID != nil {
		ticketID = *in.TicketID
	}
	parts := []string{
		string(in.Kind),
		ticketID,
		in.Repository,
		in.BranchName,
		in.WorktreePath,
		in.WorkflowID,
	}
	return strings.Join(parts, "|")
}

func (s *Store) GetManagerProposal(ctx context.Context, id string) (board.ManagerProposal, error) {
	var p board.ManagerProposal
	var kind, status string
	var ticketTitle, ticketStage, projectName *string
	var metaRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT mp.id, mp.manager_run_id, mp.kind, mp.status, mp.fingerprint, mp.title, mp.reason,
		       mp.ticket_id, t.title, c.stage_key, mp.project_id, pr.name,
		       mp.repository, mp.branch_name, mp.worktree_path, mp.workflow_id,
		       mp.metadata, mp.created_at, mp.resolved_at
		FROM manager_proposals mp
		LEFT JOIN tickets t ON t.id = mp.ticket_id
		LEFT JOIN columns c ON c.id = t.column_id
		LEFT JOIN projects pr ON pr.id = mp.project_id
		WHERE mp.id = $1`, id,
	).Scan(
		&p.ID, &p.ManagerRunID, &kind, &status, &p.Fingerprint, &p.Title, &p.Reason,
		&p.TicketID, &ticketTitle, &ticketStage, &p.ProjectID, &projectName,
		&p.Repository, &p.BranchName, &p.WorktreePath, &p.WorkflowID,
		&metaRaw, &p.CreatedAt, &p.ResolvedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return board.ManagerProposal{}, board.ErrNotFound
	}
	if err != nil {
		return board.ManagerProposal{}, fmt.Errorf("get manager proposal: %w", err)
	}
	p.Kind = board.ProposalKind(kind)
	p.Status = board.ProposalStatus(status)
	if ticketTitle != nil {
		p.TicketTitle = *ticketTitle
	}
	if ticketStage != nil {
		p.TicketStage = board.Stage(*ticketStage)
	}
	if projectName != nil {
		p.ProjectName = *projectName
	}
	if len(metaRaw) > 0 {
		_ = json.Unmarshal(metaRaw, &p.Metadata)
	}
	return p, nil
}

func (s *Store) ListManagerProposals(ctx context.Context, statusFilter board.ProposalStatus) ([]board.ManagerProposal, error) {
	query := `
		SELECT mp.id, mp.manager_run_id, mp.kind, mp.status, mp.fingerprint, mp.title, mp.reason,
		       mp.ticket_id, t.title, c.stage_key, mp.project_id, pr.name,
		       mp.repository, mp.branch_name, mp.worktree_path, mp.workflow_id,
		       mp.metadata, mp.created_at, mp.resolved_at
		FROM manager_proposals mp
		LEFT JOIN tickets t ON t.id = mp.ticket_id
		LEFT JOIN columns c ON c.id = t.column_id
		LEFT JOIN projects pr ON pr.id = mp.project_id`
	var args []any
	if statusFilter != "" {
		query += ` WHERE mp.status = $1`
		args = append(args, string(statusFilter))
	}
	query += ` ORDER BY CASE mp.status WHEN 'pending' THEN 0 ELSE 1 END, mp.created_at DESC LIMIT 200`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list manager proposals: %w", err)
	}
	defer rows.Close()

	out := make([]board.ManagerProposal, 0)
	for rows.Next() {
		var p board.ManagerProposal
		var kind, status string
		var ticketTitle, ticketStage, projectName *string
		var metaRaw []byte
		if err := rows.Scan(
			&p.ID, &p.ManagerRunID, &kind, &status, &p.Fingerprint, &p.Title, &p.Reason,
			&p.TicketID, &ticketTitle, &ticketStage, &p.ProjectID, &projectName,
			&p.Repository, &p.BranchName, &p.WorktreePath, &p.WorkflowID,
			&metaRaw, &p.CreatedAt, &p.ResolvedAt,
		); err != nil {
			return nil, fmt.Errorf("scan manager proposal: %w", err)
		}
		p.Kind = board.ProposalKind(kind)
		p.Status = board.ProposalStatus(status)
		if ticketTitle != nil {
			p.TicketTitle = *ticketTitle
		}
		if ticketStage != nil {
			p.TicketStage = board.Stage(*ticketStage)
		}
		if projectName != nil {
			p.ProjectName = *projectName
		}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &p.Metadata)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ResolveManagerProposal(ctx context.Context, id string, status board.ProposalStatus) (board.ManagerProposal, error) {
	if status != board.ProposalStatusApproved && status != board.ProposalStatusDismissed {
		return board.ManagerProposal{}, board.ErrInvalidInput
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE manager_proposals
		SET status = $2, resolved_at = now()
		WHERE id = $1`, id, string(status),
	)
	if err != nil {
		return board.ManagerProposal{}, fmt.Errorf("resolve manager proposal: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return board.ManagerProposal{}, board.ErrNotFound
	}
	return s.GetManagerProposal(ctx, id)
}

func (s *Store) AddTicketTags(ctx context.Context, ticketID string, toAdd []string) (board.Ticket, error) {
	t, err := s.GetTicket(ctx, ticketID)
	if err != nil {
		return board.Ticket{}, err
	}
	if t.ArchivedAt != nil {
		return t, board.ErrArchived
	}
	merged := append([]string{}, t.Tags...)
	merged = append(merged, toAdd...)
	return s.UpdateTicket(ctx, ticketID, board.UpdateTicketInput{Tags: &merged})
}

func (s *Store) RemoveTicketTags(ctx context.Context, ticketID string, toRemove []string) (board.Ticket, error) {
	t, err := s.GetTicket(ctx, ticketID)
	if err != nil {
		return board.Ticket{}, err
	}
	if t.ArchivedAt != nil {
		return t, nil
	}
	rm := make(map[string]struct{}, len(toRemove))
	for _, tag := range toRemove {
		rm[strings.ToLower(strings.TrimSpace(tag))] = struct{}{}
	}
	kept := make([]string, 0, len(t.Tags))
	for _, tag := range t.Tags {
		if _, drop := rm[strings.ToLower(strings.TrimSpace(tag))]; !drop {
			kept = append(kept, tag)
		}
	}
	return s.UpdateTicket(ctx, ticketID, board.UpdateTicketInput{Tags: &kept})
}
