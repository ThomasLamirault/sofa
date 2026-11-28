package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/deploy"
	"github.com/ThomasLamirault/SoFa/internal/gitops"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/coder/websocket"
	"go.temporal.io/sdk/activity"
)

type activeSession struct {
	runID   string
	session runner.Session
}

type bridgeEntry struct {
	ticketID string
	token    string
}

type terminalManager struct {
	mu           sync.RWMutex
	sessions     map[string]*activeSession // ticketID -> latest session
	bridgeTokens map[string]bridgeEntry    // runID -> auth entry
}

func newTerminalManager() *terminalManager {
	return &terminalManager{
		sessions:     make(map[string]*activeSession),
		bridgeTokens: make(map[string]bridgeEntry),
	}
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) registerTerminalRoutes() {
	s.mux.HandleFunc("POST /api/tickets/{id}/rerun", s.handleRerunTicket)
	s.mux.HandleFunc("GET /api/tickets/{id}/runs", s.handleListTicketRuns)
	s.mux.HandleFunc("POST /api/internal/runs/{runID}/events", s.handleBridgeEvent)
	s.mux.HandleFunc("GET /ws/tickets/{id}/terminal", s.handleTerminalWS)
}

func (s *Server) SetBridgeBaseURL(u string) {
	s.bridgeMu.Lock()
	s.bridgeBaseURL = strings.TrimRight(u, "/")
	s.bridgeMu.Unlock()
}

func (s *Server) getBridgeBaseURL() string {
	s.bridgeMu.RLock()
	defer s.bridgeMu.RUnlock()
	if s.bridgeBaseURL != "" {
		return s.bridgeBaseURL
	}
	return "http://127.0.0.1:8080"
}

func (s *Server) stopTicketSession(ticketID string) {
	s.terminals.mu.Lock()
	prev := s.terminals.sessions[ticketID]
	s.terminals.mu.Unlock()
	if prev != nil {
		_ = prev.session.Stop()
	}
}

func (s *Server) handleRerunTicket(w http.ResponseWriter, r *http.Request) {
	if s.store == nil || s.runner == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runner not configured"})
		return
	}
	ticketID := r.PathValue("id")
	if s.orchestrator != nil {
		t, err := s.store.GetTicket(r.Context(), ticketID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if t.ArchivedAt != nil {
			writeStoreError(w, board.ErrArchived)
			return
		}
		col, err := s.store.GetColumnByID(r.Context(), t.ColumnID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if err := s.orchestrator.OnRerun(r.Context(), t, col.TimeoutSeconds); err != nil {
			writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "ticket_id": ticketID})
		return
	}
	run, _, err := s.startTicketRun(r.Context(), ticketID, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

// ExecuteStageRun runs a Ticket Stage inside a Temporal Activity: acquires a column
// priority slot, prepares the isolated Git workspace, streams heartbeats during execution
// (including waiting_input), and stops cleanly on Temporal cancellation.
func (s *Server) ExecuteStageRun(ctx context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
	t, err := s.store.GetTicket(ctx, in.TicketID)
	if err != nil {
		return orchestrator.RunStageResult{}, err
	}
	col, err := s.store.GetColumnByID(ctx, t.ColumnID)
	if err != nil {
		return orchestrator.RunStageResult{}, err
	}

	// Mark queued while waiting for a column concurrency slot
	s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusQueued})
	release, err := s.scheduler.Acquire(ctx, col.ID, col.MaxConcurrency, t.Priority, t.ColumnEnteredAt)
	if err != nil {
		return orchestrator.RunStageResult{Status: board.StatusCancelled}, err
	}
	defer release()

	run, sess, err := s.startTicketRun(ctx, in.TicketID, in.SessionID)
	if err != nil {
		return orchestrator.RunStageResult{Status: board.StatusFailed}, err
	}
	if sess == nil {
		// Deterministic Done fallback completed synchronously without an agent session.
		return orchestrator.RunStageResult{Status: run.Status, RunID: run.ID}, nil
	}

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- sess.Wait()
	}()

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case waitErr := <-doneCh:
			if waitErr != nil {
				return orchestrator.RunStageResult{Status: board.StatusFailed, RunID: run.ID}, waitErr
			}
			return orchestrator.RunStageResult{Status: board.StatusReady, RunID: run.ID}, nil
		case <-ticker.C:
			activity.RecordHeartbeat(ctx, run.ID)
		case <-ctx.Done():
			_ = sess.Stop()
			_, _ = s.store.UpdateStageRun(context.Background(), run.ID, board.StatusCancelled, 0, 0, "cancelled", true)
			s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusCancelled})
			return orchestrator.RunStageResult{Status: board.StatusCancelled, RunID: run.ID}, ctx.Err()
		}
	}
}

func (s *Server) startTicketRun(ctx context.Context, ticketID, sessionID string) (board.StageRun, runner.Session, error) {
	t, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return board.StageRun{}, nil, err
	}
	if t.ArchivedAt != nil {
		return board.StageRun{}, nil, board.ErrArchived
	}
	if t.Stage == board.StageDraft {
		return board.StageRun{}, nil, board.ErrInvalidInput
	}

	col, err := s.store.GetColumnByID(ctx, t.ColumnID)
	if err != nil {
		return board.StageRun{}, nil, err
	}

	var profile board.AgentProfile
	if col.AgentProfileID != nil {
		profile, err = s.store.GetAgentProfile(ctx, *col.AgentProfileID)
		if err != nil {
			return board.StageRun{}, nil, err
		}
	}

	// Stop previous session on this ticket if still alive
	s.stopTicketSession(ticketID)

	if sessionID == "" {
		sessionID = randomHex(16)
	}
	run, err := s.store.CreateStageRun(ctx, t.ID, t.Stage, col.AgentProfileID, sessionID)
	if err != nil {
		return board.StageRun{}, nil, err
	}

	ws, err := s.workspaces.Prepare(ctx, t.ID, t.Title, t.Repository, nil)
	if err != nil {
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, err
	}
	_ = s.store.UpdateTicketDelivery(ctx, t.ID, ws.Branch, "", nil)

	artifactDir, err := s.workspaces.RunArtifactDir(t.ID, run.ID)
	if err != nil {
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, err
	}

	latestArtifacts, _ := s.store.LatestArtifactsByKind(ctx, t.ID)

	// Deterministic Go fallback on Done when no AgentProfile is assigned to Done
	if t.Stage == board.StageDone && col.AgentProfileID == nil {
		runs, _ := s.store.ListStageRuns(ctx, t.ID)
		freshTicket, _ := s.store.GetTicket(ctx, t.ID)
		report := buildDeterministicFinalReport(freshTicket, latestArtifacts, runs)
		reportPath := filepath.Join(artifactDir, "final-report.md")
		_ = os.WriteFile(reportPath, []byte(report), 0o644)
		_, _ = s.store.SaveArtifact(ctx, t.ID, run.ID, board.StageDone, "final-report.md", reportPath, report)
		updatedRun, _ := s.store.UpdateStageRun(ctx, run.ID, board.StatusReady, 0, 0, "", true)
		s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusReady})
		return updatedRun, nil, nil
	}

	bridgeToken := randomHex(24)
	s.terminals.mu.Lock()
	s.terminals.bridgeTokens[run.ID] = bridgeEntry{ticketID: t.ID, token: bridgeToken}
	s.terminals.mu.Unlock()

	env := map[string]string{
		"SOFA_TICKET_ID":     t.ID,
		"SOFA_STAGE":         string(t.Stage),
		"SOFA_RUN_ID":        run.ID,
		"SOFA_ARTIFACTS_DIR": artifactDir,
		"SOFA_BRANCH":        ws.Branch,
		"SOFA_BRIDGE_URL":    fmt.Sprintf("%s/api/internal/runs/%s/events", s.getBridgeBaseURL(), run.ID),
		"SOFA_BRIDGE_TOKEN":  bridgeToken,
	}

	var secretValues []string
	var githubToken string
	if s.vault != nil {
		secretNames := append([]string{}, profile.AllowedSecrets...)
		if profile.APIKeySecretName != "" {
			secretNames = append(secretNames, profile.APIKeySecretName)
		}
		for _, name := range secretNames {
			val, err := s.vault.GetSecret(ctx, name)
			if err != nil || val == "" {
				continue
			}
			secretValues = append(secretValues, val)
			envKey := "SOFA_SECRET_" + sanitizeEnvName(name)
			env[envKey] = val
			if name == profile.APIKeySecretName {
				if apiVar := providerAPIKeyEnv(profile.Provider); apiVar != "" {
					env[apiVar] = val
				}
			}
			lowerName := strings.ToLower(name)
			if strings.Contains(lowerName, "github") {
				githubToken = val
			}
		}
	}

	deployCleanup := func() {}
	var deployPrompt string
	if t.Stage == board.StageDeploy && t.DeployTargetID != nil && *t.DeployTargetID != "" {
		if target, dtErr := s.store.GetDeployTarget(ctx, *t.DeployTargetID); dtErr == nil {
			var fetcher deploy.SecretFetcher
			if s.vault != nil {
				fetcher = s.vault.GetSecret
			}
			if rt, cleanup, rtErr := deploy.PrepareRuntime(ctx, target, fetcher); rtErr == nil {
				deployCleanup = cleanup
				deployPrompt = rt.PromptContext
				for k, v := range rt.Env {
					env[k] = v
				}
				secretValues = append(secretValues, rt.SecretValues...)
			}
		}
	}

	sessionDir := s.workspaces.SessionsDir(t.ID)

	var sysPromptParts []string
	if def := defaultStagePrompt(t.Stage); def != "" {
		sysPromptParts = append(sysPromptParts, def)
	}
	if col.StagePrompt != "" {
		sysPromptParts = append(sysPromptParts, col.StagePrompt)
	}
	if profile.SystemPrompt != "" {
		sysPromptParts = append(sysPromptParts, profile.SystemPrompt)
	}
	if deployPrompt != "" {
		sysPromptParts = append(sysPromptParts, deployPrompt)
	}

	var initialBuilder strings.Builder
	fmt.Fprintf(&initialBuilder, "Ticket: %s\nStage: %s\nRepository: %s\nBranch: %s\nArtifactsDir: %s\n\n%s",
		t.Title, t.Stage, t.Repository, ws.Branch, artifactDir, t.Description)
	if handoff := buildStageHandoffContext(t.Stage, latestArtifacts); handoff != "" {
		fmt.Fprintf(&initialBuilder, "\n\n%s", handoff)
	}

	sess, err := s.runner.Start(context.Background(), runner.RunSpec{
		RunID:        run.ID,
		SessionID:    sessionID,
		SessionDir:   sessionDir,
		WorkDir:      ws.RepoDir,
		Provider:     profile.Provider,
		Model:        profile.Model,
		BaseURL:      profile.BaseURL,
		Thinking:     profile.ThinkingLevel,
		Skills:       profile.SelectedSkills,
		SystemPrompt: strings.Join(sysPromptParts, "\n\n"),
		InitialInput: initialBuilder.String(),
		Env:          env,
		SecretValues: secretValues,
	})
	if err != nil {
		deployCleanup()
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, err
	}

	s.terminals.mu.Lock()
	s.terminals.sessions[t.ID] = &activeSession{runID: run.ID, session: sess}
	s.terminals.mu.Unlock()

	s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusRunning})

	go func() {
		defer deployCleanup()
		waitErr := sess.Wait()
		bg := context.Background()
		s.indexRunArtifacts(bg, t.ID, run.ID, t.Stage, artifactDir)

		if (t.Stage == board.StageImplement || t.Stage == board.StageTest) && t.Repository != "" {
			if syncRes, err := gitops.CommitPushAndEnsureDraftPR(bg, gitops.SyncSpec{
				RepoDir:       ws.RepoDir,
				Branch:        ws.Branch,
				RepositoryURL: t.Repository,
				CommitMessage: fmt.Sprintf("sofa(%s): %s", t.Stage, t.Title),
				PRTitle:       t.Title,
				PRBody:        t.Description,
				GitHubToken:   githubToken,
			}); err == nil && syncRes.PRURL != "" {
				_ = s.store.UpdateTicketDelivery(bg, t.ID, ws.Branch, syncRes.PRURL, nil)
				s.events.publish("ticket.updated", map[string]any{"id": t.ID, "pr_url": syncRes.PRURL})
			}
		}

		if waitErr != nil {
			_, _ = s.store.UpdateStageRun(bg, run.ID, board.StatusFailed, 0, 0, waitErr.Error(), true)
			s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusFailed})
		}
	}()

	return run, sess, nil
}

func (s *Server) handleListTicketRuns(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	runs, err := s.store.ListStageRuns(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleBridgeEvent(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	runID := r.PathValue("runID")

	s.terminals.mu.RLock()
	entry, ok := s.terminals.bridgeTokens[runID]
	s.terminals.mu.RUnlock()
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	gotToken := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(gotToken), []byte(entry.token)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var body struct {
		Status    string `json:"status"`
		TokensIn  int    `json:"tokens_in"`
		TokensOut int    `json:"tokens_out"`
		Error     string `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	var st board.ExecutionStatus
	finished := false
	switch body.Status {
	case "working", "running":
		st = board.StatusRunning
	case "waiting_input":
		st = board.StatusWaitingInput
	case "ready", "idle", "done":
		st = board.StatusReady
		finished = true
	case "failed":
		st = board.StatusFailed
		finished = true
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	updated, err := s.store.UpdateStageRun(r.Context(), runID, st, body.TokensIn, body.TokensOut, body.Error, finished)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.events.publish("ticket.updated", map[string]any{
		"id":               entry.ticketID,
		"execution_status": updated.Status,
	})
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	ticketID := r.PathValue("id")

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx := r.Context()

	s.terminals.mu.RLock()
	active := s.terminals.sessions[ticketID]
	s.terminals.mu.RUnlock()
	if active == nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n[SoFa] No active terminal session for this ticket yet.\r\n"))
		_ = conn.Close(websocket.StatusNormalClosure, "no session")
		return
	}

	// Subscribe BEFORE reading History so no output is lost between snapshot and stream.
	ch, unsubscribe := active.session.Subscribe()
	defer unsubscribe()

	if hist := active.session.History(); len(hist) > 0 {
		if err := conn.Write(ctx, websocket.MessageText, hist); err != nil {
			return
		}
	}

	// Read client input / resize messages in background
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Type string `json:"type"`
				Data string `json:"data"`
				Rows uint16 `json:"rows"`
				Cols uint16 `json:"cols"`
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				_, _ = active.session.Write(data)
				continue
			}
			switch msg.Type {
			case "input":
				_, _ = active.session.Write([]byte(msg.Data))
			case "resize":
				if msg.Rows > 0 && msg.Cols > 0 {
					_ = active.session.Resize(msg.Rows, msg.Cols)
				}
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-readDone:
			return
		case chunk, ok := <-ch:
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "session ended")
				return
			}
			if err := conn.Write(ctx, websocket.MessageText, chunk); err != nil {
				return
			}
		}
	}
}

func sanitizeEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func providerAPIKeyEnv(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "openai":
		return "OPENAI_API_KEY"
	case "google", "gemini":
		return "GEMINI_API_KEY"
	case "openrouter":
		return "OPENROUTER_API_KEY"
	case "mistral":
		return "MISTRAL_API_KEY"
	case "groq":
		return "GROQ_API_KEY"
	default:
		return ""
	}
}
