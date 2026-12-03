package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

type EvaluationRequest struct {
	Ticket    board.Ticket
	FromStage board.Stage
	NextStage board.Stage
	Fallback  board.Stage
	Gate      board.TransitionGate
	StageRun  *board.StageRun
	Artifacts map[string]board.Artifact
	Profile   *board.AgentProfile
	APIKey    string
}

type EvaluationResult struct {
	Verdict    board.GateVerdict `json:"verdict"`
	Confidence float64           `json:"confidence"`
	Reason     string            `json:"reason"`
}

type Engine interface {
	Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error)
}

type Evaluator interface {
	Evaluate(ctx context.Context, req EvaluationRequest) EvaluationResult
}

type Router struct {
	Laya Engine
	LLM  Engine
}

func NewRouter(laya Engine, llm Engine) *Router {
	return &Router{Laya: laya, LLM: llm}
}

func (r *Router) Evaluate(ctx context.Context, req EvaluationRequest) EvaluationResult {
	threshold := req.Gate.ConfidenceThreshold
	if threshold <= 0 || threshold > 1 {
		threshold = board.DefaultGateConfidenceThreshold
	}

	var eng Engine
	switch req.Gate.Mode {
	case board.GateModeLaya:
		eng = r.Laya
	case board.GateModeAgentProfile:
		eng = r.LLM
	default:
		return EvaluationResult{
			Verdict:    board.VerdictEscalate,
			Confidence: 1.0,
			Reason:     "human transition gate configured",
		}
	}

	if eng == nil {
		return EvaluationResult{
			Verdict:    board.VerdictEscalate,
			Confidence: 0,
			Reason:     fmt.Sprintf("decision engine %q is not configured — escalated for human review", req.Gate.Mode),
		}
	}

	res, err := eng.Evaluate(ctx, req)
	if err != nil {
		return EvaluationResult{
			Verdict:    board.VerdictEscalate,
			Confidence: 0,
			Reason:     fmt.Sprintf("decision engine %q error: %v — escalated for human review", req.Gate.Mode, err),
		}
	}

	switch res.Verdict {
	case board.VerdictAdvance, board.VerdictReject, board.VerdictEscalate:
	default:
		return EvaluationResult{
			Verdict:    board.VerdictEscalate,
			Confidence: res.Confidence,
			Reason:     fmt.Sprintf("unrecognized gate verdict %q — escalated for human review", res.Verdict),
		}
	}

	if res.Verdict != board.VerdictEscalate && res.Confidence < threshold {
		reason := strings.TrimSpace(res.Reason)
		if reason == "" {
			reason = fmt.Sprintf("proposed %s", res.Verdict)
		}
		return EvaluationResult{
			Verdict:    board.VerdictEscalate,
			Confidence: res.Confidence,
			Reason:     fmt.Sprintf("confidence %.0f%% below threshold %.0f%% (%s) — escalated for human review", res.Confidence*100, threshold*100, reason),
		}
	}

	return res
}

func DefaultCriteria(from board.Stage) string {
	switch from {
	case board.StageDesign:
		return "Design artifact (design.md) exists, is coherent and complete, defines clear verifiable requirements, and has no unresolved blocking questions preventing implementation."
	case board.StageImplement:
		return "Implementation summary (implementation.md) exists, changes address the design requirements cleanly on the ticket branch, and no critical unresolved errors remain."
	case board.StageTest:
		return "Test report (test-report.md) and metrics show all automated tests pass (0 failures) and functional requirements are satisfied with no blocking bugs."
	case board.StageDeploy:
		return "Deployment report (deploy-report.md) confirms the build and deployment succeeded cleanly with no rollback or critical health-check failures."
	default:
		return "Stage outputs are complete, valid, and ready to advance to the next stage."
	}
}

func EffectiveCriteria(from board.Stage, custom string) string {
	base := DefaultCriteria(from)
	custom = strings.TrimSpace(custom)
	if custom == "" {
		return base
	}
	return custom
}

// BuildStatePayload constructs a bounded, structured JSON-serializable state snapshot
// for System 1 (Laya) and LLM gate evaluators.
func BuildStatePayload(req EvaluationRequest) map[string]any {
	artifacts := map[string]string{}
	const maxArtifactChars = 3500
	for _, kind := range relevantArtifactsForStage(req.FromStage) {
		if a, ok := req.Artifacts[kind]; ok && strings.TrimSpace(a.Content) != "" {
			content := strings.TrimSpace(a.Content)
			if len(content) > maxArtifactChars {
				content = content[:maxArtifactChars] + "\n...[truncated]"
			}
			artifacts[kind] = content
		}
	}

	state := map[string]any{
		"ticket": map[string]any{
			"id":          req.Ticket.ID,
			"title":       req.Ticket.Title,
			"description": truncate(req.Ticket.Description, 1200),
			"priority":    req.Ticket.Priority,
			"project":     req.Ticket.ProjectName,
			"branch":      req.Ticket.BranchName,
			"pr_url":      req.Ticket.PRURL,
		},
		"transition": map[string]any{
			"from_stage":     req.FromStage,
			"next_stage":     req.NextStage,
			"fallback_stage": req.Fallback,
			"criteria":       EffectiveCriteria(req.FromStage, req.Gate.Criteria),
		},
		"artifacts": artifacts,
	}
	if req.Ticket.TestMetrics != nil {
		state["test_metrics"] = req.Ticket.TestMetrics
	}
	if req.StageRun != nil {
		state["stage_run"] = map[string]any{
			"id":            req.StageRun.ID,
			"status":        req.StageRun.Status,
			"tokens_in":     req.StageRun.TokensIn,
			"tokens_out":    req.StageRun.TokensOut,
			"error_message": req.StageRun.ErrorMessage,
		}
	}
	return state
}

func relevantArtifactsForStage(stage board.Stage) []string {
	switch stage {
	case board.StageDesign:
		return []string{"design.md"}
	case board.StageImplement:
		return []string{"design.md", "implementation.md"}
	case board.StageTest:
		return []string{"design.md", "test-report.md", "test-metrics.json"}
	case board.StageDeploy:
		return []string{"test-report.md", "deploy-report.md"}
	default:
		return []string{"design.md", "implementation.md", "test-report.md", "deploy-report.md"}
	}
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "...[truncated]"
}
