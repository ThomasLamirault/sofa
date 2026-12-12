package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/gate"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"go.temporal.io/sdk/activity"
)

func (s *Server) registerGateRoutes() {
	s.mux.HandleFunc("GET /api/tickets/{id}/decisions", s.handleListGateDecisions)
}

func (s *Server) handleListGateDecisions(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	decisions, err := s.store.ListGateDecisions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, decisions)
}

// EvaluateTransitionGate evaluates the Project's TransitionGate (if any) after a StageRun
// completes with status "ready". It persists the GateDecision, enforces the anti-loop
// auto-rejection cap, moves or escalates the Ticket, and returns the resulting action
// to Temporal's TicketWorkflow.
func (s *Server) EvaluateTransitionGate(ctx context.Context, in orchestrator.EvaluateTransitionGateInput) (orchestrator.EvaluateTransitionGateResult, error) {
	if s.store == nil {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}
	t, err := s.store.GetTicket(ctx, in.TicketID)
	if err != nil {
		return orchestrator.EvaluateTransitionGateResult{}, err
	}
	if t.ArchivedAt != nil || t.ProjectID == nil || *t.ProjectID == "" {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}
	if t.Stage != in.FromStage {
		// Human already moved the ticket manually while evaluating.
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}

	nextStage, ok := board.NextStage(in.FromStage)
	if !ok {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}

	proj, err := s.store.GetProject(ctx, *t.ProjectID)
	if err != nil {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}

	trGate, hasGate := proj.TransitionGates[in.FromStage]
	if !hasGate || trGate.Mode == "" || trGate.Mode == board.GateModeHuman {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}

	fallbackStage := trGate.FallbackStage
	if !fallbackStage.Valid() || fallbackStage == board.StageDone {
		fallbackStage = board.StageDraft
	}

	latestArtifacts, _ := s.store.LatestArtifactsByKind(ctx, t.ID)
	var stageRun *board.StageRun
	if runs, rErr := s.store.ListStageRuns(ctx, t.ID); rErr == nil {
		for i := range runs {
			if in.RunID != "" && runs[i].ID == in.RunID {
				stageRun = &runs[i]
				break
			}
			if in.RunID == "" && runs[i].Stage == in.FromStage {
				stageRun = &runs[i]
				break
			}
		}
	}

	var profile *board.AgentProfile
	var apiKey string
	if trGate.Mode == board.GateModeAgentProfile && trGate.AgentProfileID != nil && *trGate.AgentProfileID != "" {
		if p, pErr := s.store.GetAgentProfile(ctx, *trGate.AgentProfileID); pErr == nil {
			profile = &p
			if s.vault != nil && p.APIKeySecretName != "" {
				if key, kErr := s.vault.GetSecret(ctx, p.APIKeySecretName); kErr == nil {
					apiKey = key
				}
			}
		}
	}

	// Heartbeat periodically while evaluating (e.g. first-run Laya ONNX model download or slow LLM)
	// so Temporal delivers cancellation immediately if a human moves/reruns the ticket mid-evaluation.
	hbDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-hbDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				recordActivityHeartbeat(ctx, "evaluating")
			}
		}
	}()

	evalRes := s.gates.Evaluate(ctx, gate.EvaluationRequest{
		Ticket:    t,
		FromStage: in.FromStage,
		NextStage: nextStage,
		Fallback:  fallbackStage,
		Gate:      trGate,
		StageRun:  stageRun,
		Artifacts: latestArtifacts,
		Profile:   profile,
		APIKey:    apiKey,
	})
	close(hbDone)

	// If cancelled (e.g. human moved/reran/archived ticket mid-evaluation), abort without recording a bogus decision.
	if ctx.Err() != nil {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, ctx.Err()
	}
	// Re-check current ticket state in case a human moved/archived it while the gate was evaluating.
	fresh, fErr := s.store.GetTicket(ctx, in.TicketID)
	if fErr != nil || fresh.ArchivedAt != nil || fresh.Stage != in.FromStage {
		return orchestrator.EvaluateTransitionGateResult{Action: "human"}, nil
	}
	t = fresh

	verdict := evalRes.Verdict
	reason := evalRes.Reason
	toStage := in.FromStage

	// Anti-loop guardrail: after DefaultMaxAutoRejects consecutive automatic rejections,
	// stop bouncing and escalate for human review.
	if verdict == board.VerdictReject && t.AutoRejectCount >= board.DefaultMaxAutoRejects {
		verdict = board.VerdictEscalate
		reason = fmt.Sprintf("maximum consecutive automatic rejections (%d) reached (%s) — escalated for human review", board.DefaultMaxAutoRejects, reason)
	}

	var runIDPtr *string
	if in.RunID != "" {
		r := in.RunID
		runIDPtr = &r
	}

	switch verdict {
	case board.VerdictAdvance:
		toStage = nextStage
		moved, mErr := s.store.MoveTicketByGate(ctx, t.ID, nextStage, false)
		if mErr != nil {
			return orchestrator.EvaluateTransitionGateResult{}, mErr
		}
		_, _ = s.store.RecordGateDecision(ctx, board.GateDecision{
			TicketID:   t.ID,
			StageRunID: runIDPtr,
			FromStage:  in.FromStage,
			ToStage:    toStage,
			Engine:     trGate.Mode,
			Verdict:    verdict,
			Confidence: evalRes.Confidence,
			Reason:     reason,
		})
		s.events.publish("ticket.moved", moved)
		if moved.Stage == board.StageDone {
			s.notifyTicketEnteredDone(ctx, moved.ID)
		}
		nextTimeout := 1800
		if col, cErr := s.store.GetColumnByID(ctx, moved.ColumnID); cErr == nil && col.TimeoutSeconds >= 30 {
			nextTimeout = col.TimeoutSeconds
		}
		return orchestrator.EvaluateTransitionGateResult{
			Action:             string(board.VerdictAdvance),
			MovedToStage:       nextStage,
			NextTimeoutSeconds: nextTimeout,
		}, nil

	case board.VerdictReject:
		toStage = fallbackStage
		moved, mErr := s.store.MoveTicketByGate(ctx, t.ID, fallbackStage, true)
		if mErr != nil {
			return orchestrator.EvaluateTransitionGateResult{}, mErr
		}
		_, _ = s.store.RecordGateDecision(ctx, board.GateDecision{
			TicketID:   t.ID,
			StageRunID: runIDPtr,
			FromStage:  in.FromStage,
			ToStage:    toStage,
			Engine:     trGate.Mode,
			Verdict:    verdict,
			Confidence: evalRes.Confidence,
			Reason:     reason,
		})
		s.events.publish("ticket.moved", moved)
		if moved.Stage == board.StageDone {
			s.notifyTicketEnteredDone(ctx, moved.ID)
		}
		nextTimeout := 1800
		if col, cErr := s.store.GetColumnByID(ctx, moved.ColumnID); cErr == nil && col.TimeoutSeconds >= 30 {
			nextTimeout = col.TimeoutSeconds
		}
		return orchestrator.EvaluateTransitionGateResult{
			Action:             string(board.VerdictReject),
			MovedToStage:       fallbackStage,
			NextTimeoutSeconds: nextTimeout,
		}, nil

	default:
		_ = s.store.SetTicketGateReview(ctx, t.ID, true)
		_, _ = s.store.RecordGateDecision(ctx, board.GateDecision{
			TicketID:   t.ID,
			StageRunID: runIDPtr,
			FromStage:  in.FromStage,
			ToStage:    in.FromStage,
			Engine:     trGate.Mode,
			Verdict:    board.VerdictEscalate,
			Confidence: evalRes.Confidence,
			Reason:     reason,
		})
		s.events.publish("ticket.updated", map[string]any{
			"id":                t.ID,
			"gate_needs_review": true,
		})
		return orchestrator.EvaluateTransitionGateResult{
			Action: string(board.VerdictEscalate),
		}, nil
	}
}

func recordActivityHeartbeat(ctx context.Context, details any) {
	defer func() { _ = recover() }()
	activity.RecordHeartbeat(ctx, details)
}
