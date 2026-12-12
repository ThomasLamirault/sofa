package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func scanProject(row pgx.Row) (board.Project, error) {
	var p board.Project
	var varsRaw, gatesRaw, deploymentRaw []byte
	err := row.Scan(
		&p.ID, &p.Name, &p.Description, &p.Repository, &p.DefaultDeployTargetID,
		&deploymentRaw, &varsRaw, &gatesRaw, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.Project{}, board.ErrNotFound
		}
		return board.Project{}, err
	}
	if len(deploymentRaw) > 0 && string(deploymentRaw) != "null" {
		var config board.ProjectDeploymentConfig
		if err := json.Unmarshal(deploymentRaw, &config); err == nil {
			p.DeploymentConfig = &config
		}
	}
	if err := json.Unmarshal(varsRaw, &p.VariableNames); err != nil || p.VariableNames == nil {
		p.VariableNames = []string{}
	}
	if err := json.Unmarshal(gatesRaw, &p.TransitionGates); err != nil || p.TransitionGates == nil {
		p.TransitionGates = map[board.Stage]board.TransitionGate{}
	}
	return p, nil
}

func (s *Store) CreateProject(ctx context.Context, in board.ProjectInput) (board.Project, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.Project{}, err
	}
	if err := s.validateTransitionGateDeployTargets(ctx, in.TransitionGates); err != nil {
		return board.Project{}, err
	}
	gatesRaw, _ := json.Marshal(in.TransitionGates)
	row := s.pool.QueryRow(ctx,
		`INSERT INTO projects (name, description, repository, deployment_config, transition_gates)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at`,
		in.Name, in.Description, in.Repository, in.DeploymentConfig, gatesRaw,
	)
	return scanProject(row)
}

func (s *Store) ListProjects(ctx context.Context) ([]board.Project, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at
		 FROM projects ORDER BY name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	out := []board.Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProject(ctx context.Context, id string) (board.Project, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at
		 FROM projects WHERE id = $1`,
		id,
	)
	return scanProject(row)
}

func (s *Store) UpdateProject(ctx context.Context, id string, in board.UpdateProjectInput) (board.Project, error) {
	cur, err := s.GetProject(ctx, id)
	if err != nil {
		return board.Project{}, err
	}
	merged := board.ProjectInput{
		Name:             cur.Name,
		Description:      cur.Description,
		Repository:       cur.Repository,
		DeploymentConfig: cur.DeploymentConfig,
		TransitionGates:  cur.TransitionGates,
	}
	if in.Name != nil {
		merged.Name = *in.Name
	}
	if in.Description != nil {
		merged.Description = *in.Description
	}
	if in.Repository != nil {
		merged.Repository = *in.Repository
	}
	if in.ClearDeployment {
		merged.DeploymentConfig = nil
	} else if in.DeploymentConfig != nil {
		merged.DeploymentConfig = in.DeploymentConfig
	}
	if in.TransitionGates != nil {
		merged.TransitionGates = *in.TransitionGates
	}
	if err := merged.NormalizeAndValidate(); err != nil {
		return board.Project{}, err
	}
	if err := s.validateTransitionGateDeployTargets(ctx, merged.TransitionGates); err != nil {
		return board.Project{}, err
	}
	gatesRaw, _ := json.Marshal(merged.TransitionGates)
	row := s.pool.QueryRow(ctx,
		`UPDATE projects
		 SET name = $2, description = $3, repository = $4, deployment_config = $5, transition_gates = $6, updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at`,
		id, merged.Name, merged.Description, merged.Repository, merged.DeploymentConfig, gatesRaw,
	)
	return scanProject(row)
}

func (s *Store) validateTransitionGateDeployTargets(ctx context.Context, gates map[board.Stage]board.TransitionGate) error {
	gate := gates[board.StageTest]
	if gate.DeployTargetID == nil {
		return nil
	}
	if _, err := s.GetDeployTarget(ctx, *gate.DeployTargetID); err != nil {
		if errors.Is(err, board.ErrNotFound) {
			return board.ErrInvalidInput
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "22P02" {
			return board.ErrInvalidInput
		}
		return err
	}
	return nil
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM projects WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return board.ErrNotFound
	}
	return nil
}

func (s *Store) AddProjectVariableName(ctx context.Context, projectID, name string) (board.Project, error) {
	cur, err := s.GetProject(ctx, projectID)
	if err != nil {
		return board.Project{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return board.Project{}, board.ErrInvalidInput
	}
	exists := false
	for _, existing := range cur.VariableNames {
		if existing == name {
			exists = true
			break
		}
	}
	if !exists {
		cur.VariableNames = append(cur.VariableNames, name)
		sort.Strings(cur.VariableNames)
	}
	raw, _ := json.Marshal(cur.VariableNames)
	row := s.pool.QueryRow(ctx,
		`UPDATE projects SET variable_names = $2, updated_at = now() WHERE id = $1
		 RETURNING id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at`,
		projectID, raw,
	)
	return scanProject(row)
}

func (s *Store) RemoveProjectVariableName(ctx context.Context, projectID, name string) (board.Project, error) {
	cur, err := s.GetProject(ctx, projectID)
	if err != nil {
		return board.Project{}, err
	}
	filtered := make([]string, 0, len(cur.VariableNames))
	for _, existing := range cur.VariableNames {
		if existing != name {
			filtered = append(filtered, existing)
		}
	}
	raw, _ := json.Marshal(filtered)
	row := s.pool.QueryRow(ctx,
		`UPDATE projects SET variable_names = $2, updated_at = now() WHERE id = $1
		 RETURNING id, name, description, repository, default_deploy_target_id, deployment_config, variable_names, transition_gates, created_at, updated_at`,
		projectID, raw,
	)
	return scanProject(row)
}
