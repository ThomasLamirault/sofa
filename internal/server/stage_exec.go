package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/deploy"
	"github.com/ThomasLamirault/SoFa/internal/gitops"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/skills"
	"github.com/ThomasLamirault/SoFa/internal/vault"
)

func (s *Server) deployTargetForProject(ctx context.Context, project *board.Project) (*board.DeployTarget, error) {
	if project == nil {
		return nil, nil
	}
	gate, ok := project.TransitionGates[board.StageTest]
	if !ok || gate.DeployTargetID == nil || strings.TrimSpace(*gate.DeployTargetID) == "" {
		return nil, nil
	}
	target, err := s.store.GetDeployTarget(ctx, *gate.DeployTargetID)
	if err != nil {
		return nil, err
	}
	return &target, nil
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
	if t, err := s.store.GetTicket(r.Context(), ticketID); err == nil && t.Stage == board.StageDeploy && t.ProjectID != nil {
		if pr, perr := s.store.GetProject(r.Context(), *t.ProjectID); perr == nil {
			if target, targetErr := s.deployTargetForProject(r.Context(), &pr); targetErr == nil && target != nil && target.RequireConfirmation {
				// Confirmation waits for a separate HTTP approval; don't hold the response.
				go func() { _, _, _ = s.startTicketRun(context.Background(), ticketID, "") }()
				writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "ticket_id": ticketID})
				return
			}
		}
	}
	run, _, err := s.startTicketRun(r.Context(), ticketID, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

// ExecuteStageRun runs a Ticket Stage inside a Temporal Activity: persists queued status,
// acquires a column priority slot, prepares the isolated Git workspace, sends heartbeats
// continuously, pauses active-execution timeout while waiting_input (ADR-0003), releases
// the slot once the turn reaches ready (keeping the PTY session interactive), and cancels
// cleanly on Temporal cancellation.
func (s *Server) ExecuteStageRun(ctx context.Context, in orchestrator.RunStageInput) (orchestrator.RunStageResult, error) {
	return s.executeStageRun(ctx, in, recordActivityHeartbeat)
}

func (s *Server) executeStageRun(
	ctx context.Context,
	in orchestrator.RunStageInput,
	heartbeat func(context.Context, any),
) (orchestrator.RunStageResult, error) {
	// Heartbeat continuously across ALL phases (queued behind column MaxConcurrency,
	// Git workspace preparation, and active PTY execution) so Temporal never times out
	// queued activities with HEARTBEAT_TIMEOUT and delivers cancellation promptly.
	var hbPhase atomic.Value
	hbPhase.Store("queued")
	heartbeat(ctx, "queued")
	hbDone := make(chan struct{})
	hbStopped := make(chan struct{})
	go func() {
		defer close(hbStopped)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-hbDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				// If shutdown and a tick become ready together, prefer shutdown. More
				// importantly, the caller waits for this goroutine before completing
				// the activity so an in-flight heartbeat cannot race activity teardown.
				select {
				case <-hbDone:
					return
				case <-ctx.Done():
					return
				default:
					heartbeat(ctx, hbPhase.Load())
				}
			}
		}
	}()
	var stopHeartbeatOnce sync.Once
	stopHeartbeat := func() {
		stopHeartbeatOnce.Do(func() {
			close(hbDone)
			<-hbStopped
		})
	}
	defer stopHeartbeat()

	t, err := s.store.GetTicket(ctx, in.TicketID)
	if err != nil {
		return orchestrator.RunStageResult{}, err
	}
	col, err := s.store.GetColumnByID(ctx, t.ColumnID)
	if err != nil {
		return orchestrator.RunStageResult{}, err
	}

	_ = s.store.SetTicketExecutionStatus(ctx, t.ID, board.StatusQueued)
	s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusQueued})

	release, err := s.scheduler.Acquire(ctx, col.ID, col.MaxConcurrency, t.Priority, t.ColumnEnteredAt)
	if err != nil {
		return orchestrator.RunStageResult{Status: board.StatusCancelled}, err
	}
	defer func() {
		stopHeartbeat()
		release()
	}()

	if ctx.Err() != nil {
		return orchestrator.RunStageResult{Status: board.StatusCancelled}, ctx.Err()
	}

	hbPhase.Store("starting")
	run, active, err := s.startTicketRun(ctx, in.TicketID, in.SessionID)
	if err != nil {
		if ctx.Err() != nil {
			return orchestrator.RunStageResult{Status: board.StatusCancelled}, ctx.Err()
		}
		return orchestrator.RunStageResult{Status: board.StatusFailed}, fmt.Errorf("start ticket run: %w", err)
	}
	if active == nil {
		return orchestrator.RunStageResult{Status: run.Status, RunID: run.ID}, nil
	}
	hbPhase.Store(run.ID)

	timeoutLimit := time.Duration(in.TimeoutSeconds) * time.Second
	if timeoutLimit < 30*time.Second {
		timeoutLimit = time.Duration(col.TimeoutSeconds) * time.Second
	}
	if timeoutLimit < 30*time.Second {
		timeoutLimit = 30 * time.Minute
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- active.session.Wait()
	}()

	var activeElapsed time.Duration
	lastTick := time.Now()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case status := <-active.turnDoneCh:
			// Turn reached ready/failed via bridge callback; keep PTY alive for post-turn chat while freeing slot.
			if status == board.StatusFailed {
				return orchestrator.RunStageResult{Status: board.StatusFailed, RunID: run.ID}, errors.New("stage run failed")
			}
			return orchestrator.RunStageResult{Status: status, RunID: run.ID}, nil

		case waitErr := <-waitCh:
			if active.isCancelled() {
				return orchestrator.RunStageResult{Status: board.StatusCancelled, RunID: run.ID}, ctx.Err()
			}
			if waitErr != nil {
				return orchestrator.RunStageResult{Status: board.StatusFailed, RunID: run.ID}, waitErr
			}
			return orchestrator.RunStageResult{Status: board.StatusReady, RunID: run.ID}, nil

		case now := <-ticker.C:
			dt := now.Sub(lastTick)
			lastTick = now
			// Pause active-execution timeout countdown while waiting for human input (ADR-0003).
			if !active.isWaitingInput() {
				activeElapsed += dt
				if activeElapsed >= timeoutLimit {
					active.markCancelled()
					_ = active.session.Stop()
					_, _ = s.store.UpdateStageRun(context.Background(), run.ID, board.StatusFailed, 0, 0, "stage execution timeout", true)
					s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusFailed})
					return orchestrator.RunStageResult{Status: board.StatusFailed, RunID: run.ID}, errors.New("stage execution timeout")
				}
			}

		case <-ctx.Done():
			active.markCancelled()
			_ = active.session.Stop()
			_, _ = s.store.UpdateStageRun(context.Background(), run.ID, board.StatusCancelled, 0, 0, "cancelled", true)
			s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusCancelled})
			return orchestrator.RunStageResult{Status: board.StatusCancelled, RunID: run.ID}, ctx.Err()
		}
	}
}

func (s *Server) awaitDeployConfirmation(ctx context.Context, ticketID, runID string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pending := &confirmationRequest{ticketID: ticketID, result: make(chan bool, 1), cancel: cancel}
	s.terminals.mu.Lock()
	s.terminals.confirmations[runID] = pending
	s.terminals.mu.Unlock()
	defer func() {
		s.terminals.mu.Lock()
		if s.terminals.confirmations[runID] == pending {
			delete(s.terminals.confirmations, runID)
		}
		s.terminals.mu.Unlock()
	}()
	if _, err := s.store.UpdateStageRun(ctx, runID, board.StatusWaitingInput, 0, 0, "", false); err != nil {
		return err
	}
	s.events.publish("ticket.updated", map[string]any{
		"id":               ticketID,
		"execution_status": board.StatusWaitingInput,
		"run_id":           runID,
	})

	select {
	case approved := <-pending.result:
		if !approved {
			_, _ = s.store.UpdateStageRun(context.Background(), runID, board.StatusFailed, 0, 0, "deployment confirmation rejected", true)
			s.events.publish("ticket.updated", map[string]any{"id": ticketID, "execution_status": board.StatusFailed})
			return errors.New("deployment confirmation rejected")
		}
		_, err := s.store.UpdateStageRun(ctx, runID, board.StatusRunning, 0, 0, "", false)
		if err == nil {
			s.events.publish("ticket.updated", map[string]any{"id": ticketID, "execution_status": board.StatusRunning, "run_id": runID})
		}
		return err
	case <-ctx.Done():
		_, _ = s.store.UpdateStageRun(context.Background(), runID, board.StatusCancelled, 0, 0, "cancelled", true)
		s.events.publish("ticket.updated", map[string]any{"id": ticketID, "execution_status": board.StatusCancelled})
		return ctx.Err()
	}
}

func (s *Server) startTicketRun(ctx context.Context, ticketID, sessionID string) (board.StageRun, *activeSession, error) {
	t, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return board.StageRun{}, nil, fmt.Errorf("load ticket: %w", err)
	}
	if t.ArchivedAt != nil {
		return board.StageRun{}, nil, board.ErrArchived
	}
	if t.Stage == board.StageDraft {
		return board.StageRun{}, nil, board.ErrInvalidInput
	}

	col, err := s.store.GetColumnByID(ctx, t.ColumnID)
	if err != nil {
		return board.StageRun{}, nil, fmt.Errorf("load column: %w", err)
	}

	var profile board.AgentProfile
	if col.AgentProfileID != nil {
		profile, err = s.store.GetAgentProfile(ctx, *col.AgentProfileID)
		if err != nil {
			return board.StageRun{}, nil, fmt.Errorf("load agent profile: %w", err)
		}
	}

	var project *board.Project
	if t.ProjectID != nil && *t.ProjectID != "" {
		if p, projectErr := s.store.GetProject(ctx, *t.ProjectID); projectErr == nil {
			project = &p
		}
	}

	s.stopTicketSession(ticketID)

	if sessionID == "" {
		sessionID = randomHex(16)
	}
	run, err := s.store.CreateStageRun(ctx, t.ID, t.Stage, col.AgentProfileID, sessionID)
	if err != nil {
		return board.StageRun{}, nil, fmt.Errorf("create stage run: %w", err)
	}
	var deployTarget *board.DeployTarget
	if t.Stage == board.StageDeploy {
		deployTarget, err = s.deployTargetForProject(ctx, project)
		if err != nil {
			_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
			return board.StageRun{}, nil, fmt.Errorf("load project deploy target: %w", err)
		}
		if deployTarget == nil {
			const message = "deployment is not configured for this project"
			failedRun, _ := s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, message, true)
			return failedRun, nil, errors.New(message)
		}
	}

	env := map[string]string{
		"SOFA_TICKET_ID": t.ID,
		"SOFA_STAGE":     string(t.Stage),
		"SOFA_RUN_ID":    run.ID,
	}

	var secretValues []string
	var githubToken string
	if s.vault != nil {
		var secretNames []string
		if t.Stage != board.StageDeploy {
			secretNames = append(secretNames, profile.AllowedSecrets...)
		}
		if profile.APIKeySecretName != "" {
			secretNames = append(secretNames, profile.APIKeySecretName)
		}
		for _, name := range secretNames {
			val, err := s.vault.GetSecret(ctx, name)
			if err != nil || val == "" {
				continue
			}
			secretValues = append(secretValues, val)
			env["SOFA_SECRET_"+board.SanitizeEnvName(name)] = val
			if name == profile.APIKeySecretName {
				if apiVar := providerAPIKeyEnv(profile.Provider); apiVar != "" {
					env[apiVar] = val
				}
			}
			if strings.Contains(strings.ToLower(name), "github") {
				githubToken = val
			}
		}
	}

	effectiveRepo := strings.TrimSpace(t.Repository)
	var projectVarEnvNames []string
	if project != nil {
		if strings.TrimSpace(project.Repository) != "" {
			effectiveRepo = strings.TrimSpace(project.Repository)
		}
		env["SOFA_PROJECT_ID"] = project.ID
		env["SOFA_PROJECT_NAME"] = project.Name
		if s.vault != nil {
			for _, varName := range project.VariableNames {
				val, vErr := s.vault.GetProjectVariable(ctx, project.ID, varName)
				if vErr != nil || val == "" {
					continue
				}
				secretValues = append(secretValues, val)
				sanitized := board.SanitizeEnvName(varName)
				env["SOFA_PROJECT_VAR_"+sanitized] = val
				if !isProtectedEnvName(sanitized) {
					env[sanitized] = val
					projectVarEnvNames = append(projectVarEnvNames, sanitized)
				} else {
					projectVarEnvNames = append(projectVarEnvNames, "SOFA_PROJECT_VAR_"+sanitized)
				}
				if githubToken == "" && strings.Contains(strings.ToLower(varName), "github") {
					githubToken = val
				}
			}
		}
	}

	reposRoot := os.Getenv("SOFA_REPOSITORIES_ROOT")
	if appSettings, err := s.store.GetSettings(ctx); err == nil && strings.TrimSpace(appSettings.RepositoriesRoot) != "" {
		reposRoot = appSettings.RepositoriesRoot
	}

	ws, err := s.workspaces.PrepareWithRoot(ctx, t.ID, t.Title, effectiveRepo, reposRoot, gitops.GitHubAuthEnv(githubToken))
	if err != nil {
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, fmt.Errorf("prepare workspace: %w", err)
	}
	_ = s.store.UpdateTicketDelivery(ctx, t.ID, ws.Branch, "", nil)

	artifactDir, err := s.workspaces.RunArtifactDir(t.ID, run.ID)
	if err != nil {
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, fmt.Errorf("prepare artifact directory: %w", err)
	}

	latestArtifacts, _ := s.store.LatestArtifactsByKind(ctx, t.ID)

	// Deterministic Go fallback on Done when no AgentProfile is assigned
	if t.Stage == board.StageDone && col.AgentProfileID == nil {
		runs, _ := s.store.ListStageRuns(ctx, t.ID)
		freshTicket, _ := s.store.GetTicket(ctx, t.ID)
		report := buildDeterministicFinalReport(freshTicket, latestArtifacts, runs)
		reportPath := filepath.Join(artifactDir, ArtifactFinalReport)
		_ = os.WriteFile(reportPath, []byte(report), 0o644)
		_, _ = s.store.SaveArtifact(ctx, t.ID, run.ID, board.StageDone, ArtifactFinalReport, reportPath, report)
		updatedRun, _ := s.store.UpdateStageRun(ctx, run.ID, board.StatusReady, 0, 0, "", true)
		s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusReady})
		return updatedRun, nil, nil
	}

	bridgeToken := randomHex(24)
	s.terminals.mu.Lock()
	s.terminals.bridgeTokens[run.ID] = bridgeEntry{ticketID: t.ID, token: bridgeToken}
	s.terminals.mu.Unlock()

	env["SOFA_ARTIFACTS_DIR"] = artifactDir
	env["SOFA_BRANCH"] = ws.Branch
	env["SOFA_BRIDGE_URL"] = fmt.Sprintf("%s/api/internal/runs/%s/events", s.getBridgeBaseURL(), run.ID)
	env["SOFA_BUG_TICKET_URL"] = fmt.Sprintf("%s/api/internal/runs/%s/bug-tickets", s.getBridgeBaseURL(), run.ID)
	env["SOFA_BRIDGE_TOKEN"] = bridgeToken

	failDeployRuntime := func(err error) (board.StageRun, *activeSession, error) {
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusFailed})
		return board.StageRun{}, nil, err
	}
	deployCleanup := func() {}
	var deployPrompt string
	if t.Stage == board.StageDeploy && deployTarget != nil {
		var fetcher deploy.SecretFetcher
		allRedactionSecrets := append([]string(nil), secretValues...)
		if s.vault != nil {
			fetcher = s.vault.GetSecret
			vaultSecrets, listErr := s.allVaultSecretValues(ctx)
			if listErr != nil {
				if !errors.Is(listErr, vault.ErrLocked) || len(deployTarget.AllowedSecrets) > 0 {
					return failDeployRuntime(errors.New("unable to enumerate Vault secrets for deploy redaction"))
				}
			} else {
				allRedactionSecrets = append(allRedactionSecrets, vaultSecrets...)
			}
		}
		rt, cleanup, rtErr := deploy.PrepareRuntime(ctx, *deployTarget, fetcher, allRedactionSecrets...)
		if rtErr != nil {
			return failDeployRuntime(rtErr)
		}
		deployCleanup = cleanup
		if deployTarget.RequireConfirmation {
			// Block the agent (and deployment credentials) until a human approves.
			if err := s.awaitDeployConfirmation(ctx, t.ID, run.ID); err != nil {
				deployCleanup()
				return board.StageRun{}, nil, err
			}
		}
		deployPrompt = rt.PromptContext
		for k, v := range rt.Env {
			env[k] = v
		}
		secretValues = append(secretValues, rt.SecretValues...)
	}

	activeSkillsPrompt, activeSkillNames := skills.BuildActiveSkillsPrompt(profile.SelectedSkills)

	var sysPromptParts []string
	if def := defaultStagePrompt(t.Stage, artifactDir); def != "" {
		sysPromptParts = append(sysPromptParts, def)
	}
	if col.StagePrompt != "" {
		sysPromptParts = append(sysPromptParts, col.StagePrompt)
	}
	if profile.SystemPrompt != "" {
		sysPromptParts = append(sysPromptParts, profile.SystemPrompt)
	}
	if activeSkillsPrompt != "" {
		sysPromptParts = append(sysPromptParts, activeSkillsPrompt)
	}
	if deployPrompt != "" {
		sysPromptParts = append(sysPromptParts, deployPrompt)
	}

	var initialBuilder strings.Builder
	if len(activeSkillNames) > 0 {
		fmt.Fprintf(&initialBuilder, "ActiveSkills (MANDATORY — apply immediately using their full workflow): %s\n", strings.Join(activeSkillNames, ", "))
	}
	fmt.Fprintf(&initialBuilder, "Ticket: %s\nStage: %s\nRepository: %s\nBranch: %s\nArtifactsDir: %s\n",
		t.Title, t.Stage, effectiveRepo, ws.Branch, artifactDir)
	if project != nil {
		fmt.Fprintf(&initialBuilder, "Project: %s\n", project.Name)
		if project.Description != "" {
			fmt.Fprintf(&initialBuilder, "ProjectDescription: %s\n", project.Description)
		}
		if len(projectVarEnvNames) > 0 {
			fmt.Fprintf(&initialBuilder, "ProjectVariables (available as environment variables for testing/deployment): %s\n", strings.Join(projectVarEnvNames, ", "))
		}
	}
	fmt.Fprintf(&initialBuilder, "\n%s", t.Description)
	if decisions, dErr := s.store.ListGateDecisions(ctx, t.ID); dErr == nil && len(decisions) > 0 {
		latest := decisions[0]
		if latest.Verdict == board.VerdictReject && latest.ToStage == t.Stage && strings.TrimSpace(latest.Reason) != "" {
			fmt.Fprintf(&initialBuilder, "\n\n## Transition Gate Rejection Feedback\nThis ticket was bounced back from %s to %s by the %s gate (confidence %.0f%%):\n%s",
				latest.FromStage, latest.ToStage, latest.Engine, latest.Confidence*100, latest.Reason)
		}
	}
	if handoff := buildStageHandoffContext(t.Stage, latestArtifacts); handoff != "" {
		fmt.Fprintf(&initialBuilder, "\n\n%s", handoff)
	}

	logFilePath := filepath.Join(filepath.Dir(artifactDir), "terminal.log")
	systemPrompt := deploy.RedactSecretValues(strings.Join(sysPromptParts, "\n\n"), secretValues)
	initialPrompt := deploy.RedactSecretValues(initialBuilder.String(), secretValues)
	sess, err := s.runner.Start(context.Background(), runner.RunSpec{
		RunID:        run.ID,
		SessionID:    sessionID,
		SessionDir:   s.workspaces.SessionsDir(t.ID),
		LogFile:      logFilePath,
		WorkDir:      ws.RepoDir,
		Provider:     profile.Provider,
		Model:        profile.Model,
		BaseURL:      profile.BaseURL,
		Thinking:     profile.ThinkingLevel,
		Skills:       profile.SelectedSkills,
		SystemPrompt: systemPrompt,
		InitialInput: initialPrompt,
		Env:          env,
		SecretValues: secretValues,
	})
	if err != nil {
		deployCleanup()
		_, _ = s.store.UpdateStageRun(ctx, run.ID, board.StatusFailed, 0, 0, err.Error(), true)
		return board.StageRun{}, nil, fmt.Errorf("start runner: %w", err)
	}

	active := &activeSession{
		runID:        run.ID,
		ticketID:     t.ID,
		stage:        t.Stage,
		artifactDir:  artifactDir,
		repoDir:      ws.RepoDir,
		repoURL:      effectiveRepo,
		branch:       ws.Branch,
		githubToken:  githubToken,
		secretValues: append([]string(nil), secretValues...),
		tokenBudget:  profile.TokenBudget,
		session:      sess,
		turnDoneCh:   make(chan board.ExecutionStatus, 1),
	}

	s.terminals.mu.Lock()
	s.terminals.sessions[t.ID] = active
	s.terminals.mu.Unlock()

	s.events.publish("ticket.updated", map[string]any{
		"id":               t.ID,
		"execution_status": board.StatusRunning,
		"run_id":           run.ID,
	})

	go func() {
		defer deployCleanup()
		waitErr := sess.Wait()
		bg := context.Background()
		s.finalizeArtifactsAndGitOps(bg, active)

		if active.isCancelled() {
			return
		}
		if waitErr != nil {
			_, _ = s.store.UpdateStageRun(bg, run.ID, board.StatusFailed, 0, 0, waitErr.Error(), true)
			s.events.publish("ticket.updated", map[string]any{"id": t.ID, "execution_status": board.StatusFailed})
		}
	}()

	return run, active, nil
}

func (s *Server) finalizeArtifactsAndGitOps(ctx context.Context, active *activeSession) {
	active.mu.Lock()
	if active.artifactsSaved {
		active.mu.Unlock()
		return
	}
	active.artifactsSaved = true
	active.mu.Unlock()

	s.indexRunArtifacts(ctx, active.ticketID, active.runID, active.stage, active.artifactDir, active.secretValues)

	// Per ARCHITECTURE.md §5: commit, push, and Draft PR run on Implement stage only.
	if active.stage == board.StageImplement && active.repoURL != "" {
		t, err := s.store.GetTicket(ctx, active.ticketID)
		if err != nil {
			return
		}
		if syncRes, err := gitops.CommitPushAndEnsureDraftPR(ctx, gitops.SyncSpec{
			RepositoryDir: active.repoDir,
			Branch:        active.branch,
			RepositoryURL: active.repoURL,
			CommitMessage: fmt.Sprintf("sofa(implement): %s", t.Title),
			PRTitle:       t.Title,
			PRBody:        t.Description,
			GitHubToken:   active.githubToken,
		}); err == nil && syncRes.PRURL != "" {
			_ = s.store.UpdateTicketDelivery(ctx, active.ticketID, active.branch, syncRes.PRURL, nil)
			s.events.publish("ticket.updated", map[string]any{"id": active.ticketID, "pr_url": syncRes.PRURL})
		}
	}
}

func isProtectedEnvName(name string) bool {
	switch name {
	case "", "PATH", "HOME", "USER", "SHELL", "TERM", "PWD", "TMPDIR",
		"PI_CODING_AGENT_DIR", "SOFA_BRIDGE_URL", "SOFA_BUG_TICKET_URL", "SOFA_BRIDGE_TOKEN",
		"SOFA_TICKET_ID", "SOFA_STAGE", "SOFA_RUN_ID", "SOFA_ARTIFACTS_DIR",
		"SOFA_BRANCH", "SOFA_PROJECT_ID", "SOFA_PROJECT_NAME":
		return true
	default:
		return false
	}
}

func providerAPIKeyEnv(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "openai":
		return "OPENAI_API_KEY"
	case "github-copilot":
		return "COPILOT_GITHUB_TOKEN"
	case "google", "gemini":
		return "GEMINI_API_KEY"
	case "openrouter":
		return "OPENROUTER_API_KEY"
	case "mistral":
		return "MISTRAL_API_KEY"
	case "groq":
		return "GROQ_API_KEY"
	case "deepseek":
		return "DEEPSEEK_API_KEY"
	case "zai":
		return "ZAI_API_KEY"
	case "kimi":
		return "KIMI_API_KEY"
	case "qwen":
		return "QWEN_TOKEN_PLAN_API_KEY"
	case "opencode":
		return "OPENCODE_API_KEY"
	default:
		return ""
	}
}
