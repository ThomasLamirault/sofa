package gate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

type LayaConfig struct {
	NodeBinary  string
	ScriptPath  string
	IdleTimeout time.Duration
}

// LayaEvaluator manages a lazy-started persistent Node.js worker running @receptron/laya
// over line-delimited JSON stdio, shutting it down automatically after IdleTimeout.
type LayaEvaluator struct {
	nodeBinary  string
	scriptPath  string
	idleTimeout time.Duration

	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     *bufio.Scanner
	idleTimer  *time.Timer
	stderrMu   sync.Mutex
	stderrTail []string
	stderrDone chan struct{}
}

func NewLayaEvaluator(cfg LayaConfig) *LayaEvaluator {
	nodeBin := strings.TrimSpace(cfg.NodeBinary)
	if nodeBin == "" {
		nodeBin = "node"
	}
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = 15 * time.Minute
	}
	return &LayaEvaluator{
		nodeBinary:  nodeBin,
		scriptPath:  strings.TrimSpace(cfg.ScriptPath),
		idleTimeout: idle,
	}
}

func (l *LayaEvaluator) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopLocked()
	return nil
}

func (l *LayaEvaluator) stopLocked() {
	if l.idleTimer != nil {
		l.idleTimer.Stop()
		l.idleTimer = nil
	}
	if l.stdin != nil {
		_ = l.stdin.Close()
		l.stdin = nil
	}
	if l.cmd != nil {
		if l.cmd.Process != nil {
			_ = l.cmd.Process.Kill()
		}
		_ = l.cmd.Wait()
		l.cmd = nil
	}
	if l.stderrDone != nil {
		<-l.stderrDone
		l.stderrDone = nil
	}
	l.stdout = nil
}

func (l *LayaEvaluator) recentStderr() string {
	l.stderrMu.Lock()
	defer l.stderrMu.Unlock()
	return strings.TrimSpace(strings.Join(l.stderrTail, " | "))
}

func (l *LayaEvaluator) ensureStartedLocked() error {
	if l.cmd != nil && l.stdin != nil && l.stdout != nil {
		return nil
	}
	if l.scriptPath == "" {
		return errors.New("laya worker script path not configured")
	}

	cmd := exec.Command(l.nodeBinary, l.scriptPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("laya stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("laya stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("laya stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start laya worker: %w", err)
	}

	l.stderrMu.Lock()
	l.stderrTail = nil
	l.stderrMu.Unlock()
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		sc := bufio.NewScanner(stderrPipe)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			log.Printf("[laya-gate] %s", line)
			l.stderrMu.Lock()
			l.stderrTail = append(l.stderrTail, line)
			if len(l.stderrTail) > 10 {
				l.stderrTail = l.stderrTail[len(l.stderrTail)-10:]
			}
			l.stderrMu.Unlock()
		}
	}()

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	l.cmd = cmd
	l.stdin = stdin
	l.stdout = scanner
	l.stderrDone = stderrDone
	return nil
}

func (l *LayaEvaluator) resetIdleTimerLocked() {
	if l.idleTimer != nil {
		l.idleTimer.Stop()
	}
	l.idleTimer = time.AfterFunc(l.idleTimeout, func() {
		l.mu.Lock()
		l.stopLocked()
		l.mu.Unlock()
	})
}

func (l *LayaEvaluator) Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if err := l.ensureStartedLocked(); err != nil {
		return EvaluationResult{}, err
	}
	l.resetIdleTimerLocked()

	wireReq := map[string]any{
		"state":          BuildStatePayload(req),
		"from_stage":     req.FromStage,
		"next_stage":     req.NextStage,
		"fallback_stage": req.Fallback,
		"criteria":       EffectiveCriteria(req.FromStage, req.Gate.Criteria),
	}
	rawReq, err := json.Marshal(wireReq)
	if err != nil {
		return EvaluationResult{}, err
	}

	if _, err := l.stdin.Write(append(rawReq, '\n')); err != nil {
		l.stopLocked()
		return EvaluationResult{}, fmt.Errorf("write laya request: %w", err)
	}

	type scanRes struct {
		line string
		ok   bool
		err  error
	}
	ch := make(chan scanRes, 1)
	go func(sc *bufio.Scanner) {
		ok := sc.Scan()
		ch <- scanRes{line: sc.Text(), ok: ok, err: sc.Err()}
	}(l.stdout)

	select {
	case <-ctx.Done():
		l.stopLocked()
		return EvaluationResult{}, ctx.Err()
	case r := <-ch:
		if !r.ok {
			l.stopLocked()
			stderrSummary := l.recentStderr()
			if r.err != nil {
				if stderrSummary != "" {
					return EvaluationResult{}, fmt.Errorf("read laya response: %w (%s)", r.err, stderrSummary)
				}
				return EvaluationResult{}, fmt.Errorf("read laya response: %w", r.err)
			}
			if stderrSummary != "" {
				return EvaluationResult{}, fmt.Errorf("laya worker exited unexpectedly: %s", stderrSummary)
			}
			return EvaluationResult{}, errors.New("laya worker exited unexpectedly")
		}
		var resp struct {
			Verdict    string  `json:"verdict"`
			Confidence float64 `json:"confidence"`
			Reason     string  `json:"reason"`
			Error      string  `json:"error"`
		}
		if err := json.Unmarshal([]byte(r.line), &resp); err != nil {
			return EvaluationResult{}, fmt.Errorf("decode laya response: %w", err)
		}
		if resp.Error != "" {
			return EvaluationResult{}, errors.New(resp.Error)
		}
		return EvaluationResult{
			Verdict:    board.GateVerdict(strings.ToLower(strings.TrimSpace(resp.Verdict))),
			Confidence: clamp01(resp.Confidence),
			Reason:     strings.TrimSpace(resp.Reason),
		}, nil
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
