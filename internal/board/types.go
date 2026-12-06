package board

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	ErrArchived     = errors.New("ticket is archived")
)

type Stage string

const (
	StageDraft     Stage = "draft"
	StageDesign    Stage = "design"
	StageImplement Stage = "implement"
	StageTest      Stage = "test"
	StageDeploy    Stage = "deploy"
	StageDone      Stage = "done"
)

func (s Stage) Valid() bool {
	switch s {
	case StageDraft, StageDesign, StageImplement, StageTest, StageDeploy, StageDone:
		return true
	default:
		return false
	}
}

func NextStage(from Stage) (Stage, bool) {
	switch from {
	case StageDesign:
		return StageImplement, true
	case StageImplement:
		return StageTest, true
	case StageTest:
		return StageDeploy, true
	case StageDeploy:
		return StageDone, true
	default:
		return "", false
	}
}

func IsGateableStage(s Stage) bool {
	_, ok := NextStage(s)
	return ok
}

type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityMedium Priority = "medium"
	PriorityLow    Priority = "low"
)

func (p Priority) Valid() bool {
	switch p {
	case PriorityHigh, PriorityMedium, PriorityLow:
		return true
	default:
		return false
	}
}

type CreateTicketInput struct {
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Priority       Priority `json:"priority"`
	Tags           []string `json:"tags"`
	ProjectID      *string  `json:"project_id"`
	Repository     string   `json:"repository"`
	DeployTargetID *string  `json:"deploy_target_id"`
}

type UpdateTicketInput struct {
	Title          *string   `json:"title"`
	Description    *string   `json:"description"`
	Priority       *Priority `json:"priority"`
	Tags           *[]string `json:"tags"`
	ProjectID      *string   `json:"project_id"`
	ClearProject   bool      `json:"clear_project"`
	Repository     *string   `json:"repository"`
	DeployTargetID *string   `json:"deploy_target_id"`
	ClearDeploy    bool      `json:"clear_deploy_target"`
}

func (in *UpdateTicketInput) NormalizeAndValidate() error {
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" {
			return ErrInvalidInput
		}
		*in.Title = trimmed
	}
	if in.Priority != nil && !in.Priority.Valid() {
		return ErrInvalidInput
	}
	if in.Tags != nil {
		norm := normalizeTags(*in.Tags)
		*in.Tags = norm
	}
	if in.Repository != nil {
		trimmed := strings.TrimSpace(*in.Repository)
		*in.Repository = trimmed
	}
	return nil
}

func (in *CreateTicketInput) NormalizeAndValidate() error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return ErrInvalidInput
	}
	if in.Priority == "" {
		in.Priority = PriorityMedium
	}
	if !in.Priority.Valid() {
		return ErrInvalidInput
	}
	in.Tags = normalizeTags(in.Tags)
	in.Repository = strings.TrimSpace(in.Repository)
	return nil
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

type ExecutionStatus string

const (
	StatusIdle         ExecutionStatus = "idle"
	StatusQueued       ExecutionStatus = "queued"
	StatusRunning      ExecutionStatus = "running"
	StatusWaitingInput ExecutionStatus = "waiting_input"
	StatusReady        ExecutionStatus = "ready"
	StatusFailed       ExecutionStatus = "failed"
	StatusCancelled    ExecutionStatus = "cancelled"
)

type BoardFilter struct {
	ProjectID  string
	Repository string
	Tag        string
	Priority   Priority
	Status     ExecutionStatus
}

type Board struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Columns   []Column  `json:"columns"`
	CreatedAt time.Time `json:"created_at"`
}

type Column struct {
	ID               string   `json:"id"`
	BoardID          string   `json:"board_id"`
	Stage            Stage    `json:"stage"`
	Name             string   `json:"name"`
	Position         int      `json:"position"`
	AgentProfileID   *string  `json:"agent_profile_id,omitempty"`
	AgentProfileName string   `json:"agent_profile_name,omitempty"`
	StagePrompt      string   `json:"stage_prompt"`
	MaxConcurrency   int      `json:"max_concurrency"`
	TimeoutSeconds   int      `json:"timeout_seconds"`
	Tickets          []Ticket `json:"tickets"`
}

type UpdateColumnInput struct {
	AgentProfileID *string `json:"agent_profile_id"`
	ClearProfile   bool    `json:"clear_profile"`
	StagePrompt    *string `json:"stage_prompt"`
	MaxConcurrency *int    `json:"max_concurrency"`
	TimeoutSeconds *int    `json:"timeout_seconds"`
}

type AgentProfile struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	RunnerType       string    `json:"runner_type"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	BaseURL          string    `json:"base_url"`
	APIKeySecretName string    `json:"api_key_secret_name"`
	ThinkingLevel    string    `json:"thinking_level"`
	TokenBudget      int       `json:"token_budget"`
	SystemPrompt     string    `json:"system_prompt"`
	SelectedSkills   []string  `json:"selected_skills"`
	AllowedSecrets   []string  `json:"allowed_secrets"`
	DeployTargetID   *string   `json:"deploy_target_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type AgentProfileInput struct {
	Name             string   `json:"name"`
	RunnerType       string   `json:"runner_type"`
	Provider         string   `json:"provider"`
	Model            string   `json:"model"`
	BaseURL          string   `json:"base_url"`
	APIKeySecretName string   `json:"api_key_secret_name"`
	ThinkingLevel    string   `json:"thinking_level"`
	TokenBudget      int      `json:"token_budget"`
	SystemPrompt     string   `json:"system_prompt"`
	SelectedSkills   []string `json:"selected_skills"`
	AllowedSecrets   []string `json:"allowed_secrets"`
	DeployTargetID   *string  `json:"deploy_target_id"`
}

func (in *AgentProfileInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Provider = strings.TrimSpace(in.Provider)
	in.Model = strings.TrimSpace(in.Model)
	in.RunnerType = strings.TrimSpace(in.RunnerType)
	if in.RunnerType == "" {
		in.RunnerType = "pi"
	}
	if in.Name == "" || in.Provider == "" || in.Model == "" || in.TokenBudget < 0 {
		return ErrInvalidInput
	}
	in.SelectedSkills = normalizeTags(in.SelectedSkills)
	in.AllowedSecrets = normalizeTags(in.AllowedSecrets)
	if in.DeployTargetID != nil {
		trimmed := strings.TrimSpace(*in.DeployTargetID)
		if trimmed == "" {
			in.DeployTargetID = nil
		} else {
			in.DeployTargetID = &trimmed
		}
	}
	return nil
}

type UpdateAgentProfileInput struct {
	Name              *string   `json:"name"`
	RunnerType        *string   `json:"runner_type"`
	Provider          *string   `json:"provider"`
	Model             *string   `json:"model"`
	BaseURL           *string   `json:"base_url"`
	APIKeySecretName  *string   `json:"api_key_secret_name"`
	ThinkingLevel     *string   `json:"thinking_level"`
	TokenBudget       *int      `json:"token_budget"`
	SystemPrompt      *string   `json:"system_prompt"`
	SelectedSkills    *[]string `json:"selected_skills"`
	AllowedSecrets    *[]string `json:"allowed_secrets"`
	DeployTargetID    *string   `json:"deploy_target_id"`
	ClearDeployTarget bool      `json:"clear_deploy_target"`
}

type DeployTargetType string

const (
	DeployTargetSSH        DeployTargetType = "ssh"
	DeployTargetLightsail  DeployTargetType = "lightsail"
	DeployTargetDockerHost DeployTargetType = "docker-host"
	DeployTargetCustom     DeployTargetType = "custom"
)

func (t DeployTargetType) Valid() bool {
	switch t {
	case DeployTargetSSH, DeployTargetLightsail, DeployTargetDockerHost, DeployTargetCustom:
		return true
	default:
		return false
	}
}

type DeployTarget struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation bool             `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
	DefaultRepository   string           `json:"default_repository"`
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
}

type DeployTargetInput struct {
	Name                string           `json:"name"`
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation *bool            `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
	DefaultRepository   string           `json:"default_repository"`
}

func (in *DeployTargetInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.TargetType = DeployTargetType(strings.TrimSpace(string(in.TargetType)))
	if !in.TargetType.Valid() || in.Name == "" {
		return ErrInvalidInput
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	in.AllowedSecrets = normalizeTags(in.AllowedSecrets)
	in.DefaultRepository = strings.TrimSpace(in.DefaultRepository)
	return nil
}

type UpdateDeployTargetInput struct {
	Name                *string           `json:"name"`
	TargetType          *DeployTargetType `json:"target_type"`
	Config              *map[string]any   `json:"config"`
	Instructions        *string           `json:"instructions"`
	RequireConfirmation *bool             `json:"require_confirmation"`
	AllowedSecrets      *[]string         `json:"allowed_secrets"`
	DefaultRepository   *string           `json:"default_repository"`
}

type AppSettings struct {
	RepositoriesRoot string `json:"repositories_root"`
}

type TransitionGateMode string

const (
	GateModeHuman        TransitionGateMode = "human"
	GateModeLaya         TransitionGateMode = "laya"
	GateModeAgentProfile TransitionGateMode = "agent_profile"
)

func (m TransitionGateMode) Valid() bool {
	switch m {
	case GateModeHuman, GateModeLaya, GateModeAgentProfile:
		return true
	default:
		return false
	}
}

type GateVerdict string

const (
	VerdictAdvance  GateVerdict = "advance"
	VerdictReject   GateVerdict = "reject"
	VerdictEscalate GateVerdict = "escalate"
)

const (
	DefaultGateConfidenceThreshold = 0.75
	DefaultMaxAutoRejects          = 3
)

type TransitionGate struct {
	Mode                TransitionGateMode `json:"mode"`
	AgentProfileID      *string            `json:"agent_profile_id,omitempty"`
	FallbackStage       Stage              `json:"fallback_stage"`
	ConfidenceThreshold float64            `json:"confidence_threshold"`
	Criteria            string             `json:"criteria"`
}

func NormalizeTransitionGates(in map[Stage]TransitionGate) (map[Stage]TransitionGate, error) {
	out := make(map[Stage]TransitionGate)
	for st, g := range in {
		if !IsGateableStage(st) {
			return nil, ErrInvalidInput
		}
		if g.Mode == "" {
			g.Mode = GateModeHuman
		}
		if !g.Mode.Valid() {
			return nil, ErrInvalidInput
		}
		if g.FallbackStage == "" {
			g.FallbackStage = StageDraft
		}
		if !g.FallbackStage.Valid() || g.FallbackStage == StageDone {
			return nil, ErrInvalidInput
		}
		if g.ConfidenceThreshold <= 0 {
			g.ConfidenceThreshold = DefaultGateConfidenceThreshold
		}
		if g.ConfidenceThreshold > 1 {
			return nil, ErrInvalidInput
		}
		g.Criteria = strings.TrimSpace(g.Criteria)
		if g.Mode != GateModeAgentProfile {
			g.AgentProfileID = nil
		} else if g.AgentProfileID == nil || strings.TrimSpace(*g.AgentProfileID) == "" {
			return nil, ErrInvalidInput
		} else {
			trimmed := strings.TrimSpace(*g.AgentProfileID)
			g.AgentProfileID = &trimmed
		}
		out[st] = g
	}
	return out, nil
}

type GateDecision struct {
	ID         string             `json:"id"`
	TicketID   string             `json:"ticket_id"`
	StageRunID *string            `json:"stage_run_id,omitempty"`
	FromStage  Stage              `json:"from_stage"`
	ToStage    Stage              `json:"to_stage"`
	Engine     TransitionGateMode `json:"engine"`
	Verdict    GateVerdict        `json:"verdict"`
	Confidence float64            `json:"confidence"`
	Reason     string             `json:"reason"`
	CreatedAt  time.Time          `json:"created_at"`
}

type ProjectDeploymentConfig struct {
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation *bool            `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
}

func (c *ProjectDeploymentConfig) NormalizeAndValidate() error {
	if c == nil {
		return nil
	}
	if !c.TargetType.Valid() {
		return ErrInvalidInput
	}
	if c.Config == nil {
		c.Config = map[string]any{}
	}
	c.Instructions = strings.TrimSpace(c.Instructions)
	c.AllowedSecrets = normalizeTags(c.AllowedSecrets)
	if c.RequireConfirmation == nil {
		required := true
		c.RequireConfirmation = &required
	}
	return nil
}

type Project struct {
	ID                    string                   `json:"id"`
	Name                  string                   `json:"name"`
	Description           string                   `json:"description"`
	Repository            string                   `json:"repository"`
	DefaultDeployTargetID *string                  `json:"default_deploy_target_id,omitempty"`
	DeploymentConfig      *ProjectDeploymentConfig `json:"deployment_config,omitempty"`
	VariableNames         []string                 `json:"variable_names"`
	TransitionGates       map[Stage]TransitionGate `json:"transition_gates"`
	CreatedAt             time.Time                `json:"created_at"`
	UpdatedAt             time.Time                `json:"updated_at"`
}

type ProjectInput struct {
	Name                  string                   `json:"name"`
	Description           string                   `json:"description"`
	Repository            string                   `json:"repository"`
	DefaultDeployTargetID *string                  `json:"default_deploy_target_id"`
	DeploymentConfig      *ProjectDeploymentConfig `json:"deployment_config"`
	TransitionGates       map[Stage]TransitionGate `json:"transition_gates"`
}

func (in *ProjectInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Repository = strings.TrimSpace(in.Repository)
	if in.Name == "" {
		return ErrInvalidInput
	}
	if in.DefaultDeployTargetID != nil && strings.TrimSpace(*in.DefaultDeployTargetID) == "" {
		in.DefaultDeployTargetID = nil
	}
	if err := in.DeploymentConfig.NormalizeAndValidate(); err != nil {
		return err
	}
	normGates, err := NormalizeTransitionGates(in.TransitionGates)
	if err != nil {
		return err
	}
	in.TransitionGates = normGates
	return nil
}

type UpdateProjectInput struct {
	Name                  *string                   `json:"name"`
	Description           *string                   `json:"description"`
	Repository            *string                   `json:"repository"`
	DefaultDeployTargetID *string                   `json:"default_deploy_target_id"`
	ClearDeployTarget     bool                      `json:"clear_deploy_target"`
	DeploymentConfig      *ProjectDeploymentConfig  `json:"deployment_config"`
	ClearDeployment       bool                      `json:"clear_deployment"`
	TransitionGates       *map[Stage]TransitionGate `json:"transition_gates"`
}

func SanitizeEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

type FunctionalCheck struct {
	Requirement string `json:"requirement"`
	Passed      bool   `json:"passed"`
	Notes       string `json:"notes,omitempty"`
}

type TestMetrics struct {
	TestsPassed      int               `json:"tests_passed"`
	TestsFailed      int               `json:"tests_failed"`
	CodeCoveragePct  float64           `json:"code_coverage_pct"`
	FunctionalPassed int               `json:"functional_passed"`
	FunctionalTotal  int               `json:"functional_total"`
	FunctionalChecks []FunctionalCheck `json:"functional_checks,omitempty"`
}

func (m *TestMetrics) Normalize() {
	if len(m.FunctionalChecks) > 0 && m.FunctionalTotal == 0 {
		m.FunctionalTotal = len(m.FunctionalChecks)
		passed := 0
		for _, fc := range m.FunctionalChecks {
			if fc.Passed {
				passed++
			}
		}
		m.FunctionalPassed = passed
	}
}

type Artifact struct {
	ID         string    `json:"id"`
	TicketID   string    `json:"ticket_id"`
	StageRunID string    `json:"stage_run_id"`
	Stage      Stage     `json:"stage"`
	Kind       string    `json:"kind"`
	FilePath   string    `json:"file_path"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"created_at"`
}

type Ticket struct {
	ID              string          `json:"id"`
	BoardID         string          `json:"board_id"`
	ColumnID        string          `json:"column_id"`
	Stage           Stage           `json:"stage"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	Priority        Priority        `json:"priority"`
	Tags            []string        `json:"tags"`
	ProjectID       *string         `json:"project_id,omitempty"`
	ProjectName     string          `json:"project_name,omitempty"`
	Repository      string          `json:"repository"`
	DeployTargetID  *string         `json:"deploy_target_id,omitempty"`
	BranchName      string          `json:"branch_name,omitempty"`
	PRURL           string          `json:"pr_url,omitempty"`
	TestMetrics     *TestMetrics    `json:"test_metrics,omitempty"`
	ExecutionStatus ExecutionStatus `json:"execution_status"`
	GateNeedsReview bool            `json:"gate_needs_review"`
	AutoRejectCount int             `json:"auto_reject_count"`
	ColumnEnteredAt time.Time       `json:"column_entered_at"`
	ArchivedAt      *time.Time      `json:"archived_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type StageRun struct {
	ID             string          `json:"id"`
	TicketID       string          `json:"ticket_id"`
	Stage          Stage           `json:"stage"`
	AgentProfileID *string         `json:"agent_profile_id,omitempty"`
	SessionID      string          `json:"session_id"`
	Status         ExecutionStatus `json:"status"`
	TokensIn       int             `json:"tokens_in"`
	TokensOut      int             `json:"tokens_out"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	StartedAt      time.Time       `json:"started_at"`
	EndedAt        *time.Time      `json:"ended_at,omitempty"`
}
