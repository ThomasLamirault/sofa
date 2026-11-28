package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/creack/pty"
)

const maxHistoryBytes = 256 * 1024

type PiDriverConfig struct {
	Binary     string
	BridgePath string
}

type PiDriver struct {
	binary     string
	bridgePath string
}

func NewPiDriver(cfg PiDriverConfig) *PiDriver {
	bin := strings.TrimSpace(cfg.Binary)
	if bin == "" {
		bin = "pi"
	}
	return &PiDriver{
		binary:     bin,
		bridgePath: strings.TrimSpace(cfg.BridgePath),
	}
}

func (d *PiDriver) Start(ctx context.Context, spec RunSpec) (Session, error) {
	if spec.SessionDir != "" {
		if err := os.MkdirAll(spec.SessionDir, 0o755); err != nil {
			return nil, fmt.Errorf("create session dir: %w", err)
		}
	}

	agentDir, err := os.MkdirTemp("", "sofa-pi-agent-*")
	if err != nil {
		return nil, fmt.Errorf("create isolated pi dir: %w", err)
	}

	if err := writeCustomProviderModels(agentDir, spec); err != nil {
		_ = os.RemoveAll(agentDir)
		return nil, err
	}

	args := d.buildArgs(spec)
	cmd := exec.CommandContext(ctx, d.binary, args...)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}

	env := append(os.Environ(),
		"TERM=xterm-256color",
		"PI_CODING_AGENT_DIR="+agentDir,
	)
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 120})
	if err != nil {
		_ = os.RemoveAll(agentDir)
		return nil, fmt.Errorf("start pty: %w", err)
	}

	var logFile *os.File
	if spec.LogFile != "" {
		if err := os.MkdirAll(filepath.Dir(spec.LogFile), 0o755); err == nil {
			if f, fErr := os.OpenFile(spec.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); fErr == nil {
				logFile = f
			}
		}
	}

	sess := &ptySession{
		cmd:      cmd,
		ptmx:     ptmx,
		logFile:  logFile,
		agentDir: agentDir,
		redactor: NewSecretRedactor(spec.SecretValues),
		subs:     make(map[chan []byte]struct{}),
		doneCh:   make(chan struct{}),
	}
	go sess.pump()
	return sess, nil
}

func (d *PiDriver) buildArgs(spec RunSpec) []string {
	var args []string
	if spec.Provider != "" {
		args = append(args, "--provider", spec.Provider)
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Thinking != "" {
		args = append(args, "--thinking", spec.Thinking)
	}
	args = append(args, "--no-skills")
	for _, sk := range spec.Skills {
		if strings.TrimSpace(sk) != "" {
			args = append(args, "--skill", sk)
		}
	}
	if spec.SessionID != "" {
		args = append(args, "--session-id", spec.SessionID)
	}
	if spec.SessionDir != "" {
		args = append(args, "--session-dir", spec.SessionDir)
	}
	if spec.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", spec.SystemPrompt)
	}
	if d.bridgePath != "" {
		args = append(args, "-e", d.bridgePath)
	}
	if spec.InitialInput != "" {
		args = append(args, "--", spec.InitialInput)
	}
	return args
}

func writeCustomProviderModels(agentDir string, spec RunSpec) error {
	if !strings.EqualFold(spec.Provider, "ollama") && strings.TrimSpace(spec.BaseURL) == "" {
		return nil
	}
	baseURL := strings.TrimSpace(spec.BaseURL)
	if baseURL == "" {
		baseURL = "http://127.0.0.1:11434"
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(baseURL, "/v1") {
		baseURL += "/v1"
	}

	providerName := spec.Provider
	if providerName == "" {
		providerName = "ollama"
	}

	cfg := map[string]any{
		"providers": map[string]any{
			providerName: map[string]any{
				"baseUrl": baseURL,
				"api":     "openai-completions",
				"apiKey":  "ollama",
				"models": []map[string]any{
					{"id": spec.Model},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(agentDir, "models.json"), raw, 0o600)
}

type ptySession struct {
	cmd      *exec.Cmd
	ptmx     *os.File
	logFile  *os.File
	agentDir string
	redactor *SecretRedactor

	mu      sync.RWMutex
	history []byte
	subs    map[chan []byte]struct{}
	closed  bool

	waitErr error
	doneCh  chan struct{}
}

func (s *ptySession) pump() {
	defer func() {
		if flushed := s.redactor.Flush(); len(flushed) > 0 {
			s.broadcast(flushed)
		}
		if s.logFile != nil {
			_ = s.logFile.Close()
		}
		_ = s.ptmx.Close()
		s.waitErr = s.cmd.Wait()
		_ = os.RemoveAll(s.agentDir)

		s.mu.Lock()
		s.closed = true
		for ch := range s.subs {
			close(ch)
		}
		s.subs = map[chan []byte]struct{}{}
		s.mu.Unlock()
		close(s.doneCh)
	}()

	buf := make([]byte, 4096)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			redacted := s.redactor.Process(buf[:n])
			if len(redacted) > 0 {
				s.broadcast(redacted)
			}
		}
		if err != nil {
			if err != io.EOF {
				// PTY on macOS/Linux often returns EIO when child exits cleanly
			}
			return
		}
	}
}

func (s *ptySession) broadcast(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.logFile != nil {
		_, _ = s.logFile.Write(data)
	}
	s.history = append(s.history, data...)
	if len(s.history) > maxHistoryBytes {
		s.history = append([]byte(nil), s.history[len(s.history)-maxHistoryBytes:]...)
	}
	for ch := range s.subs {
		cp := append([]byte(nil), data...)
		select {
		case ch <- cp:
		default:
		}
	}
}

func (s *ptySession) Write(p []byte) (int, error) {
	return s.ptmx.Write(p)
}

func (s *ptySession) Resize(rows, cols uint16) error {
	return pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols})
}

func (s *ptySession) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 64)
	s.mu.Lock()
	if s.closed {
		close(ch)
		s.mu.Unlock()
		return ch, func() {}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()

	return ch, func() {
		s.mu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
		}
		s.mu.Unlock()
	}
}

func (s *ptySession) History() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.history...)
}

func (s *ptySession) Wait() error {
	<-s.doneCh
	return s.waitErr
}

func (s *ptySession) Stop() error {
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
	}
	<-s.doneCh
	return nil
}
