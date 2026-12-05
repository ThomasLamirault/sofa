package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

const (
	maxHistoryBytes            = 256 * 1024
	defaultOllamaContextWindow = 32768
	defaultOllamaMaxTokens     = 16384
)

type PiDriverConfig struct {
	Binary       string
	BridgePath   string
	BinCacheDir  string
	AuthFilePath string
}

type PiDriver struct {
	binary       string
	bridgePath   string
	binCacheDir  string
	authFilePath string
}

func NewPiDriver(cfg PiDriverConfig) *PiDriver {
	bin := strings.TrimSpace(cfg.Binary)
	if bin == "" {
		bin = "pi"
	}
	return &PiDriver{
		binary:       bin,
		bridgePath:   strings.TrimSpace(cfg.BridgePath),
		binCacheDir:  strings.TrimSpace(cfg.BinCacheDir),
		authFilePath: strings.TrimSpace(cfg.AuthFilePath),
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

	// Share a persistent bin cache (rg/fd) across ephemeral PI_CODING_AGENT_DIR runs
	// so pi does not re-download tools on every StageRun.
	if d.binCacheDir != "" {
		if err := os.MkdirAll(d.binCacheDir, 0o755); err == nil {
			_ = os.Symlink(d.binCacheDir, filepath.Join(agentDir, "bin"))
		}
	}

	// Share host pi OAuth credentials (~/.pi/agent/auth.json) so subscriptions
	// logged in via `pi /login` (e.g. github-copilot, openai-codex) work seamlessly.
	if d.authFilePath != "" {
		if st, statErr := os.Stat(d.authFilePath); statErr == nil && !st.IsDir() {
			_ = os.Symlink(d.authFilePath, filepath.Join(agentDir, "auth.json"))
		}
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
	args = append(args, "--tui-mode", "regular", "--no-skills")
	for _, sk := range spec.Skills {
		sk = strings.TrimSpace(sk)
		if sk == "" {
			continue
		}
		if strings.HasPrefix(sk, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				sk = filepath.Join(home, sk[2:])
			}
		}
		args = append(args, "--skill", sk)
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
	rawBaseURL := strings.TrimRight(baseURL, "/")
	openAIBaseURL := rawBaseURL
	if !strings.HasSuffix(openAIBaseURL, "/v1") {
		openAIBaseURL += "/v1"
	}

	providerName := spec.Provider
	if providerName == "" {
		providerName = "ollama"
	}

	modelEntry := map[string]any{
		"id": spec.Model,
	}
	if strings.EqualFold(providerName, "ollama") {
		ollamaRoot := strings.TrimSuffix(rawBaseURL, "/v1")
		ctxWin := detectOllamaContextWindow(ollamaRoot, spec.Model)
		modelEntry["contextWindow"] = ctxWin
		maxTok := defaultOllamaMaxTokens
		if ctxWin > 0 && maxTok > ctxWin/2 {
			maxTok = ctxWin / 2
		}
		modelEntry["maxTokens"] = maxTok
	}

	cfg := map[string]any{
		"providers": map[string]any{
			providerName: map[string]any{
				"baseUrl": openAIBaseURL,
				"api":     "openai-completions",
				"apiKey":  "ollama",
				"models":  []map[string]any{modelEntry},
			},
		},
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(agentDir, "models.json"), raw, 0o600)
}

func detectOllamaContextWindow(ollamaBaseURL, model string) int {
	if strings.TrimSpace(ollamaBaseURL) == "" || strings.TrimSpace(model) == "" {
		return defaultOllamaContextWindow
	}
	payload, err := json.Marshal(map[string]string{"name": model})
	if err != nil {
		return defaultOllamaContextWindow
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(ollamaBaseURL, "/")+"/api/show", bytes.NewReader(payload))
	if err != nil {
		return defaultOllamaContextWindow
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return defaultOllamaContextWindow
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return defaultOllamaContextWindow
	}
	var parsed struct {
		Parameters string `json:"parameters"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return defaultOllamaContextWindow
	}
	for _, line := range strings.Split(parsed.Parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "num_ctx" {
			if n, err := strconv.Atoi(fields[1]); err == nil && n >= 2048 {
				return n
			}
		}
	}
	return defaultOllamaContextWindow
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
	ch := make(chan []byte, 512)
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
