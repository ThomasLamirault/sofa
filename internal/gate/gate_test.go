package gate_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/gate"
)

func TestLayaEvaluatorLazyPersistentWorkerAndConfidenceThreshold(t *testing.T) {
	// Fake Node.js worker implementing the line-delimited JSON stdio protocol
	workerScript := filepath.Join(t.TempDir(), "fake-laya.mjs")
	code := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
let calls = 0;
rl.on("line", (line) => {
  if (!line.trim()) return;
  calls++;
  const req = JSON.parse(line);
  if (req.state?.artifacts?.["design.md"]?.includes("COMPLETE")) {
    process.stdout.write(JSON.stringify({
      verdict: "advance",
      confidence: 0.91,
      reason: "Design spec is complete (call #" + calls + ")"
    }) + "\n");
  } else {
    process.stdout.write(JSON.stringify({
      verdict: "advance",
      confidence: 0.55,
      reason: "Uncertain design completeness"
    }) + "\n");
  }
});
`
	if err := os.WriteFile(workerScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	laya := gate.NewLayaEvaluator(gate.LayaConfig{
		NodeBinary:  "node",
		ScriptPath:  workerScript,
		IdleTimeout: 5 * time.Second,
	})
	defer laya.Close()

	router := gate.NewRouter(laya, nil)

	// 1. High-confidence advance -> passes threshold
	res1 := router.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-1", Title: "Dark theme"},
		FromStage: board.StageDesign,
		NextStage: board.StageImplement,
		Fallback:  board.StageDraft,
		Gate: board.TransitionGate{
			Mode:                board.GateModeLaya,
			FallbackStage:       board.StageDraft,
			ConfidenceThreshold: 0.75,
		},
		Artifacts: map[string]board.Artifact{
			"design.md": {Kind: "design.md", Content: "# Design COMPLETE"},
		},
	})
	if res1.Verdict != board.VerdictAdvance || res1.Confidence < 0.9 || !strings.Contains(res1.Reason, "call #1") {
		t.Fatalf("expected high-confidence advance on call #1, got %+v", res1)
	}

	// 2. Second call reuses the SAME warm persistent worker (call #2) and escalates when confidence < threshold
	res2 := router.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-1", Title: "Dark theme"},
		FromStage: board.StageDesign,
		NextStage: board.StageImplement,
		Fallback:  board.StageDraft,
		Gate: board.TransitionGate{
			Mode:                board.GateModeLaya,
			FallbackStage:       board.StageDraft,
			ConfidenceThreshold: 0.75,
		},
		Artifacts: map[string]board.Artifact{
			"design.md": {Kind: "design.md", Content: "TBD"},
		},
	})
	if res2.Verdict != board.VerdictEscalate || !strings.Contains(res2.Reason, "below threshold") {
		t.Fatalf("expected low-confidence escalation, got %+v", res2)
	}
}

func TestLLMEvaluatorStructuredDecisionOpenAICompatAndAnthropic(t *testing.T) {
	// Fake OpenAI/Ollama server returning a thinking block + fenced JSON reject verdict
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]string{
							"content": "<think>Analyzing test report...</think>\n```json\n{\"decision\":\"reject\",\"confidence\":0.88,\"reason\":\"2 unit tests failed\"}\n```",
						},
					},
				},
			})
			return
		}
		if r.URL.Path == "/v1/messages" {
			if r.Header.Get("x-api-key") != "sk-ant-test" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []map[string]string{
					{"type": "text", "text": `{"decision":"advance","confidence":0.95,"reason":"All checks green"}`},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	router := gate.NewRouter(nil, gate.NewLLMEvaluator())

	// Ollama/OpenAI-compatible reject
	profID := "prof-1"
	res := router.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-2", Title: "Billing"},
		FromStage: board.StageTest,
		NextStage: board.StageDeploy,
		Fallback:  board.StageImplement,
		Gate: board.TransitionGate{
			Mode:                board.GateModeAgentProfile,
			AgentProfileID:      &profID,
			FallbackStage:       board.StageImplement,
			ConfidenceThreshold: 0.75,
		},
		Profile: &board.AgentProfile{
			ID:       profID,
			Provider: "ollama",
			Model:    "qwen3-long:latest",
			BaseURL:  ts.URL,
		},
	})
	if res.Verdict != board.VerdictReject || res.Confidence != 0.88 || res.Reason != "2 unit tests failed" {
		t.Fatalf("expected reject 0.88 from Ollama gate, got %+v", res)
	}

	// Anthropic advance with API key
	resAnt := router.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-2", Title: "Billing"},
		FromStage: board.StageDesign,
		NextStage: board.StageImplement,
		Fallback:  board.StageDraft,
		Gate: board.TransitionGate{
			Mode:                board.GateModeAgentProfile,
			AgentProfileID:      &profID,
			FallbackStage:       board.StageDraft,
			ConfidenceThreshold: 0.75,
		},
		Profile: &board.AgentProfile{
			ID:       profID,
			Provider: "anthropic",
			Model:    "claude-sonnet-4-5",
			BaseURL:  ts.URL,
		},
		APIKey: "sk-ant-test",
	})
	if resAnt.Verdict != board.VerdictAdvance || resAnt.Confidence != 0.95 {
		t.Fatalf("expected advance 0.95 from Anthropic gate, got %+v", resAnt)
	}
}

func TestLayaEvaluatorIncludesStderrOnCrash(t *testing.T) {
	workerScript := filepath.Join(t.TempDir(), "crashing-laya.mjs")
	code := `
console.error("fatal: onnxruntime native binary missing");
process.exit(1);
`
	if err := os.WriteFile(workerScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	laya := gate.NewLayaEvaluator(gate.LayaConfig{
		NodeBinary:  "node",
		ScriptPath:  workerScript,
		IdleTimeout: 5 * time.Second,
	})
	defer laya.Close()

	_, err := laya.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-err", Title: "Crash"},
		FromStage: board.StageDesign,
		NextStage: board.StageImplement,
		Fallback:  board.StageDraft,
	})
	if err == nil {
		t.Fatalf("expected error from crashing laya worker")
	}
	if !strings.Contains(err.Error(), "onnxruntime native binary missing") {
		t.Fatalf("expected stderr detail in error, got: %v", err)
	}
}

func TestLLMEvaluatorOAuthProviderViaPiPrint(t *testing.T) {
	tmpDir := t.TempDir()
	authFile := filepath.Join(tmpDir, "auth.json")
	if err := os.WriteFile(authFile, []byte(`{"github-copilot":{"type":"oauth"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	argsDump := filepath.Join(tmpDir, "args.txt")
	fakePi := filepath.Join(tmpDir, "fake-pi")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsDump + `"
if [ ! -f "$PI_CODING_AGENT_DIR/auth.json" ]; then
  echo "missing auth.json" >&2
  exit 1
fi
printf '{"decision":"advance","confidence":0.92,"reason":"Copilot verified design"}\n'
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	llm := gate.NewLLMEvaluator()
	llm.PiBinary = fakePi
	llm.AuthFilePath = authFile
	router := gate.NewRouter(nil, llm)

	profID := "prof-copilot"
	res := router.Evaluate(context.Background(), gate.EvaluationRequest{
		Ticket:    board.Ticket{ID: "t-cp", Title: "Copilot gate"},
		FromStage: board.StageDesign,
		NextStage: board.StageImplement,
		Fallback:  board.StageDraft,
		Gate: board.TransitionGate{
			Mode:                board.GateModeAgentProfile,
			AgentProfileID:      &profID,
			FallbackStage:       board.StageDraft,
			ConfidenceThreshold: 0.75,
		},
		Profile: &board.AgentProfile{
			ID:       profID,
			Provider: "github-copilot",
			Model:    "gpt-5-mini",
		},
	})
	if res.Verdict != board.VerdictAdvance || res.Confidence != 0.92 || res.Reason != "Copilot verified design" {
		t.Fatalf("expected advance 0.92 from github-copilot via pi --print, got %+v", res)
	}
	rawArgs, err := os.ReadFile(argsDump)
	if err != nil {
		t.Fatal(err)
	}
	argStr := string(rawArgs)
	for _, want := range []string{"--print", "--no-session", "--no-tools", "--no-extensions", "--no-mcp", "--provider", "github-copilot", "--model", "gpt-5-mini"} {
		if !strings.Contains(argStr, want) {
			t.Fatalf("expected pi args to contain %q, got:\n%s", want, argStr)
		}
	}
}
