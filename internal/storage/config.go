package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/skills"
	"github.com/jackc/pgx/v5"
)

func (s *Store) CreateSkillLibrary(ctx context.Context, label, path string) (skills.Library, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return skills.Library{}, board.ErrInvalidInput
	}
	label = strings.TrimSpace(label)
	var lib skills.Library
	err := s.pool.QueryRow(ctx,
		`INSERT INTO skill_libraries (label, path) VALUES ($1, $2) RETURNING id, label, path`,
		label, path,
	).Scan(&lib.ID, &lib.Label, &lib.Path)
	if err != nil {
		return skills.Library{}, fmt.Errorf("insert skill library: %w", err)
	}
	return lib, nil
}

func (s *Store) ListSkillLibraries(ctx context.Context) ([]skills.Library, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, label, path FROM skill_libraries ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("list skill libraries: %w", err)
	}
	defer rows.Close()

	out := []skills.Library{}
	for rows.Next() {
		var lib skills.Library
		if err := rows.Scan(&lib.ID, &lib.Label, &lib.Path); err != nil {
			return nil, err
		}
		out = append(out, lib)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSkillLibrary(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM skill_libraries WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete skill library: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return board.ErrNotFound
	}
	return nil
}

func scanAgentProfile(row pgx.Row) (board.AgentProfile, error) {
	var p board.AgentProfile
	var skillsRaw, secretsRaw []byte
	err := row.Scan(
		&p.ID, &p.Name, &p.RunnerType, &p.Provider, &p.Model, &p.BaseURL,
		&p.APIKeySecretName, &p.ThinkingLevel, &p.TokenBudget, &p.SystemPrompt,
		&skillsRaw, &secretsRaw, &p.DeployTargetID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.AgentProfile{}, board.ErrNotFound
		}
		return board.AgentProfile{}, err
	}
	if err := json.Unmarshal(skillsRaw, &p.SelectedSkills); err != nil || p.SelectedSkills == nil {
		p.SelectedSkills = []string{}
	}
	if err := json.Unmarshal(secretsRaw, &p.AllowedSecrets); err != nil || p.AllowedSecrets == nil {
		p.AllowedSecrets = []string{}
	}
	return p, nil
}

func (s *Store) CreateAgentProfile(ctx context.Context, in board.AgentProfileInput) (board.AgentProfile, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.AgentProfile{}, err
	}
	skillsRaw, _ := json.Marshal(in.SelectedSkills)
	secretsRaw, _ := json.Marshal(in.AllowedSecrets)
	row := s.pool.QueryRow(ctx,
		`INSERT INTO agent_profiles
		 (name, runner_type, provider, model, base_url, api_key_secret_name, thinking_level, token_budget, system_prompt, selected_skills, allowed_secrets, deploy_target_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 RETURNING id, name, runner_type, provider, model, base_url, api_key_secret_name, thinking_level, token_budget, system_prompt, selected_skills, allowed_secrets, deploy_target_id, created_at, updated_at`,
		in.Name, in.RunnerType, in.Provider, in.Model, in.BaseURL, in.APIKeySecretName,
		in.ThinkingLevel, in.TokenBudget, in.SystemPrompt, skillsRaw, secretsRaw, in.DeployTargetID,
	)
	return scanAgentProfile(row)
}

func (s *Store) ListAgentProfiles(ctx context.Context) ([]board.AgentProfile, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, runner_type, provider, model, base_url, api_key_secret_name, thinking_level, token_budget, system_prompt, selected_skills, allowed_secrets, deploy_target_id, created_at, updated_at
		 FROM agent_profiles ORDER BY name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list agent profiles: %w", err)
	}
	defer rows.Close()

	out := []board.AgentProfile{}
	for rows.Next() {
		p, err := scanAgentProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetAgentProfile(ctx context.Context, id string) (board.AgentProfile, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, name, runner_type, provider, model, base_url, api_key_secret_name, thinking_level, token_budget, system_prompt, selected_skills, allowed_secrets, deploy_target_id, created_at, updated_at
		 FROM agent_profiles WHERE id = $1`,
		id,
	)
	return scanAgentProfile(row)
}

func (s *Store) UpdateAgentProfile(ctx context.Context, id string, in board.UpdateAgentProfileInput) (board.AgentProfile, error) {
	cur, err := s.GetAgentProfile(ctx, id)
	if err != nil {
		return board.AgentProfile{}, err
	}
	merged := board.AgentProfileInput{
		Name:             cur.Name,
		RunnerType:       cur.RunnerType,
		Provider:         cur.Provider,
		Model:            cur.Model,
		BaseURL:          cur.BaseURL,
		APIKeySecretName: cur.APIKeySecretName,
		ThinkingLevel:    cur.ThinkingLevel,
		TokenBudget:      cur.TokenBudget,
		SystemPrompt:     cur.SystemPrompt,
		SelectedSkills:   cur.SelectedSkills,
		AllowedSecrets:   cur.AllowedSecrets,
		DeployTargetID:   cur.DeployTargetID,
	}
	if in.Name != nil {
		merged.Name = *in.Name
	}
	if in.RunnerType != nil {
		merged.RunnerType = *in.RunnerType
	}
	if in.Provider != nil {
		merged.Provider = *in.Provider
	}
	if in.Model != nil {
		merged.Model = *in.Model
	}
	if in.BaseURL != nil {
		merged.BaseURL = *in.BaseURL
	}
	if in.APIKeySecretName != nil {
		merged.APIKeySecretName = *in.APIKeySecretName
	}
	if in.ThinkingLevel != nil {
		merged.ThinkingLevel = *in.ThinkingLevel
	}
	if in.TokenBudget != nil {
		merged.TokenBudget = *in.TokenBudget
	}
	if in.SystemPrompt != nil {
		merged.SystemPrompt = *in.SystemPrompt
	}
	if in.SelectedSkills != nil {
		merged.SelectedSkills = *in.SelectedSkills
	}
	if in.AllowedSecrets != nil {
		merged.AllowedSecrets = *in.AllowedSecrets
	}
	if in.ClearDeployTarget {
		merged.DeployTargetID = nil
	} else if in.DeployTargetID != nil {
		if strings.TrimSpace(*in.DeployTargetID) == "" {
			merged.DeployTargetID = nil
		} else {
			trimmed := strings.TrimSpace(*in.DeployTargetID)
			merged.DeployTargetID = &trimmed
		}
	}
	if err := merged.NormalizeAndValidate(); err != nil {
		return board.AgentProfile{}, err
	}

	skillsRaw, _ := json.Marshal(merged.SelectedSkills)
	secretsRaw, _ := json.Marshal(merged.AllowedSecrets)
	row := s.pool.QueryRow(ctx,
		`UPDATE agent_profiles
		 SET name = $2, runner_type = $3, provider = $4, model = $5, base_url = $6,
		     api_key_secret_name = $7, thinking_level = $8, token_budget = $9,
		     system_prompt = $10, selected_skills = $11, allowed_secrets = $12, deploy_target_id = $13, updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, runner_type, provider, model, base_url, api_key_secret_name, thinking_level, token_budget, system_prompt, selected_skills, allowed_secrets, deploy_target_id, created_at, updated_at`,
		id, merged.Name, merged.RunnerType, merged.Provider, merged.Model, merged.BaseURL,
		merged.APIKeySecretName, merged.ThinkingLevel, merged.TokenBudget, merged.SystemPrompt,
		skillsRaw, secretsRaw, merged.DeployTargetID,
	)
	return scanAgentProfile(row)
}

func (s *Store) DeleteAgentProfile(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM agent_profiles WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete agent profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return board.ErrNotFound
	}
	return nil
}

func scanDeployTarget(row pgx.Row) (board.DeployTarget, error) {
	var dt board.DeployTarget
	var targetTypeStr string
	var cfgRaw, secretsRaw []byte
	err := row.Scan(
		&dt.ID, &dt.Name, &targetTypeStr, &cfgRaw, &dt.Instructions,
		&dt.RequireConfirmation, &secretsRaw, &dt.DefaultRepository,
		&dt.CreatedAt, &dt.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return board.DeployTarget{}, board.ErrNotFound
		}
		return board.DeployTarget{}, err
	}
	dt.TargetType = board.DeployTargetType(targetTypeStr)
	if err := json.Unmarshal(cfgRaw, &dt.Config); err != nil || dt.Config == nil {
		dt.Config = map[string]any{}
	}
	if err := json.Unmarshal(secretsRaw, &dt.AllowedSecrets); err != nil || dt.AllowedSecrets == nil {
		dt.AllowedSecrets = []string{}
	}
	return dt, nil
}

func (s *Store) CreateDeployTarget(ctx context.Context, in board.DeployTargetInput) (board.DeployTarget, error) {
	if err := in.NormalizeAndValidate(); err != nil {
		return board.DeployTarget{}, err
	}
	reqConfirm := true
	if in.RequireConfirmation != nil {
		reqConfirm = *in.RequireConfirmation
	}
	cfgRaw, _ := json.Marshal(in.Config)
	secretsRaw, _ := json.Marshal(in.AllowedSecrets)
	row := s.pool.QueryRow(ctx,
		`INSERT INTO deploy_targets
		 (name, target_type, config, instructions, require_confirmation, allowed_secrets, default_repository)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id, name, target_type, config, instructions, require_confirmation, allowed_secrets, default_repository, created_at, updated_at`,
		in.Name, string(in.TargetType), cfgRaw, in.Instructions, reqConfirm, secretsRaw, in.DefaultRepository,
	)
	return scanDeployTarget(row)
}

func (s *Store) UpdateDeployTarget(ctx context.Context, id string, in board.UpdateDeployTargetInput) (board.DeployTarget, error) {
	cur, err := s.GetDeployTarget(ctx, id)
	if err != nil {
		return board.DeployTarget{}, err
	}
	reqConfirm := cur.RequireConfirmation
	merged := board.DeployTargetInput{
		Name:                cur.Name,
		TargetType:          cur.TargetType,
		Config:              cur.Config,
		Instructions:        cur.Instructions,
		RequireConfirmation: &reqConfirm,
		AllowedSecrets:      cur.AllowedSecrets,
		DefaultRepository:   cur.DefaultRepository,
	}
	if in.Name != nil {
		merged.Name = *in.Name
	}
	if in.TargetType != nil {
		merged.TargetType = *in.TargetType
	}
	if in.Config != nil {
		merged.Config = *in.Config
	}
	if in.Instructions != nil {
		merged.Instructions = *in.Instructions
	}
	if in.RequireConfirmation != nil {
		reqConfirm = *in.RequireConfirmation
		merged.RequireConfirmation = &reqConfirm
	}
	if in.AllowedSecrets != nil {
		merged.AllowedSecrets = *in.AllowedSecrets
	}
	if in.DefaultRepository != nil {
		merged.DefaultRepository = *in.DefaultRepository
	}
	if err := merged.NormalizeAndValidate(); err != nil {
		return board.DeployTarget{}, err
	}
	cfgRaw, _ := json.Marshal(merged.Config)
	secretsRaw, _ := json.Marshal(merged.AllowedSecrets)
	row := s.pool.QueryRow(ctx,
		`UPDATE deploy_targets
		 SET name = $2, target_type = $3, config = $4, instructions = $5,
		     require_confirmation = $6, allowed_secrets = $7, default_repository = $8, updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, target_type, config, instructions, require_confirmation, allowed_secrets, default_repository, created_at, updated_at`,
		id, merged.Name, string(merged.TargetType), cfgRaw, merged.Instructions,
		*merged.RequireConfirmation, secretsRaw, merged.DefaultRepository,
	)
	return scanDeployTarget(row)
}

func (s *Store) ListDeployTargets(ctx context.Context) ([]board.DeployTarget, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, target_type, config, instructions, require_confirmation, allowed_secrets, default_repository, created_at, updated_at
		 FROM deploy_targets ORDER BY name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list deploy targets: %w", err)
	}
	defer rows.Close()

	out := []board.DeployTarget{}
	for rows.Next() {
		dt, err := scanDeployTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dt)
	}
	return out, rows.Err()
}

func (s *Store) DeleteDeployTarget(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM deploy_targets WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete deploy target: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return board.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateColumn(ctx context.Context, id string, in board.UpdateColumnInput) (board.Column, error) {
	cur, err := s.GetColumnByID(ctx, id)
	if err != nil {
		return board.Column{}, err
	}

	if in.ClearProfile {
		cur.AgentProfileID = nil
	} else if in.AgentProfileID != nil {
		if strings.TrimSpace(*in.AgentProfileID) == "" {
			cur.AgentProfileID = nil
		} else {
			cur.AgentProfileID = in.AgentProfileID
		}
	}
	if in.StagePrompt != nil {
		cur.StagePrompt = *in.StagePrompt
	}
	if in.MaxConcurrency != nil {
		if *in.MaxConcurrency < 1 {
			return board.Column{}, board.ErrInvalidInput
		}
		cur.MaxConcurrency = *in.MaxConcurrency
	}
	if in.TimeoutSeconds != nil {
		if *in.TimeoutSeconds < 30 {
			return board.Column{}, board.ErrInvalidInput
		}
		cur.TimeoutSeconds = *in.TimeoutSeconds
	}

	_, err = s.pool.Exec(ctx,
		`UPDATE columns
		 SET agent_profile_id = $2, stage_prompt = $3, max_concurrency = $4, timeout_seconds = $5
		 WHERE id = $1`,
		id, cur.AgentProfileID, cur.StagePrompt, cur.MaxConcurrency, cur.TimeoutSeconds,
	)
	if err != nil {
		return board.Column{}, fmt.Errorf("update column: %w", err)
	}

	return s.GetColumnByID(ctx, id)
}
