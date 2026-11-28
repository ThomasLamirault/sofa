package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/runner"
)

func TestPiDriverBuildsArgsRedactsSecretsAndStreamsInteractivePTY(t *testing.T) {
	// Fake pi script that dumps its argv, generated PI_CODING_AGENT_DIR/models.json,
	// prints an injected secret (to verify redaction), reads one interactive line from stdin, and exits.
	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi")
	argsFile := filepath.Join(binDir, "captured-args.txt")
	modelsCopy := filepath.Join(binDir, "captured-models.json")

	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
if [ -f "$PI_CODING_AGENT_DIR/models.json" ]; then
  cp "$PI_CODING_AGENT_DIR/models.json" "` + modelsCopy + `"
fi
printf 'READY secret=%s\n' "$TEST_API_KEY"
read line
printf 'ECHO:%s\n' "$line"
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	workDir := t.TempDir()
	sessionDir := filepath.Join(t.TempDir(), "sessions")
	logFile := filepath.Join(t.TempDir(), "terminal.log")
	bridgePath := filepath.Join(t.TempDir(), "pi-sofa-bridge.ts")
	_ = os.WriteFile(bridgePath, []byte("// bridge"), 0o644)

	drv := runner.NewPiDriver(runner.PiDriverConfig{
		Binary:     fakePi,
		BridgePath: bridgePath,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := drv.Start(ctx, runner.RunSpec{
		RunID:        "run-123",
		SessionID:    "sess-abc",
		SessionDir:   sessionDir,
		LogFile:      logFile,
		WorkDir:      workDir,
		Provider:     "ollama",
		Model:        "qwen2.5-coder:32b",
		BaseURL:      "http://127.0.0.1:11434",
		Thinking:     "high",
		Skills:       []string{"/skills/grill-with-docs", "/skills/tdd"},
		SystemPrompt: "Produce design.md",
		InitialInput: "Build SoFa",
		Env: map[string]string{
			"TEST_API_KEY": "sk-top-secret-999",
		},
		SecretValues: []string{"sk-top-secret-999"},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer sess.Stop()

	if err := sess.Resize(30, 100); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}

	outCh, unsubscribe := sess.Subscribe()
	defer unsubscribe()

	var output bytes.Buffer
	waitFor := func(substr string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !strings.Contains(output.String(), substr) {
			select {
			case chunk, ok := <-outCh:
				if !ok {
					t.Fatalf("stream closed before %q; output=%q", substr, output.String())
				}
				output.Write(chunk)
			case <-deadline:
				t.Fatalf("timed out waiting for %q; output=%q", substr, output.String())
			}
		}
	}

	waitFor("READY secret=")

	// Secret must be redacted from PTY output stream
	if strings.Contains(output.String(), "sk-top-secret-999") {
		t.Fatalf("raw secret leaked in PTY output: %q", output.String())
	}
	if !strings.Contains(output.String(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in PTY output, got %q", output.String())
	}

	// Send interactive user input
	if _, err := sess.Write([]byte("human answer\n")); err != nil {
		t.Fatalf("Write stdin failed: %v", err)
	}
	waitFor("ECHO:human answer")

	if err := sess.Wait(); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	// Verify captured CLI args
	argsRaw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	argsStr := string(argsRaw)
	for _, expected := range []string{
		"--provider\nollama",
		"--model\nqwen2.5-coder:32b",
		"--thinking\nhigh",
		"--no-skills",
		"--skill\n/skills/grill-with-docs",
		"--skill\n/skills/tdd",
		"--session-id\nsess-abc",
		"--session-dir\n" + sessionDir,
		"--append-system-prompt\nProduce design.md",
		"-e\n" + bridgePath,
	} {
		if !strings.Contains(argsStr, expected) {
			t.Fatalf("expected arg sequence %q in:\n%s", expected, argsStr)
		}
	}

	// Verify isolated models.json was generated for Ollama provider
	modelsRaw, err := os.ReadFile(modelsCopy)
	if err != nil {
		t.Fatalf("expected generated models.json for ollama: %v", err)
	}
	var modelsCfg map[string]any
	if err := json.Unmarshal(modelsRaw, &modelsCfg); err != nil {
		t.Fatalf("invalid models.json: %v", err)
	}
	if !strings.Contains(string(modelsRaw), "http://127.0.0.1:11434/v1") {
		t.Fatalf("expected Ollama OpenAI-compatible baseUrl in models.json, got %s", modelsRaw)
	}

	// Verify redacted PTY log was persisted to disk with zero secret leaks
	logRaw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("expected persisted PTY log file at %s: %v", logFile, err)
	}
	if strings.Contains(string(logRaw), "sk-top-secret-999") || !strings.Contains(string(logRaw), "[REDACTED]") {
		t.Fatalf("expected redacted persisted log, got %q", string(logRaw))
	}
}
