package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool          *pgxpool.Pool
	testSchema    string
	testAdminPool *pgxpool.Pool
}

func Open(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	return openPool(ctx, pool)
}

func openPool(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	s := &Store{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate postgres: %w", err)
	}
	if err := s.ensureDefaultBoard(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("seed default board: %w", err)
	}
	return s, nil
}

// OpenForTest opens a store in a unique schema within the supplied database.
// This keeps ResetForTest and test writes isolated from other test binaries,
// including binaries that still use the database's default schema.
func OpenForTest(ctx context.Context, dsn string) (*Store, error) {
	suffix := make([]byte, 16)
	if _, err := rand.Read(suffix); err != nil {
		return nil, fmt.Errorf("generate test schema name: %w", err)
	}
	schema := "sofa_test_" + hex.EncodeToString(suffix)

	adminPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres for test schema: %w", err)
	}
	if _, err := adminPool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA "%s"`, schema)); err != nil {
		adminPool.Close()
		return nil, fmt.Errorf("create test schema %s: %w", schema, err)
	}

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		_, _ = adminPool.Exec(ctx, fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, schema))
		adminPool.Close()
		return nil, fmt.Errorf("parse postgres config for test schema: %w", err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		_, _ = adminPool.Exec(ctx, fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, schema))
		adminPool.Close()
		return nil, fmt.Errorf("connect postgres test schema: %w", err)
	}

	store, err := openPool(ctx, pool)
	if err != nil {
		_, _ = adminPool.Exec(ctx, fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, schema))
		adminPool.Close()
		return nil, err
	}
	store.testSchema = schema
	store.testAdminPool = adminPool
	return store, nil
}

func (s *Store) Close() {
	s.pool.Close()
	if s.testAdminPool != nil {
		_, _ = s.testAdminPool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, s.testSchema))
		s.testAdminPool.Close()
	}
}

func (s *Store) ResetForTest(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `TRUNCATE TABLE transition_decisions, app_settings, ticket_artifacts, stage_runs, tickets, projects, columns, boards, agent_profiles, deploy_targets, skill_libraries CASCADE`); err != nil {
		return fmt.Errorf("truncate tables: %w", err)
	}
	return s.ensureDefaultBoard(ctx)
}

func (s *Store) migrate(ctx context.Context) error {
	const createTable = `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`
	if _, err := s.pool.Exec(ctx, createTable); err != nil {
		return err
	}

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return err
	}

	var files []string
	for _, e := range entries {
		if !e.IsDir() {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)

	for _, name := range files {
		var exists bool
		err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = $1)`, name).Scan(&exists)
		if err != nil {
			return err
		}
		if exists {
			continue
		}

		sqlBytes, err := migrations.FS.ReadFile(name)
		if err != nil {
			return err
		}

		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

var defaultStages = []struct {
	stage board.Stage
	name  string
}{
	{board.StageDraft, "Draft"},
	{board.StageDesign, "Design"},
	{board.StageImplement, "Implement"},
	{board.StageTest, "Test"},
	{board.StageDeploy, "Deploy"},
	{board.StageDone, "Done"},
}

func (s *Store) ensureDefaultBoard(ctx context.Context) error {
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM boards`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var boardID string
	if err := tx.QueryRow(ctx, `INSERT INTO boards (name) VALUES ('SoFa') RETURNING id`).Scan(&boardID); err != nil {
		return err
	}

	for i, st := range defaultStages {
		_, err := tx.Exec(ctx,
			`INSERT INTO columns (board_id, stage_key, name, position) VALUES ($1, $2, $3, $4)`,
			boardID, string(st.stage), st.name, i,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) GetDefaultBoard(ctx context.Context, filter board.BoardFilter) (board.Board, error) {
	var b board.Board
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, created_at FROM boards ORDER BY created_at ASC LIMIT 1`,
	).Scan(&b.ID, &b.Name, &b.CreatedAt)
	if err != nil {
		return board.Board{}, fmt.Errorf("query board: %w", err)
	}

	colRows, err := s.pool.Query(ctx,
		`SELECT c.id, c.board_id, c.stage_key, c.name, c.position,
		        c.agent_profile_id, COALESCE(ap.name, ''), c.stage_prompt,
		        c.max_concurrency, c.timeout_seconds
		 FROM columns c
		 LEFT JOIN agent_profiles ap ON ap.id = c.agent_profile_id
		 WHERE c.board_id = $1
		 ORDER BY c.position ASC`,
		b.ID,
	)
	if err != nil {
		return board.Board{}, fmt.Errorf("query columns: %w", err)
	}
	defer colRows.Close()

	colIndex := make(map[string]int)
	for colRows.Next() {
		var c board.Column
		var stageKey string
		if err := colRows.Scan(
			&c.ID, &c.BoardID, &stageKey, &c.Name, &c.Position,
			&c.AgentProfileID, &c.AgentProfileName, &c.StagePrompt,
			&c.MaxConcurrency, &c.TimeoutSeconds,
		); err != nil {
			return board.Board{}, err
		}
		c.Stage = board.Stage(stageKey)
		c.Tickets = []board.Ticket{}
		colIndex[c.ID] = len(b.Columns)
		b.Columns = append(b.Columns, c)
	}
	if err := colRows.Err(); err != nil {
		return board.Board{}, err
	}

	var tagJSON []byte
	if filter.Tag != "" {
		tagJSON, err = json.Marshal([]string{filter.Tag})
		if err != nil {
			return board.Board{}, err
		}
	}

	tRows, err := s.pool.Query(ctx,
		`SELECT t.id, t.board_id, t.column_id, c.stage_key, t.title, t.description,
		        t.priority, t.tags, t.project_id, COALESCE(p.name, ''), t.repository, t.deploy_target_id, t.branch_name, t.pr_url, t.test_metrics,
		        t.execution_status, t.gate_needs_review, t.auto_reject_count, t.column_entered_at, t.archived_at, t.created_at, t.updated_at
		 FROM tickets t
		 JOIN columns c ON c.id = t.column_id
		 LEFT JOIN projects p ON p.id = t.project_id
		 WHERE t.board_id = $1
		   AND t.archived_at IS NULL
		   AND ($2 = '' OR t.repository = $2)
		   AND ($3::jsonb IS NULL OR t.tags @> $3::jsonb)
		   AND ($4 = '' OR t.priority = $4)
		   AND ($5 = '' OR t.execution_status = $5)
		   AND ($6 = '' OR t.project_id::text = $6)
		 ORDER BY
		   CASE t.priority WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END ASC,
		   t.column_entered_at ASC`,
		b.ID, filter.Repository, tagJSON, string(filter.Priority), string(filter.Status), filter.ProjectID,
	)
	if err != nil {
		return board.Board{}, fmt.Errorf("query tickets: %w", err)
	}
	defer tRows.Close()

	for tRows.Next() {
		t, err := scanTicketRow(tRows)
		if err != nil {
			return board.Board{}, err
		}
		if idx, ok := colIndex[t.ColumnID]; ok {
			b.Columns[idx].Tickets = append(b.Columns[idx].Tickets, t)
		}
	}
	if err := tRows.Err(); err != nil {
		return board.Board{}, err
	}

	return b, nil
}

func scanTicketRow(row pgx.Row) (board.Ticket, error) {
	var t board.Ticket
	var stageKey, priority, status string
	var tagsRaw, metricsRaw []byte
	err := row.Scan(
		&t.ID, &t.BoardID, &t.ColumnID, &stageKey, &t.Title, &t.Description,
		&priority, &tagsRaw, &t.ProjectID, &t.ProjectName, &t.Repository, &t.DeployTargetID, &t.BranchName, &t.PRURL, &metricsRaw,
		&status, &t.GateNeedsReview, &t.AutoRejectCount, &t.ColumnEnteredAt, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return board.Ticket{}, err
	}
	t.Stage = board.Stage(stageKey)
	t.Priority = board.Priority(priority)
	t.ExecutionStatus = board.ExecutionStatus(status)
	if err := json.Unmarshal(tagsRaw, &t.Tags); err != nil || t.Tags == nil {
		t.Tags = []string{}
	}
	if len(metricsRaw) > 0 && string(metricsRaw) != "null" {
		var m board.TestMetrics
		if err := json.Unmarshal(metricsRaw, &m); err == nil {
			t.TestMetrics = &m
		}
	}
	return t, nil
}

func (s *Store) CreateTicket(ctx context.Context, in board.CreateTicketInput) (board.Ticket, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.Ticket{}, err
	}

	var boardID, draftColID string
	err := s.pool.QueryRow(ctx,
		`SELECT c.board_id, c.id
		 FROM columns c
		 JOIN boards b ON b.id = c.board_id
		 WHERE c.stage_key = 'draft'
		 ORDER BY b.created_at ASC
		 LIMIT 1`,
	).Scan(&boardID, &draftColID)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("find draft column: %w", err)
	}

	var projectID *string
	if in.ProjectID != nil && *in.ProjectID != "" {
		proj, err := s.GetProject(ctx, *in.ProjectID)
		if err != nil {
			return board.Ticket{}, err
		}
		projectID = &proj.ID
		if in.Repository == "" && proj.Repository != "" {
			in.Repository = proj.Repository
		}
		if (in.DeployTargetID == nil || *in.DeployTargetID == "") && proj.DefaultDeployTargetID != nil {
			in.DeployTargetID = proj.DefaultDeployTargetID
		}
	}

	tagsRaw, err := json.Marshal(in.Tags)
	if err != nil {
		return board.Ticket{}, err
	}

	var deployTargetID *string
	if in.DeployTargetID != nil && *in.DeployTargetID != "" {
		deployTargetID = in.DeployTargetID
	}

	var newID string
	err = s.pool.QueryRow(ctx,
		`INSERT INTO tickets (board_id, column_id, title, description, priority, tags, project_id, repository, deploy_target_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 RETURNING id`,
		boardID, draftColID, in.Title, in.Description, string(in.Priority), tagsRaw, projectID, in.Repository, deployTargetID,
	).Scan(&newID)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("insert ticket: %w", err)
	}

	return s.GetTicket(ctx, newID)
}

func (s *Store) GetTicket(ctx context.Context, id string) (board.Ticket, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT t.id, t.board_id, t.column_id, c.stage_key, t.title, t.description,
		        t.priority, t.tags, t.project_id, COALESCE(p.name, ''), t.repository, t.deploy_target_id, t.branch_name, t.pr_url, t.test_metrics,
		        t.execution_status, t.gate_needs_review, t.auto_reject_count, t.column_entered_at, t.archived_at, t.created_at, t.updated_at
		 FROM tickets t
		 JOIN columns c ON c.id = t.column_id
		 LEFT JOIN projects p ON p.id = t.project_id
		 WHERE t.id = $1`,
		id,
	)
	t, err := scanTicketRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.Ticket{}, board.ErrNotFound
		}
		return board.Ticket{}, fmt.Errorf("get ticket: %w", err)
	}
	return t, nil
}

func (s *Store) UpdateTicket(ctx context.Context, id string, in board.UpdateTicketInput) (board.Ticket, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.Ticket{}, err
	}

	cur, err := s.GetTicket(ctx, id)
	if err != nil {
		return board.Ticket{}, err
	}
	if cur.ArchivedAt != nil {
		return board.Ticket{}, board.ErrArchived
	}

	if in.Title != nil {
		cur.Title = *in.Title
	}
	if in.Description != nil {
		cur.Description = *in.Description
	}
	if in.Priority != nil {
		cur.Priority = *in.Priority
	}
	if in.Tags != nil {
		cur.Tags = *in.Tags
	}
	if in.ClearProject {
		cur.ProjectID = nil
		if in.Repository == nil {
			cur.Repository = ""
		}
	} else if in.ProjectID != nil {
		if *in.ProjectID == "" {
			cur.ProjectID = nil
			if in.Repository == nil {
				cur.Repository = ""
			}
		} else {
			proj, err := s.GetProject(ctx, *in.ProjectID)
			if err != nil {
				return board.Ticket{}, err
			}
			cur.ProjectID = &proj.ID
			if in.Repository == nil {
				cur.Repository = proj.Repository
			}
		}
	}
	if in.Repository != nil {
		cur.Repository = *in.Repository
	}
	if in.ClearDeploy {
		cur.DeployTargetID = nil
	} else if in.DeployTargetID != nil {
		if *in.DeployTargetID == "" {
			cur.DeployTargetID = nil
		} else {
			cur.DeployTargetID = in.DeployTargetID
		}
	}

	tagsRaw, err := json.Marshal(cur.Tags)
	if err != nil {
		return board.Ticket{}, err
	}

	_, err = s.pool.Exec(ctx,
		`UPDATE tickets
		 SET title = $2, description = $3, priority = $4, tags = $5, project_id = $6, repository = $7, deploy_target_id = $8, updated_at = now()
		 WHERE id = $1`,
		id, cur.Title, cur.Description, string(cur.Priority), tagsRaw, cur.ProjectID, cur.Repository, cur.DeployTargetID,
	)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("update ticket: %w", err)
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) MoveTicket(ctx context.Context, id string, targetStage board.Stage) (board.Ticket, error) {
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

	_, err = s.pool.Exec(ctx,
		`UPDATE tickets
		 SET column_id = $2, column_entered_at = now(), execution_status = 'idle',
		     gate_needs_review = FALSE, auto_reject_count = 0, updated_at = now()
		 WHERE id = $1`,
		id, targetColID,
	)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("move ticket: %w", err)
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) ArchiveTicket(ctx context.Context, id string) (board.Ticket, error) {
	cur, err := s.GetTicket(ctx, id)
	if err != nil {
		return board.Ticket{}, err
	}
	if cur.ArchivedAt != nil {
		return board.Ticket{}, board.ErrArchived
	}

	_, err = s.pool.Exec(ctx,
		`UPDATE tickets SET archived_at = now(), updated_at = now() WHERE id = $1`,
		id,
	)
	if err != nil {
		return board.Ticket{}, fmt.Errorf("archive ticket: %w", err)
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) ListArchivedTickets(ctx context.Context) ([]board.Ticket, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT t.id, t.board_id, t.column_id, c.stage_key, t.title, t.description,
		        t.priority, t.tags, t.project_id, COALESCE(p.name, ''), t.repository, t.deploy_target_id, t.branch_name, t.pr_url, t.test_metrics,
		        t.execution_status, t.gate_needs_review, t.auto_reject_count, t.column_entered_at, t.archived_at, t.created_at, t.updated_at
		 FROM tickets t
		 JOIN columns c ON c.id = t.column_id
		 LEFT JOIN projects p ON p.id = t.project_id
		 WHERE t.archived_at IS NOT NULL
		 ORDER BY t.archived_at DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("query archived tickets: %w", err)
	}
	defer rows.Close()

	out := []board.Ticket{}
	for rows.Next() {
		t, err := scanTicketRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
