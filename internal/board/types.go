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
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Priority    Priority `json:"priority"`
	Tags        []string `json:"tags"`
	Repository  string   `json:"repository"`
}

type UpdateTicketInput struct {
	Title       *string   `json:"title"`
	Description *string   `json:"description"`
	Priority    *Priority `json:"priority"`
	Tags        *[]string `json:"tags"`
	Repository  *string   `json:"repository"`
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
	ID             string   `json:"id"`
	BoardID        string   `json:"board_id"`
	Stage          Stage    `json:"stage"`
	Name           string   `json:"name"`
	Position       int      `json:"position"`
	MaxConcurrency int      `json:"max_concurrency"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	Tickets        []Ticket `json:"tickets"`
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
	Repository      string          `json:"repository"`
	ExecutionStatus ExecutionStatus `json:"execution_status"`
	ColumnEnteredAt time.Time       `json:"column_entered_at"`
	ArchivedAt      *time.Time      `json:"archived_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}
