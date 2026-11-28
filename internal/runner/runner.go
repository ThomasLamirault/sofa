package runner

import "context"

type RunSpec struct {
	RunID        string
	SessionID    string
	SessionDir   string
	LogFile      string
	WorkDir      string
	Provider     string
	Model        string
	BaseURL      string
	Thinking     string
	Skills       []string
	SystemPrompt string
	InitialInput string
	Env          map[string]string
	SecretValues []string
}

type Session interface {
	Write(p []byte) (int, error)
	Resize(rows, cols uint16) error
	Subscribe() (<-chan []byte, func())
	History() []byte
	Wait() error
	Stop() error
}

type AgentRunner interface {
	Start(ctx context.Context, spec RunSpec) (Session, error)
}
