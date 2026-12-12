package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/deploy"
)

const (
	ArtifactDesign         = "design.md"
	ArtifactImplementation = "implementation.md"
	ArtifactTestReport     = "test-report.md"
	ArtifactTestMetrics    = "test-metrics.json"
	ArtifactDeployReport   = "deploy-report.md"
	ArtifactFinalReport    = "final-report.md"
)

func (s *Server) registerDeliveryRoutes() {
	s.mux.HandleFunc("GET /api/tickets/{id}/artifacts", s.handleListArtifacts)
	s.mux.HandleFunc("GET /api/tickets/{id}/report", s.handleTicketReport)
}

func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	arts, err := s.store.ListArtifacts(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, arts)
}

func (s *Server) handleTicketReport(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	ticketID := r.PathValue("id")
	t, err := s.store.GetTicket(r.Context(), ticketID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	latest, err := s.store.LatestArtifactsByKind(r.Context(), ticketID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var report string
	if art, ok := latest["final-report.md"]; ok && strings.TrimSpace(art.Content) != "" {
		report = art.Content
	} else {
		runs, _ := s.store.ListStageRuns(r.Context(), ticketID)
		report = buildDeterministicFinalReport(t, latest, runs)
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="sofa-%s-report.md"`, ticketID))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(report))
}

func defaultStagePrompt(stage board.Stage, artifactDir string) string {
	artPath := func(name string) string {
		if artifactDir != "" {
			return filepath.Join(artifactDir, name)
		}
		return "$SOFA_ARTIFACTS_DIR/" + name
	}
	switch stage {
	case board.StageDesign:
		return fmt.Sprintf("You are executing the Design stage. Clarify ambiguities with the user, produce a crisp domain design and verifiable requirements, and write the final specification to %s (use this exact absolute path, never a literal $SOFA_ARTIFACTS_DIR string).", artPath(ArtifactDesign))
	case board.StageImplement:
		return fmt.Sprintf("You are executing the Implement stage. Follow the Design specification (and any prior test-report.md if returning from Test), implement the changes cleanly on the ticket branch, review your diff, and write a summary to %s.", artPath(ArtifactImplementation))
	case board.StageTest:
		return fmt.Sprintf("You are executing the Test stage. Run automated tests, measure code coverage, verify functional requirements against design.md, write %s, and write structured JSON metrics to %s with fields tests_passed, tests_failed, code_coverage_pct, functional_passed, functional_total. If you discover bugs or failing requirements, file one dedicated bug Ticket per distinct bug directly into the Implement column using the report_bug_ticket tool (or POST JSON {\"title\",\"description\",\"priority\",\"tags\"} to $SOFA_BUG_TICKET_URL with header Authorization: Bearer $SOFA_BRIDGE_TOKEN), including clear reproduction steps, expected vs actual behavior, and failing test/file paths.", artPath(ArtifactTestReport), artPath(ArtifactTestMetrics))
	case board.StageDeploy:
		return fmt.Sprintf("You are executing the Deploy stage. Build the artifact, deploy to the configured Deploy Target, and write %s. NEVER kill, stop, or signal the currently running SoFa server process hosting your session (the server behind $SOFA_BRIDGE_URL); if deploying SoFa itself on the same host, build/install the binary or deploy to a separate port/target and document any manual restart step in deploy-report.md instead of terminating the parent SoFa process.", artPath(ArtifactDeployReport))
	case board.StageDone:
		return fmt.Sprintf("You are executing the Done stage. Consolidate design, implementation, test, and deployment artifacts into an executive summary written to %s.", artPath(ArtifactFinalReport))
	default:
		return ""
	}
}

func buildStageHandoffContext(stage board.Stage, latest map[string]board.Artifact) string {
	var sections []string
	add := func(title, kind string) {
		if a, ok := latest[kind]; ok && strings.TrimSpace(a.Content) != "" {
			sections = append(sections, fmt.Sprintf("### %s (%s)\n%s", title, kind, strings.TrimSpace(a.Content)))
		}
	}
	switch stage {
	case board.StageImplement:
		add("Design Specification", "design.md")
		add("Prior Test Report (address failures if present)", "test-report.md")
	case board.StageTest:
		add("Design Specification", "design.md")
		add("Implementation Summary", "implementation.md")
	case board.StageDeploy:
		add("Implementation Summary", "implementation.md")
		add("Test Report", "test-report.md")
	case board.StageDone:
		add("Design Specification", "design.md")
		add("Implementation Summary", "implementation.md")
		add("Test Report", "test-report.md")
		add("Deploy Report", "deploy-report.md")
	}
	if len(sections) == 0 {
		return ""
	}
	return "## Prior Stage Artifacts\n\n" + strings.Join(sections, "\n\n")
}

func buildDeterministicFinalReport(t board.Ticket, latest map[string]board.Artifact, runs []board.StageRun) string {
	var totalIn, totalOut int
	for _, r := range runs {
		totalIn += r.TokensIn
		totalOut += r.TokensOut
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Final Report — %s\n\n", t.Title)
	fmt.Fprintf(&b, "- **Ticket ID**: `%s`\n", t.ID)
	fmt.Fprintf(&b, "- **Priority**: `%s`\n", t.Priority)
	if t.Repository != "" {
		fmt.Fprintf(&b, "- **Repository**: `%s`\n", t.Repository)
	}
	if t.BranchName != "" {
		fmt.Fprintf(&b, "- **Branch**: `%s`\n", t.BranchName)
	}
	if t.PRURL != "" {
		fmt.Fprintf(&b, "- **Pull Request**: %s\n", t.PRURL)
	}
	fmt.Fprintf(&b, "- **Stage Runs**: %d\n", len(runs))
	fmt.Fprintf(&b, "- **Token Usage**: %d in / %d out\n", totalIn, totalOut)

	if t.TestMetrics != nil {
		fmt.Fprintf(&b, "\n## Test & Coverage Metrics\n\n")
		fmt.Fprintf(&b, "- **Tests**: %d passed / %d failed\n", t.TestMetrics.TestsPassed, t.TestMetrics.TestsFailed)
		fmt.Fprintf(&b, "- **Code Coverage**: %.1f%%\n", t.TestMetrics.CodeCoveragePct)
		fmt.Fprintf(&b, "- **Functional Coverage**: %d/%d\n", t.TestMetrics.FunctionalPassed, t.TestMetrics.FunctionalTotal)
	}

	ordered := []struct {
		heading string
		kind    string
	}{
		{"Design", "design.md"},
		{"Implementation", "implementation.md"},
		{"Test Report", "test-report.md"},
		{"Deployment", "deploy-report.md"},
	}
	for _, sec := range ordered {
		if a, ok := latest[sec.kind]; ok && strings.TrimSpace(a.Content) != "" {
			fmt.Fprintf(&b, "\n## %s\n\n%s\n", sec.heading, strings.TrimSpace(a.Content))
		}
	}
	return b.String()
}

func (s *Server) indexRunArtifacts(ctx context.Context, ticketID, runID string, stage board.Stage, artifactDir string, secrets []string) {
	entries, err := os.ReadDir(artifactDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		kind := entry.Name()
		fullPath := filepath.Join(artifactDir, kind)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		content := deploy.RedactSecretValues(string(raw), secrets)
		if content != string(raw) {
			_ = os.WriteFile(fullPath, []byte(content), 0o644)
		}
		_, _ = s.store.SaveArtifact(ctx, ticketID, runID, stage, kind, fullPath, content)

		if kind == ArtifactTestMetrics {
			var metrics board.TestMetrics
			if err := json.Unmarshal([]byte(content), &metrics); err == nil {
				metrics.Normalize()
				_ = s.store.UpdateTicketDelivery(ctx, ticketID, "", "", &metrics)
				s.events.publish("ticket.updated", map[string]any{"id": ticketID, "test_metrics": metrics})
			}
		}
	}
}
