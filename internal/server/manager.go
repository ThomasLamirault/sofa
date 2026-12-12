package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/skills"
	"github.com/coder/websocket"
)

const (
	maxRetainedManagerRuns    = 50
	managerChatActiveWindow   = 60 * time.Second
	defaultManagerTimeoutSec  = 900
	defaultManagerDebounceSec = 10
)

type FactoryManagerOrchestrator interface {
	EnsureFactoryManager(ctx context.Context, cfg board.FactoryManagerConfig) error
	OnManagerConfigUpdated(ctx context.Context, cfg board.FactoryManagerConfig) error
	OnTicketEnteredDone(ctx context.Context, ticketID string) error
	TriggerManagerRunNow(ctx context.Context) error
	ListRunningTicketWorkflows(ctx context.Context) ([]orchestrator.RunningWorkflowInfo, error)
	TerminateWorkflow(ctx context.Context, workflowID, reason string) error
}

type managerActiveSession struct {
	runID       string
	runDir      string
	reportPath  string
	tokenBudget int
	session     runner.Session

	mu              sync.RWMutex
	waitingInput    bool
	cancelled       bool
	lastUserInputAt time.Time
	turnDoneOnce    sync.Once
	turnDoneCh      chan board.ManagerRunStatus
}

func (m *managerActiveSession) setWaitingInput(v bool) {
	m.mu.Lock()
	m.waitingInput = v
	m.mu.Unlock()
}

func (m *managerActiveSession) isWaitingInput() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.waitingInput
}

func (m *managerActiveSession) markUserInput() {
	m.mu.Lock()
	m.lastUserInputAt = time.Now()
	m.mu.Unlock()
}

func (m *managerActiveSession) isChatRecentlyActive() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.waitingInput {
		return true
	}
	return !m.lastUserInputAt.IsZero() && time.Since(m.lastUserInputAt) < managerChatActiveWindow
}

func (m *managerActiveSession) markCancelled() {
	m.mu.Lock()
	m.cancelled = true
	m.mu.Unlock()
	m.signalTurnDone(board.ManagerStatusCancelled)
}

func (m *managerActiveSession) signalTurnDone(st board.ManagerRunStatus) {
	m.turnDoneOnce.Do(func() {
		m.turnDoneCh <- st
		close(m.turnDoneCh)
	})
}

type factoryManagerRuntime struct {
	mu           sync.RWMutex
	running      bool
	status       board.ManagerRunStatus
	activeRunID  string
	pendingCheck bool
	session      *managerActiveSession
	bridgeTokens map[string]string // runID -> token
}

func newFactoryManagerRuntime() *factoryManagerRuntime {
	return &factoryManagerRuntime{
		status:       board.ManagerStatusIdle,
		bridgeTokens: make(map[string]string),
	}
}

func (s *Server) registerManagerRoutes() {
	s.mux.HandleFunc("GET /api/manager", s.handleGetFactoryManager)
	s.mux.HandleFunc("PATCH /api/manager/config", s.handleUpdateFactoryManagerConfig)
	s.mux.HandleFunc("POST /api/manager/run", s.handleTriggerFactoryManagerRun)
	s.mux.HandleFunc("GET /api/manager/runs/{runID}/log", s.handleGetManagerRunLog)
	s.mux.HandleFunc("POST /api/manager/proposals/{id}/approve", s.handleApproveManagerProposal)
	s.mux.HandleFunc("POST /api/manager/proposals/{id}/dismiss", s.handleDismissManagerProposal)
	s.mux.HandleFunc("POST /api/manager/proposals/approve-bulk", s.handleBulkApproveManagerProposals)
	s.mux.HandleFunc("POST /api/internal/manager/runs/{runID}/events", s.handleManagerBridgeEvent)
	s.mux.HandleFunc("POST /api/internal/manager/runs/{runID}/proposals", s.handleManagerBridgeProposal)
	s.mux.HandleFunc("GET /ws/manager/terminal", s.handleManagerTerminalWS)
}

func (s *Server) StartFactoryManager(ctx context.Context) {
	if s.store == nil || s.managerOrch == nil {
		return
	}
	cfg, err := s.store.GetFactoryManagerConfig(ctx)
	if err != nil {
		return
	}
	_ = s.managerOrch.EnsureFactoryManager(ctx, cfg)
}

func (s *Server) notifyTicketEnteredDone(ctx context.Context, ticketID string) {
	if s.store == nil || ticketID == "" {
		return
	}
	cfg, err := s.store.GetFactoryManagerConfig(ctx)
	if err != nil || !cfg.CheckOnDone {
		return
	}
	if s.managerOrch != nil {
		_ = s.managerOrch.OnTicketEnteredDone(ctx, ticketID)
		return
	}
	go func() {
		_, _ = s.ExecuteManagerCheck(context.Background(), orchestrator.RunManagerCheckInput{
			Trigger:   board.ManagerTriggerDone,
			TicketIDs: []string{ticketID},
		})
	}()
}

func (s *Server) handleGetFactoryManager(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	state, err := s.buildFactoryManagerState(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) buildFactoryManagerState(ctx context.Context) (board.FactoryManagerState, error) {
	cfg, err := s.store.GetFactoryManagerConfig(ctx)
	if err != nil {
		return board.FactoryManagerState{}, err
	}
	runs, err := s.store.ListManagerRuns(ctx, maxRetainedManagerRuns)
	if err != nil {
		return board.FactoryManagerState{}, err
	}
	proposals, err := s.store.ListManagerProposals(ctx, "")
	if err != nil {
		return board.FactoryManagerState{}, err
	}

	s.manager.mu.RLock()
	status := s.manager.status
	activeRunID := s.manager.activeRunID
	pendingCheck := s.manager.pendingCheck
	s.manager.mu.RUnlock()

	if status == board.ManagerStatusIdle && len(runs) > 0 {
		status = runs[0].Status
	}

	return board.FactoryManagerState{
		Config:       cfg,
		Status:       status,
		ActiveRunID:  activeRunID,
		PendingCheck: pendingCheck,
		Runs:         runs,
		Proposals:    proposals,
	}, nil
}

func (s *Server) handleUpdateFactoryManagerConfig(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.UpdateFactoryManagerConfigInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	cfg, err := s.store.UpdateFactoryManagerConfig(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if s.managerOrch != nil {
		_ = s.managerOrch.OnManagerConfigUpdated(r.Context(), cfg)
	}
	s.events.publish("manager.updated", map[string]any{"config": cfg})
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleTriggerFactoryManagerRun(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	if s.managerOrch != nil {
		if err := s.managerOrch.TriggerManagerRunNow(r.Context()); err != nil {
			writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
		return
	}
	// Direct synchronous/background execution when Temporal is not attached (e.g. unit/integration tests or local fallback).
	if r.URL.Query().Get("sync") == "1" {
		res, err := s.ExecuteManagerCheck(r.Context(), orchestrator.RunManagerCheckInput{
			Trigger: board.ManagerTriggerManual,
		})
		if err != nil {
			writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	go func() {
		_, _ = s.ExecuteManagerCheck(context.Background(), orchestrator.RunManagerCheckInput{
			Trigger: board.ManagerTriggerManual,
		})
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

func (s *Server) handleGetManagerRunLog(w http.ResponseWriter, r *http.Request) {
	if s.workspaces == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspaces not configured"})
		return
	}
	runID := strings.TrimSpace(r.PathValue("runID"))
	if runID == "" || strings.ContainsAny(runID, "/\\..") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	logPath := filepath.Join(s.workspaces.DataDir(), "manager", "runs", runID, "terminal.log")
	raw, err := os.ReadFile(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusOK, map[string]string{"run_id": runID, "log": ""})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	const maxLog = 256 * 1024
	if len(raw) > maxLog {
		raw = raw[len(raw)-maxLog:]
	}
	writeJSON(w, http.StatusOK, map[string]string{"run_id": runID, "log": string(raw)})
}

// --- Snapshot Collector (Deterministic Go) ---

type snapshotCommit struct {
	SHA     string `json:"sha"`
	Date    string `json:"date,omitempty"`
	Subject string `json:"subject"`
}

type snapshotBranch struct {
	Name                 string `json:"name"`
	SHA                  string `json:"sha"`
	Upstream             string `json:"upstream,omitempty"`
	CommitDate           string `json:"commit_date,omitempty"`
	Subject              string `json:"subject,omitempty"`
	Ahead                int    `json:"ahead"`
	Behind               int    `json:"behind"`
	MergedToBase         bool   `json:"merged_to_base"`
	MergedViaMergeCommit bool   `json:"merged_via_merge_commit,omitempty"`
	WorktreePath         string `json:"worktree_path,omitempty"`
}

type snapshotRepo struct {
	Repository     string           `json:"repository"`
	LocalPath      string           `json:"local_path"`
	DefaultBranch  string           `json:"default_branch"`
	Dirty          bool             `json:"dirty"`
	FetchAttempted bool             `json:"fetch_attempted"`
	FetchError     string           `json:"fetch_error,omitempty"`
	RecentCommits  []snapshotCommit `json:"recent_commits,omitempty"`
	Branches       []snapshotBranch `json:"branches"`
	Worktrees      []snapshotWT     `json:"worktrees"`
}

type snapshotWT struct {
	Path     string `json:"path"`
	Branch   string `json:"branch,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
}

type snapshotTicket struct {
	ID              string                `json:"id"`
	Title           string                `json:"title"`
	Description     string                `json:"description,omitempty"`
	Stage           board.Stage           `json:"stage"`
	Priority        board.Priority        `json:"priority"`
	ExecutionStatus board.ExecutionStatus `json:"execution_status"`
	Tags            []string              `json:"tags"`
	ProjectID       *string               `json:"project_id,omitempty"`
	ProjectName     string                `json:"project_name,omitempty"`
	Repository      string                `json:"repository,omitempty"`
	BranchName      string                `json:"branch_name,omitempty"`
	PRURL           string                `json:"pr_url,omitempty"`
	GateNeedsReview bool                  `json:"gate_needs_review,omitempty"`
	AutoRejectCount int                   `json:"auto_reject_count,omitempty"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

type snapshotWorkflow struct {
	WorkflowID string    `json:"workflow_id"`
	RunID      string    `json:"run_id,omitempty"`
	TicketID   string    `json:"ticket_id"`
	StartTime  time.Time `json:"start_time,omitempty"`
}

type factorySnapshot struct {
	CollectedAt        time.Time               `json:"collected_at"`
	Trigger            board.ManagerTrigger    `json:"trigger"`
	TriggerTicketIDs   []string                `json:"trigger_ticket_ids,omitempty"`
	StateHash          string                  `json:"state_hash"`
	Projects           []board.Project         `json:"projects"`
	ActiveTickets      []snapshotTicket        `json:"active_tickets"`
	ArchivedCount      int                     `json:"archived_count"`
	Repositories       []snapshotRepo          `json:"repositories"`
	RunningWorkflows   []snapshotWorkflow      `json:"running_workflows"`
	PendingProposals   []board.ManagerProposal `json:"pending_proposals"`
	DismissedProposals []board.ManagerProposal `json:"dismissed_proposals"`
}

func (s *Server) collectFactorySnapshot(ctx context.Context, trigger board.ManagerTrigger, triggerTicketIDs []string) (factorySnapshot, error) {
	snap := factorySnapshot{
		CollectedAt:        time.Now().UTC(),
		Trigger:            trigger,
		TriggerTicketIDs:   triggerTicketIDs,
		Projects:           []board.Project{},
		ActiveTickets:      []snapshotTicket{},
		Repositories:       []snapshotRepo{},
		RunningWorkflows:   []snapshotWorkflow{},
		PendingProposals:   []board.ManagerProposal{},
		DismissedProposals: []board.ManagerProposal{},
	}

	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return snap, err
	}
	snap.Projects = projects
	projectRepoByID := make(map[string]string, len(projects))
	for _, p := range projects {
		if strings.TrimSpace(p.Repository) != "" {
			projectRepoByID[p.ID] = strings.TrimSpace(p.Repository)
		}
	}

	b, err := s.store.GetDefaultBoard(ctx, board.BoardFilter{})
	if err != nil {
		return snap, err
	}
	for _, col := range b.Columns {
		for _, t := range col.Tickets {
			effectiveRepo := strings.TrimSpace(t.Repository)
			if effectiveRepo == "" && t.ProjectID != nil {
				effectiveRepo = projectRepoByID[*t.ProjectID]
			}
			snap.ActiveTickets = append(snap.ActiveTickets, snapshotTicket{
				ID:              t.ID,
				Title:           t.Title,
				Description:     truncateRunes(strings.TrimSpace(t.Description), 1200),
				Stage:           t.Stage,
				Priority:        t.Priority,
				ExecutionStatus: t.ExecutionStatus,
				Tags:            t.Tags,
				ProjectID:       t.ProjectID,
				ProjectName:     t.ProjectName,
				Repository:      effectiveRepo,
				BranchName:      t.BranchName,
				PRURL:           t.PRURL,
				GateNeedsReview: t.GateNeedsReview,
				AutoRejectCount: t.AutoRejectCount,
				UpdatedAt:       t.UpdatedAt,
			})
		}
	}

	if archived, aErr := s.store.ListArchivedTickets(ctx); aErr == nil {
		snap.ArchivedCount = len(archived)
	}

	if existing, pErr := s.store.ListManagerProposals(ctx, ""); pErr == nil {
		for _, p := range existing {
			switch p.Status {
			case board.ProposalStatusPending:
				snap.PendingProposals = append(snap.PendingProposals, p)
			case board.ProposalStatusDismissed:
				snap.DismissedProposals = append(snap.DismissedProposals, p)
			}
		}
	}

	reposRoot := os.Getenv("SOFA_REPOSITORIES_ROOT")
	if appSettings, err := s.store.GetSettings(ctx); err == nil && strings.TrimSpace(appSettings.RepositoriesRoot) != "" {
		reposRoot = appSettings.RepositoriesRoot
	}

	// Collect unique repositories from Projects and active Tickets.
	repoSources := make(map[string]string) // resolved local path -> original repository string
	addRepo := func(raw string) {
		if s.workspaces == nil || strings.TrimSpace(raw) == "" {
			return
		}
		localPath := s.workspaces.ResolveLocalRepoDir(raw, reposRoot)
		if localPath == "" {
			return
		}
		if _, exists := repoSources[localPath]; !exists {
			repoSources[localPath] = strings.TrimSpace(raw)
		}
	}
	for _, p := range projects {
		addRepo(p.Repository)
	}
	for _, t := range snap.ActiveTickets {
		addRepo(t.Repository)
	}

	sortedPaths := make([]string, 0, len(repoSources))
	for p := range repoSources {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)

	shouldFetch := trigger == board.ManagerTriggerDone || trigger == board.ManagerTriggerManual
	for _, localPath := range sortedPaths {
		repoSnap := inspectGitRepo(ctx, repoSources[localPath], localPath, shouldFetch)
		snap.Repositories = append(snap.Repositories, repoSnap)
	}

	if s.managerOrch != nil {
		if wfs, wfErr := s.managerOrch.ListRunningTicketWorkflows(ctx); wfErr == nil {
			for _, wf := range wfs {
				snap.RunningWorkflows = append(snap.RunningWorkflows, snapshotWorkflow{
					WorkflowID: wf.WorkflowID,
					RunID:      wf.RunID,
					TicketID:   wf.TicketID,
					StartTime:  wf.StartTime,
				})
			}
		}
	}

	snap.StateHash = computeSnapshotHash(snap)
	return snap, nil
}

func inspectGitRepo(ctx context.Context, rawRepo, localPath string, bestEffortFetch bool) snapshotRepo {
	out := snapshotRepo{
		Repository: rawRepo,
		LocalPath:  localPath,
		Branches:   []snapshotBranch{},
		Worktrees:  []snapshotWT{},
	}

	if bestEffortFetch {
		out.FetchAttempted = true
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if _, err := runGitCapture(fetchCtx, localPath, "fetch", "--prune", "--quiet"); err != nil {
			out.FetchError = err.Error()
		}
		cancel()
	}

	// Determine default branch (main or master).
	defaultBranch := "main"
	if _, err := runGitCapture(ctx, localPath, "rev-parse", "--verify", "refs/heads/main"); err != nil {
		if _, err2 := runGitCapture(ctx, localPath, "rev-parse", "--verify", "refs/heads/master"); err2 == nil {
			defaultBranch = "master"
		} else {
			defaultBranch = ""
		}
	}
	out.DefaultBranch = defaultBranch

	if st, err := runGitCapture(ctx, localPath, "status", "--porcelain"); err == nil && strings.TrimSpace(st) != "" {
		out.Dirty = true
	}

	// Worktrees
	wtByBranch := make(map[string]string)
	if wtOut, err := runGitCapture(ctx, localPath, "worktree", "list", "--porcelain"); err == nil {
		var cur snapshotWT
		flush := func() {
			if cur.Path != "" {
				out.Worktrees = append(out.Worktrees, cur)
				if cur.Branch != "" {
					wtByBranch[cur.Branch] = cur.Path
				}
			}
			cur = snapshotWT{}
		}
		for _, line := range strings.Split(wtOut, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				flush()
				continue
			}
			switch {
			case strings.HasPrefix(line, "worktree "):
				cur.Path = strings.TrimPrefix(line, "worktree ")
			case strings.HasPrefix(line, "branch "):
				cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
			case strings.HasPrefix(line, "prunable"):
				cur.Prunable = true
			}
		}
		flush()
	}

	mergedSet := make(map[string]struct{})
	mergedSecondParents := make(map[string]struct{})
	if defaultBranch != "" {
		if mOut, err := runGitCapture(ctx, localPath, "branch", "--merged", defaultBranch); err == nil {
			for _, line := range strings.Split(mOut, "\n") {
				name := strings.TrimSpace(strings.TrimLeft(line, "*+ "))
				if name != "" {
					mergedSet[name] = struct{}{}
				}
			}
		}
		if pOut, err := runGitCapture(ctx, localPath, "log", "--merges", "--format=%P", "-n", "100", defaultBranch); err == nil {
			for _, line := range strings.Split(pOut, "\n") {
				parents := strings.Fields(line)
				for i := 1; i < len(parents); i++ {
					mergedSecondParents[parents[i]] = struct{}{}
				}
			}
		}
		if logOut, err := runGitCapture(ctx, localPath, "log", "-n", "30", "--format=%h|%cI|%s", defaultBranch); err == nil {
			for _, line := range strings.Split(logOut, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				parts := strings.SplitN(line, "|", 3)
				if len(parts) < 3 {
					continue
				}
				out.RecentCommits = append(out.RecentCommits, snapshotCommit{
					SHA:     parts[0],
					Date:    parts[1],
					Subject: parts[2],
				})
			}
		}
	}

	// Branches
	fmtArg := "--format=%(refname:short)|%(objectname:short)|%(objectname)|%(upstream:short)|%(committerdate:iso-strict)|%(subject)"
	if bOut, err := runGitCapture(ctx, localPath, "for-each-ref", fmtArg, "refs/heads"); err == nil {
		for _, line := range strings.Split(bOut, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			parts := strings.SplitN(line, "|", 6)
			if len(parts) < 6 {
				continue
			}
			fullSHA := parts[2]
			_, mergedViaMerge := mergedSecondParents[fullSHA]
			br := snapshotBranch{
				Name:                 parts[0],
				SHA:                  parts[1],
				Upstream:             parts[3],
				CommitDate:           parts[4],
				Subject:              parts[5],
				MergedViaMergeCommit: mergedViaMerge,
				WorktreePath:         wtByBranch[parts[0]],
			}
			_, br.MergedToBase = mergedSet[br.Name]
			if defaultBranch != "" && br.Name != defaultBranch {
				if ab, err := runGitCapture(ctx, localPath, "rev-list", "--left-right", "--count", defaultBranch+"..."+br.Name); err == nil {
					fields := strings.Fields(ab)
					if len(fields) == 2 {
						br.Behind, _ = strconv.Atoi(fields[0])
						br.Ahead, _ = strconv.Atoi(fields[1])
					}
				}
			}
			out.Branches = append(out.Branches, br)
		}
	}

	return out
}

func runGitCapture(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func computeSnapshotHash(snap factorySnapshot) string {
	h := sha256.New()

	tickets := make([]string, 0, len(snap.ActiveTickets))
	for _, t := range snap.ActiveTickets {
		tickets = append(tickets, fmt.Sprintf("T|%s|%s|%s|%s|%s|%s",
			t.ID, t.Stage, t.ExecutionStatus, t.BranchName, strings.Join(t.Tags, ","), t.UpdatedAt.UTC().Format(time.RFC3339Nano)))
	}
	sort.Strings(tickets)
	for _, line := range tickets {
		_, _ = io.WriteString(h, line+"\n")
	}

	repos := make([]string, 0)
	for _, r := range snap.Repositories {
		for _, br := range r.Branches {
			repos = append(repos, fmt.Sprintf("B|%s|%s|%s|%v|%s", r.LocalPath, br.Name, br.SHA, br.MergedToBase, br.WorktreePath))
		}
	}
	sort.Strings(repos)
	for _, line := range repos {
		_, _ = io.WriteString(h, line+"\n")
	}

	wfs := make([]string, 0, len(snap.RunningWorkflows))
	for _, wf := range snap.RunningWorkflows {
		wfs = append(wfs, fmt.Sprintf("W|%s|%s", wf.WorkflowID, wf.RunID))
	}
	sort.Strings(wfs)
	for _, line := range wfs {
		_, _ = io.WriteString(h, line+"\n")
	}

	return hex.EncodeToString(h.Sum(nil))
}

// --- Deterministic Findings & Proposals (0-token layer) ---

func (s *Server) applyDeterministicFindings(ctx context.Context, runID string, snap factorySnapshot) (int, []string) {
	activeByID := make(map[string]snapshotTicket, len(snap.ActiveTickets))
	activeBranches := make(map[string]snapshotTicket)
	for _, t := range snap.ActiveTickets {
		activeByID[t.ID] = t
		if t.BranchName != "" {
			activeBranches[t.BranchName] = t
		}
	}

	doneTriggerSet := make(map[string]struct{}, len(snap.TriggerTicketIDs))
	for _, id := range snap.TriggerTicketIDs {
		doneTriggerSet[id] = struct{}{}
	}

	runIDPtr := &runID
	createdCount := 0
	var summaryLines []string

	// 1. Orphaned running Temporal workflows (Ticket missing or archived in Postgres).
	for _, wf := range snap.RunningWorkflows {
		if _, ok := activeByID[wf.TicketID]; ok {
			continue
		}
		_, suppressed, err := s.createProposalAndSyncTags(ctx, board.CreateManagerProposalInput{
			ManagerRunID: runIDPtr,
			Kind:         board.ProposalKindOrphanCleanup,
			Fingerprint:  fmt.Sprintf("orphan_workflow|%s", wf.WorkflowID),
			Title:        fmt.Sprintf("Terminate orphaned Temporal workflow %s", wf.WorkflowID),
			Reason:       fmt.Sprintf("Temporal workflow %q is still Running, but Ticket %s is not active in PostgreSQL (archived or deleted).", wf.WorkflowID, wf.TicketID),
			WorkflowID:   wf.WorkflowID,
		})
		if err == nil && !suppressed {
			createdCount++
			summaryLines = append(summaryLines, fmt.Sprintf("- Orphaned Temporal workflow: `%s`", wf.WorkflowID))
		}
	}

	// 2. Orphaned Git sofa/* branches & worktrees + Done ticket branch consistency.
	ticketsPrefix := ""
	if s.workspaces != nil {
		ticketsPrefix = filepath.Join(s.workspaces.DataDir(), "tickets")
	}

	for _, repo := range snap.Repositories {
		branchMap := make(map[string]snapshotBranch, len(repo.Branches))
		for _, br := range repo.Branches {
			branchMap[br.Name] = br
			if !strings.HasPrefix(br.Name, "sofa/") {
				continue
			}
			if _, ok := activeBranches[br.Name]; ok {
				continue
			}
			// Orphaned sofa/* branch (no active ticket references it).
			reason := fmt.Sprintf("Local branch %q in %s does not match any active Ticket on the Board", br.Name, repo.Repository)
			if br.MergedToBase {
				reason += fmt.Sprintf(" and is already merged into %s.", repo.DefaultBranch)
			} else {
				reason += fmt.Sprintf(" (+%d/-%d vs %s).", br.Ahead, br.Behind, repo.DefaultBranch)
			}
			if br.WorktreePath != "" {
				reason += fmt.Sprintf(" Linked worktree: %s.", br.WorktreePath)
			}
			wtPath := ""
			if br.WorktreePath != "" && (ticketsPrefix == "" || strings.HasPrefix(br.WorktreePath, ticketsPrefix)) {
				wtPath = br.WorktreePath
			}
			_, suppressed, err := s.createProposalAndSyncTags(ctx, board.CreateManagerProposalInput{
				ManagerRunID: runIDPtr,
				Kind:         board.ProposalKindOrphanCleanup,
				Fingerprint:  fmt.Sprintf("orphan_branch|%s|%s|%s", repo.LocalPath, br.Name, br.SHA),
				Title:        fmt.Sprintf("Delete orphaned branch %s", br.Name),
				Reason:       reason,
				Repository:   repo.LocalPath,
				BranchName:   br.Name,
				WorktreePath: wtPath,
			})
			if err == nil && !suppressed {
				createdCount++
				summaryLines = append(summaryLines, fmt.Sprintf("- Orphaned branch `%s` in `%s`", br.Name, repo.Repository))
			}
		}

		// Active tickets whose branch is already merged into main/master -> propose archiving;
		// Done tickets whose branch has unmerged local-only commits -> flag Needs review.
		for _, t := range snap.ActiveTickets {
			if t.BranchName == "" {
				continue
			}
			br, exists := branchMap[t.BranchName]
			if !exists {
				continue
			}
			tid := t.ID
			wtPath := ""
			if br.WorktreePath != "" && (ticketsPrefix == "" || strings.HasPrefix(br.WorktreePath, ticketsPrefix)) {
				wtPath = br.WorktreePath
			}
			if t.Stage == board.StageDone && br.MergedToBase && br.Ahead == 0 {
				_, suppressed, err := s.createProposalAndSyncTags(ctx, board.CreateManagerProposalInput{
					ManagerRunID: runIDPtr,
					Kind:         board.ProposalKindArchiveTicket,
					Fingerprint:  fmt.Sprintf("done_merged|%s|%s|%s", t.ID, br.Name, br.SHA),
					Title:        fmt.Sprintf("Archive merged Done ticket: %s", t.Title),
					Reason:       fmt.Sprintf("Ticket is in Done and its branch %q is already merged into %s. Archiving will clean up its Workspace and local branch.", br.Name, repo.DefaultBranch),
					TicketID:     &tid,
					ProjectID:    t.ProjectID,
					Repository:   repo.LocalPath,
					BranchName:   br.Name,
					WorktreePath: wtPath,
				})
				if err == nil && !suppressed {
					createdCount++
					summaryLines = append(summaryLines, fmt.Sprintf("- Merged Done ticket ready to archive: `%s` (`%s`)", t.Title, br.Name))
				}
			} else if t.Stage != board.StageDone && br.MergedToBase && br.Ahead == 0 && br.MergedViaMergeCommit {
				_, suppressed, err := s.createProposalAndSyncTags(ctx, board.CreateManagerProposalInput{
					ManagerRunID: runIDPtr,
					Kind:         board.ProposalKindArchiveTicket,
					Fingerprint:  fmt.Sprintf("active_merged|%s|%s|%s", t.ID, br.Name, br.SHA),
					Title:        fmt.Sprintf("Archive obsolete %s ticket (branch already merged): %s", t.Stage, t.Title),
					Reason:       fmt.Sprintf("Ticket is still active in %q, but its branch %q (%s) was already merged into %s with 0 commits ahead. Archiving will clean up its Workspace, branch, and workflow.", t.Stage, br.Name, br.SHA, repo.DefaultBranch),
					TicketID:     &tid,
					ProjectID:    t.ProjectID,
					Repository:   repo.LocalPath,
					BranchName:   br.Name,
					WorktreePath: wtPath,
				})
				if err == nil && !suppressed {
					createdCount++
					summaryLines = append(summaryLines, fmt.Sprintf("- Active %s ticket already merged into %s: `%s` (`%s`)", t.Stage, repo.DefaultBranch, t.Title, br.Name))
				}
			} else if t.Stage == board.StageDone {
				if _, justMovedToDone := doneTriggerSet[t.ID]; justMovedToDone && br.Ahead > 0 && br.Upstream == "" {
					_, suppressed, err := s.createProposalAndSyncTags(ctx, board.CreateManagerProposalInput{
						ManagerRunID: runIDPtr,
						Kind:         board.ProposalKindNeedsReview,
						Fingerprint:  fmt.Sprintf("done_unpushed|%s|%s|%s", t.ID, br.Name, br.SHA),
						Title:        fmt.Sprintf("Done ticket has unpushed commits: %s", t.Title),
						Reason:       fmt.Sprintf("Ticket entered Done, but branch %q has %d commit(s) ahead of %s and no pushed upstream branch.", br.Name, br.Ahead, repo.DefaultBranch),
						TicketID:     &tid,
						ProjectID:    t.ProjectID,
						Repository:   repo.LocalPath,
						BranchName:   br.Name,
					})
					if err == nil && !suppressed {
						createdCount++
						summaryLines = append(summaryLines, fmt.Sprintf("- Done ticket with unpushed commits: `%s` (`%s`)", t.Title, br.Name))
					}
				}
			}
		}
	}

	return createdCount, summaryLines
}

func (s *Server) createProposalAndSyncTags(ctx context.Context, in board.CreateManagerProposalInput) (board.ManagerProposal, bool, error) {
	p, suppressed, err := s.store.UpsertManagerProposal(ctx, in)
	if err != nil || suppressed {
		return p, suppressed, err
	}
	if p.TicketID != nil && *p.TicketID != "" {
		var tagsToAdd []string
		switch p.Kind {
		case board.ProposalKindArchiveTicket:
			tagsToAdd = []string{board.TagNeedsReview, board.TagManagerCancellation}
		case board.ProposalKindNeedsReview:
			tagsToAdd = []string{board.TagNeedsReview}
		}
		if len(tagsToAdd) > 0 {
			if updatedTicket, tErr := s.store.AddTicketTags(ctx, *p.TicketID, tagsToAdd); tErr == nil {
				s.events.publish("ticket.updated", updatedTicket)
			}
		}
	}
	s.events.publish("manager.updated", map[string]any{"proposal_id": p.ID})
	return p, false, nil
}

// --- Hybrid Execution Activity (called by FactoryManagerWorkflow or manual trigger) ---

func (s *Server) ExecuteManagerCheck(ctx context.Context, in orchestrator.RunManagerCheckInput) (orchestrator.RunManagerCheckResult, error) {
	if s.store == nil {
		return orchestrator.RunManagerCheckResult{}, errors.New("store not configured")
	}
	trigger := in.Trigger
	if trigger == "" {
		trigger = board.ManagerTriggerManual
	}

	// Never preempt an active interactive chat or in-flight Manager Run.
	s.manager.mu.Lock()
	if s.manager.running || (s.manager.session != nil && s.manager.session.isChatRecentlyActive()) {
		s.manager.pendingCheck = true
		curStatus := s.manager.status
		s.manager.mu.Unlock()
		s.events.publish("manager.updated", map[string]any{"pending_check": true, "status": curStatus})
		return orchestrator.RunManagerCheckResult{
			Status:                       curStatus,
			DeferredDueToInteractiveChat: true,
		}, nil
	}
	s.manager.running = true
	s.manager.pendingCheck = false
	s.manager.status = board.ManagerStatusRunning
	s.manager.mu.Unlock()

	defer func() {
		s.manager.mu.Lock()
		s.manager.running = false
		s.manager.mu.Unlock()
	}()

	var hbPhase atomic.Value
	hbPhase.Store("collecting")
	recordActivityHeartbeat(ctx, "collecting")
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
				recordActivityHeartbeat(ctx, hbPhase.Load())
			}
		}
	}()
	defer close(hbDone)

	cfg, err := s.store.GetFactoryManagerConfig(ctx)
	if err != nil {
		s.setManagerStatus(board.ManagerStatusFailed, "")
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusFailed}, err
	}

	snap, err := s.collectFactorySnapshot(ctx, trigger, in.TicketIDs)
	if err != nil {
		s.setManagerStatus(board.ManagerStatusFailed, "")
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusFailed}, err
	}

	var nextCheck *time.Time
	if cfg.Enabled && cfg.IntervalSeconds > 0 {
		t := time.Now().UTC().Add(time.Duration(cfg.IntervalSeconds) * time.Second)
		nextCheck = &t
	}

	var triggerTicketID *string
	if len(in.TicketIDs) > 0 && strings.TrimSpace(in.TicketIDs[0]) != "" {
		tid := in.TicketIDs[0]
		triggerTicketID = &tid
	}

	// Periodic smart skip (0 tokens) when state hash is unchanged.
	if trigger == board.ManagerTriggerPeriodic && cfg.LastStateHash != "" && cfg.LastStateHash == snap.StateHash {
		run, rErr := s.store.CreateManagerRun(ctx, trigger, triggerTicketID, snap.StateHash)
		if rErr != nil {
			s.setManagerStatus(board.ManagerStatusFailed, "")
			return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusFailed}, rErr
		}
		summary := "No changes detected since last check (AI audit skipped, 0 tokens)."
		_, _ = s.store.UpdateManagerRun(ctx, run.ID, board.ManagerStatusUnchanged, summary, "", 0, 0, "", true)
		_ = s.store.UpdateFactoryManagerCheckTimestamps(ctx, snap.StateHash, time.Now().UTC(), nextCheck)
		s.pruneOldManagerRuns(ctx)
		s.setManagerStatus(board.ManagerStatusUnchanged, run.ID)
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusUnchanged, RunID: run.ID}, nil
	}

	run, err := s.store.CreateManagerRun(ctx, trigger, triggerTicketID, snap.StateHash)
	if err != nil {
		s.setManagerStatus(board.ManagerStatusFailed, "")
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusFailed}, err
	}
	s.setManagerStatus(board.ManagerStatusRunning, run.ID)

	// Deterministic Go findings run first (0 tokens) in all modes.
	detCount, detLines := s.applyDeterministicFindings(ctx, run.ID, snap)

	// Refresh proposals in snapshot so the AI agent sees any newly created deterministic findings.
	if existing, pErr := s.store.ListManagerProposals(ctx, ""); pErr == nil {
		snap.PendingProposals = snap.PendingProposals[:0]
		snap.DismissedProposals = snap.DismissedProposals[:0]
		for _, p := range existing {
			switch p.Status {
			case board.ProposalStatusPending:
				snap.PendingProposals = append(snap.PendingProposals, p)
			case board.ProposalStatusDismissed:
				snap.DismissedProposals = append(snap.DismissedProposals, p)
			}
		}
	}

	// Deterministic-only fallback when no AgentProfile is assigned or runner is nil.
	if cfg.AgentProfileID == nil || *cfg.AgentProfileID == "" || s.runner == nil {
		report := buildDeterministicManagerReport(snap, detLines)
		summary := fmt.Sprintf("Deterministic audit complete: %d active ticket(s), %d repo(s), %d new proposal(s).",
			len(snap.ActiveTickets), len(snap.Repositories), detCount)
		_, _ = s.store.UpdateManagerRun(ctx, run.ID, board.ManagerStatusReady, summary, report, 0, 0, "", true)
		_ = s.store.UpdateFactoryManagerCheckTimestamps(ctx, snap.StateHash, time.Now().UTC(), nextCheck)
		s.pruneOldManagerRuns(ctx)
		s.setManagerStatus(board.ManagerStatusReady, run.ID)
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusReady, RunID: run.ID}, nil
	}

	// Hybrid AI Agent execution in fresh PTY session.
	hbPhase.Store("starting_agent")
	active, startErr := s.startManagerAgentSession(ctx, cfg, run, snap)
	if startErr != nil {
		_, _ = s.store.UpdateManagerRun(ctx, run.ID, board.ManagerStatusFailed, "Failed to start Factory Manager agent", "", 0, 0, startErr.Error(), true)
		_ = s.store.UpdateFactoryManagerCheckTimestamps(ctx, snap.StateHash, time.Now().UTC(), nextCheck)
		s.setManagerStatus(board.ManagerStatusFailed, run.ID)
		return orchestrator.RunManagerCheckResult{Status: board.ManagerStatusFailed, RunID: run.ID}, startErr
	}

	hbPhase.Store(run.ID)
	finalStatus := s.waitManagerTurn(ctx, active, defaultManagerTimeoutSec)

	report := readOptionalFile(active.reportPath)
	if report == "" {
		report = buildDeterministicManagerReport(snap, detLines)
	}
	summary := fmt.Sprintf("Hybrid audit (%s) finished with status %s.", trigger, finalStatus)
	_, _ = s.store.UpdateManagerRun(ctx, run.ID, finalStatus, summary, report, 0, 0, "", true)
	_ = s.store.UpdateFactoryManagerCheckTimestamps(ctx, snap.StateHash, time.Now().UTC(), nextCheck)
	s.pruneOldManagerRuns(ctx)
	s.setManagerStatus(finalStatus, run.ID)

	return orchestrator.RunManagerCheckResult{Status: finalStatus, RunID: run.ID}, nil
}

func (s *Server) setManagerStatus(st board.ManagerRunStatus, runID string) {
	s.manager.mu.Lock()
	s.manager.status = st
	if runID != "" {
		s.manager.activeRunID = runID
	}
	pending := s.manager.pendingCheck
	s.manager.mu.Unlock()
	s.events.publish("manager.updated", map[string]any{
		"status":        st,
		"active_run_id": runID,
		"pending_check": pending,
	})
}

func (s *Server) pruneOldManagerRuns(ctx context.Context) {
	deleted, err := s.store.PruneOldManagerRuns(ctx, maxRetainedManagerRuns)
	if err != nil || s.workspaces == nil {
		return
	}
	for _, id := range deleted {
		s.workspaces.RemoveManagerRunDir(id)
	}
}

func (s *Server) startManagerAgentSession(ctx context.Context, cfg board.FactoryManagerConfig, run board.ManagerRun, snap factorySnapshot) (*managerActiveSession, error) {
	profile, err := s.store.GetAgentProfile(ctx, *cfg.AgentProfileID)
	if err != nil {
		return nil, fmt.Errorf("load manager agent profile: %w", err)
	}

	runDir, err := s.workspaces.ManagerRunDir(run.ID)
	if err != nil {
		return nil, err
	}

	snapshotPath := filepath.Join(runDir, "snapshot.json")
	snapBytes, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal snapshot: %w", err)
	}
	if err := os.WriteFile(snapshotPath, snapBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write snapshot: %w", err)
	}
	reportPath := filepath.Join(runDir, "audit-report.md")

	env := map[string]string{
		"SOFA_STAGE":                 "manager",
		"SOFA_MANAGER_RUN_ID":        run.ID,
		"SOFA_SNAPSHOT_PATH":         snapshotPath,
		"SOFA_AUDIT_REPORT_PATH":     reportPath,
		"SOFA_BRIDGE_URL":            fmt.Sprintf("%s/api/internal/manager/runs/%s/events", s.getBridgeBaseURL(), run.ID),
		"SOFA_MANAGER_PROPOSALS_URL": fmt.Sprintf("%s/api/internal/manager/runs/%s/proposals", s.getBridgeBaseURL(), run.ID),
	}

	var secretValues []string
	if s.vault != nil {
		secretNames := append([]string{}, profile.AllowedSecrets...)
		if profile.APIKeySecretName != "" {
			secretNames = append(secretNames, profile.APIKeySecretName)
		}
		for _, secName := range secretNames {
			val, sErr := s.vault.GetSecret(ctx, secName)
			if sErr != nil || val == "" {
				continue
			}
			secretValues = append(secretValues, val)
			env["SOFA_SECRET_"+board.SanitizeEnvName(secName)] = val
			if secName == profile.APIKeySecretName {
				if apiVar := providerAPIKeyEnv(profile.Provider); apiVar != "" {
					env[apiVar] = val
				}
			}
		}
	}

	bridgeToken := randomHex(24)
	env["SOFA_BRIDGE_TOKEN"] = bridgeToken

	s.manager.mu.Lock()
	prev := s.manager.session
	s.manager.bridgeTokens[run.ID] = bridgeToken
	s.manager.mu.Unlock()
	if prev != nil {
		prev.markCancelled()
		_ = prev.session.Stop()
	}

	activeSkillsPrompt, activeSkillNames := skills.BuildActiveSkillsPrompt(profile.SelectedSkills)

	sysPromptParts := []string{defaultFactoryManagerSystemPrompt(snapshotPath, reportPath)}
	if strings.TrimSpace(cfg.SystemPrompt) != "" {
		sysPromptParts = append(sysPromptParts, cfg.SystemPrompt)
	}
	if strings.TrimSpace(profile.SystemPrompt) != "" {
		sysPromptParts = append(sysPromptParts, profile.SystemPrompt)
	}
	if activeSkillsPrompt != "" {
		sysPromptParts = append(sysPromptParts, activeSkillsPrompt)
	}

	initialPrompt := buildManagerInitialPrompt(snap, snapshotPath, reportPath)
	if len(activeSkillNames) > 0 {
		initialPrompt = fmt.Sprintf("ActiveSkills (MANDATORY — apply immediately): %s\n%s", strings.Join(activeSkillNames, ", "), initialPrompt)
	}
	logPath := filepath.Join(runDir, "terminal.log")
	sess, err := s.runner.Start(context.Background(), runner.RunSpec{
		RunID:        run.ID,
		SessionID:    "manager-" + run.ID,
		SessionDir:   s.workspaces.ManagerSessionsDir(),
		LogFile:      logPath,
		WorkDir:      runDir,
		Provider:     profile.Provider,
		Model:        profile.Model,
		BaseURL:      profile.BaseURL,
		Thinking:     profile.ThinkingLevel,
		Skills:       profile.SelectedSkills,
		SystemPrompt: strings.Join(sysPromptParts, "\n\n"),
		InitialInput: initialPrompt,
		Env:          env,
		SecretValues: secretValues,
	})
	if err != nil {
		return nil, err
	}

	active := &managerActiveSession{
		runID:       run.ID,
		runDir:      runDir,
		reportPath:  reportPath,
		tokenBudget: profile.TokenBudget,
		session:     sess,
		turnDoneCh:  make(chan board.ManagerRunStatus, 1),
	}

	s.manager.mu.Lock()
	s.manager.session = active
	s.manager.activeRunID = run.ID
	s.manager.mu.Unlock()

	go func() {
		waitErr := sess.Wait()
		if waitErr != nil {
			active.signalTurnDone(board.ManagerStatusFailed)
		} else {
			active.signalTurnDone(board.ManagerStatusReady)
		}
	}()

	return active, nil
}

func (s *Server) waitManagerTurn(ctx context.Context, active *managerActiveSession, timeoutSeconds int) board.ManagerRunStatus {
	if timeoutSeconds < 30 {
		timeoutSeconds = defaultManagerTimeoutSec
	}
	activeBudget := time.Duration(timeoutSeconds) * time.Second
	var activeElapsed time.Duration
	lastTick := time.Now()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			active.markCancelled()
			_ = active.session.Stop()
			return board.ManagerStatusCancelled
		case st := <-active.turnDoneCh:
			return st
		case now := <-ticker.C:
			dt := now.Sub(lastTick)
			lastTick = now
			if !active.isWaitingInput() {
				activeElapsed += dt
			}
			if activeElapsed >= activeBudget {
				active.markCancelled()
				_ = active.session.Stop()
				return board.ManagerStatusFailed
			}
		}
	}
}

func defaultFactoryManagerSystemPrompt(snapshotPath, reportPath string) string {
	return fmt.Sprintf(`You are the SoFa Factory Manager, a Board-wide consistency supervisor across all Projects, Repositories, Tickets, Git branches/worktrees, and Temporal workflows.

CRITICAL SAFETY CONTRACT (STRICTLY NON-DESTRUCTIVE):
- You MUST NEVER execute destructive commands directly via bash — NEVER run git branch -D, git worktree remove, git reset, rm -rf on repositories, psql DELETE/TRUNCATE/UPDATE, or temporal workflow terminate — NOT during scheduled checks and NOT even when the user asks you in interactive chat.
- Instead, ALWAYS submit structured proposals using the propose_manager_action tool (or POST $SOFA_MANAGER_PROPOSALS_URL with Bearer $SOFA_BRIDGE_TOKEN). The human approves proposals in the UI (single or bulk), and SoFa's Go backend executes them atomically.
- You SHOULD run read-only diagnostics inside each repository's local_path (e.g. git -C <local_path> log, git -C <local_path> status, rg / grep, reading source files) to verify whether open Tickets are still valid on main/master.

SOFA LIFECYCLE FACTS (AVOID FALSE POSITIVES):
- Active Tickets (including draft/idle tickets that moved back from another stage, or Done tickets waiting to be archived) normally keep a long-lived Temporal TicketWorkflow in Running state until archived. Do NOT create needs_review proposals solely because an active Ticket has a matching running workflow.
- Approving kind="needs_review" ONLY removes the "Needs review" tag — it does NOT archive the ticket, delete its branch, or terminate its workflow.
- Approving kind="archive_ticket" archives the ticket AND atomically cleans up its workspace, local branch, and Temporal workflow.

YOUR TASKS:
1. Read the deterministic Board/Git/Temporal snapshot at %s (which includes each ticket's title + description and each repository's local_path + recent_commits on main/master).
2. Actively verify open Tickets (especially bug tickets filed against older branches/HEADs, tickets in draft/design/implement/test, and overlapping tickets) against the CURRENT codebase on main/master in local_path:
   - Cross-check ticket descriptions and cited files/symbols against recent_commits and the actual files in local_path using read-only commands.
   - If a Ticket's reported bug is ALREADY FIXED on main/master, its feature is ALREADY IMPLEMENTED on main/master, or it is a clear duplicate of another Ticket -> submit kind="archive_ticket" (NOT needs_review) with concrete evidence in reason (commit SHA, file path checked, or surviving ticket ID). SoFa automatically adds "Needs review" + "manager cancellation" tags.
   - Reserve kind="needs_review" strictly for genuinely ambiguous situations or tickets needing human decision without archival (e.g. Done tickets with unpushed/unmerged commits, conflicting branches, repeated failures).
   - Identify any remaining orphaned branches, worktrees, or workflows not already covered -> propose kind="orphan_cleanup".
   - Respect dismissed_proposals in snapshot.json: do not re-propose dismissed items unless their state changed.
3. Write a concise Markdown summary of your audit to %s.`, snapshotPath, reportPath)
}

func buildManagerInitialPrompt(snap factorySnapshot, snapshotPath, reportPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Factory Manager audit triggered (%s).\n", snap.Trigger)
	if len(snap.TriggerTicketIDs) > 0 {
		fmt.Fprintf(&b, "Tickets that just entered Done: %s\n", strings.Join(snap.TriggerTicketIDs, ", "))
	}
	fmt.Fprintf(&b, "Summary: %d project(s), %d active ticket(s), %d repository(ies), %d running Temporal workflow(s), %d pending proposal(s), %d dismissed proposal(s).\n",
		len(snap.Projects), len(snap.ActiveTickets), len(snap.Repositories), len(snap.RunningWorkflows), len(snap.PendingProposals), len(snap.DismissedProposals))
	fmt.Fprintf(&b, "Read %s, inspect each repository's local_path on main/master (read-only) to verify whether open tickets (especially bug tickets referencing older branches/commits or overlapping topics) are already fixed or duplicated, submit archive_ticket proposals with concrete file/commit proof for confirmed obsolete/duplicate tickets via propose_manager_action, and write a concise Markdown report to %s.", snapshotPath, reportPath)
	return b.String()
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func buildDeterministicManagerReport(snap factorySnapshot, detLines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Factory Manager Audit (%s)\n\n", snap.Trigger)
	fmt.Fprintf(&b, "- **Collected at:** %s\n", snap.CollectedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Projects:** %d | **Active Tickets:** %d | **Repositories:** %d | **Running Temporal Workflows:** %d\n\n",
		len(snap.Projects), len(snap.ActiveTickets), len(snap.Repositories), len(snap.RunningWorkflows))
	if len(detLines) == 0 {
		b.WriteString("No new deterministic inconsistencies detected.\n")
	} else {
		b.WriteString("## Deterministic Findings\n")
		for _, l := range detLines {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func readOptionalFile(path string) string {
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// --- Manager Bridge API (Non-Destructive) ---

func (s *Server) authenticateManagerBridge(r *http.Request) (string, bool) {
	runID := r.PathValue("runID")
	s.manager.mu.RLock()
	expected, ok := s.manager.bridgeTokens[runID]
	s.manager.mu.RUnlock()
	if !ok || expected == "" {
		return "", false
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return "", false
	}
	return runID, true
}

func (s *Server) handleManagerBridgeEvent(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	runID, ok := s.authenticateManagerBridge(r)
	if !ok {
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

	s.manager.mu.RLock()
	active := s.manager.session
	s.manager.mu.RUnlock()

	var st board.ManagerRunStatus
	finished := false
	errMsg := body.Error

	switch body.Status {
	case "working", "running":
		st = board.ManagerStatusRunning
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	case "waiting_input":
		st = board.ManagerStatusWaitingInput
		if active != nil && active.runID == runID {
			active.setWaitingInput(true)
		}
	case "ready", "idle", "done":
		st = board.ManagerStatusReady
		finished = true
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	case "failed":
		st = board.ManagerStatusFailed
		finished = true
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	if active != nil && active.runID == runID && active.tokenBudget > 0 && (body.TokensIn+body.TokensOut) > active.tokenBudget {
		st = board.ManagerStatusFailed
		finished = true
		errMsg = "token budget exceeded"
		active.markCancelled()
		go func(sess runner.Session) { _ = sess.Stop() }(active.session)
	}

	report := ""
	if finished && active != nil && active.runID == runID {
		report = readOptionalFile(active.reportPath)
	}
	updated, err := s.store.UpdateManagerRun(r.Context(), runID, st, "", report, body.TokensIn, body.TokensOut, errMsg, finished)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.setManagerStatus(st, runID)
	if finished && active != nil && active.runID == runID {
		active.signalTurnDone(st)
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleManagerBridgeProposal(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	runID, ok := s.authenticateManagerBridge(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var in board.CreateManagerProposalInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	in.ManagerRunID = &runID

	// Enrich ticket metadata (branch / project / repo) when TicketID is provided.
	if in.TicketID != nil && strings.TrimSpace(*in.TicketID) != "" {
		t, err := s.store.GetTicket(r.Context(), strings.TrimSpace(*in.TicketID))
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if t.ArchivedAt != nil {
			writeStoreError(w, board.ErrArchived)
			return
		}
		if in.ProjectID == nil {
			in.ProjectID = t.ProjectID
		}
		if in.Repository == "" {
			in.Repository = t.Repository
		}
		if in.Repository == "" && in.ProjectID != nil && *in.ProjectID != "" {
			if proj, pErr := s.store.GetProject(r.Context(), *in.ProjectID); pErr == nil {
				in.Repository = proj.Repository
			}
		}
		if in.BranchName == "" {
			in.BranchName = t.BranchName
		}
	}

	p, suppressed, err := s.createProposalAndSyncTags(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"proposal":   p,
		"suppressed": suppressed,
	})
}

// --- Proposal Approval & Dismissal Endpoints ---

func (s *Server) approveSingleProposal(ctx context.Context, id string) (board.ManagerProposal, error) {
	p, err := s.store.GetManagerProposal(ctx, id)
	if err != nil {
		return board.ManagerProposal{}, err
	}
	if p.Status != board.ProposalStatusPending {
		return p, nil
	}

	reposRoot := os.Getenv("SOFA_REPOSITORIES_ROOT")
	if appSettings, err := s.store.GetSettings(ctx); err == nil && strings.TrimSpace(appSettings.RepositoriesRoot) != "" {
		reposRoot = appSettings.RepositoriesRoot
	}

	switch p.Kind {
	case board.ProposalKindArchiveTicket:
		if p.TicketID != nil && *p.TicketID != "" {
			archivedTicket, archErr := s.archiveTicketInternal(ctx, *p.TicketID, true)
			if archErr != nil && !errors.Is(archErr, board.ErrNotFound) && !errors.Is(archErr, board.ErrArchived) {
				return board.ManagerProposal{}, archErr
			}
			repoRef := strings.TrimSpace(p.Repository)
			if repoRef == "" {
				repoRef = strings.TrimSpace(archivedTicket.Repository)
			}
			if repoRef == "" {
				projID := p.ProjectID
				if projID == nil {
					projID = archivedTicket.ProjectID
				}
				if projID != nil && *projID != "" {
					if proj, pErr := s.store.GetProject(ctx, *projID); pErr == nil {
						repoRef = strings.TrimSpace(proj.Repository)
					}
				}
			}
			branchName := strings.TrimSpace(p.BranchName)
			if branchName == "" {
				branchName = strings.TrimSpace(archivedTicket.BranchName)
			}
			if s.workspaces != nil && repoRef != "" {
				if localDir := s.workspaces.ResolveLocalRepoDir(repoRef, reposRoot); localDir != "" {
					if p.WorktreePath != "" {
						_ = s.workspaces.RemoveOrphanWorktree(localDir, p.WorktreePath)
					}
					if branchName != "" {
						_ = s.workspaces.DeleteLocalBranch(localDir, branchName)
					}
				}
			}
			if p.WorkflowID != "" && s.managerOrch != nil {
				_ = s.managerOrch.TerminateWorkflow(ctx, p.WorkflowID, "Approved Factory Manager archive_ticket cleanup")
			}
		}

	case board.ProposalKindNeedsReview:
		if p.TicketID != nil && *p.TicketID != "" {
			if updatedTicket, err := s.store.RemoveTicketTags(ctx, *p.TicketID, []string{board.TagNeedsReview}); err == nil {
				s.events.publish("ticket.updated", updatedTicket)
			}
		}

	case board.ProposalKindOrphanCleanup:
		localDir := ""
		if s.workspaces != nil && p.Repository != "" {
			localDir = s.workspaces.ResolveLocalRepoDir(p.Repository, reposRoot)
		}
		if s.workspaces != nil && p.WorktreePath != "" {
			_ = s.workspaces.RemoveOrphanWorktree(localDir, p.WorktreePath)
		}
		if s.workspaces != nil && p.BranchName != "" && localDir != "" {
			_ = s.workspaces.DeleteLocalBranch(localDir, p.BranchName)
		}
		if p.WorkflowID != "" && s.managerOrch != nil {
			_ = s.managerOrch.TerminateWorkflow(ctx, p.WorkflowID, "Approved Factory Manager orphan cleanup")
		}
	}

	resolved, err := s.store.ResolveManagerProposal(ctx, p.ID, board.ProposalStatusApproved)
	if err != nil {
		return board.ManagerProposal{}, err
	}
	s.events.publish("manager.updated", map[string]any{"proposal_id": resolved.ID, "status": resolved.Status})
	return resolved, nil
}

func (s *Server) handleApproveManagerProposal(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	resolved, err := s.approveSingleProposal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resolved)
}

func (s *Server) handleBulkApproveManagerProposals(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if len(body.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids must not be empty"})
		return
	}
	approved := make([]board.ManagerProposal, 0, len(body.IDs))
	errs := make(map[string]string)
	for _, id := range body.IDs {
		res, err := s.approveSingleProposal(r.Context(), id)
		if err != nil {
			errs[id] = err.Error()
			continue
		}
		approved = append(approved, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"approved": approved,
		"errors":   errs,
	})
}

func (s *Server) handleDismissManagerProposal(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	id := r.PathValue("id")
	p, err := s.store.GetManagerProposal(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	resolved, err := s.store.ResolveManagerProposal(r.Context(), id, board.ProposalStatusDismissed)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	// Remove synchronized manager tags unless another pending proposal for the same ticket still needs them.
	if p.TicketID != nil && *p.TicketID != "" {
		pending, _ := s.store.ListManagerProposals(r.Context(), board.ProposalStatusPending)
		keepNeedsReview := false
		keepCancellation := false
		for _, other := range pending {
			if other.TicketID == nil || *other.TicketID != *p.TicketID {
				continue
			}
			if other.Kind == board.ProposalKindArchiveTicket {
				keepNeedsReview = true
				keepCancellation = true
			} else if other.Kind == board.ProposalKindNeedsReview {
				keepNeedsReview = true
			}
		}
		var removeTags []string
		if !keepNeedsReview {
			removeTags = append(removeTags, board.TagNeedsReview)
		}
		if !keepCancellation {
			removeTags = append(removeTags, board.TagManagerCancellation)
		}
		if len(removeTags) > 0 {
			if updatedTicket, tErr := s.store.RemoveTicketTags(r.Context(), *p.TicketID, removeTags); tErr == nil {
				s.events.publish("ticket.updated", updatedTicket)
			}
		}
	}

	s.events.publish("manager.updated", map[string]any{"proposal_id": resolved.ID, "status": resolved.Status})
	writeJSON(w, http.StatusOK, resolved)
}

// --- Interactive Manager WebSocket PTY ---

func (s *Server) handleManagerTerminalWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx := r.Context()

	s.manager.mu.RLock()
	active := s.manager.session
	s.manager.mu.RUnlock()

	if active == nil {
		if replayed := s.readLatestManagerPersistedLog(ctx); len(replayed) > 0 {
			_ = conn.Write(ctx, websocket.MessageBinary, replayed)
			_ = conn.Close(websocket.StatusNormalClosure, "historical log")
			return
		}
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("\r\n[SoFa] No active Factory Manager terminal session yet. Assign an Agent Profile and click Run check now.\r\n"))
		_ = conn.Close(websocket.StatusNormalClosure, "no session")
		return
	}

	ch, unsubscribe := active.session.Subscribe()
	defer unsubscribe()

	if hist := active.session.History(); len(hist) > 0 {
		if err := conn.Write(ctx, websocket.MessageBinary, hist); err != nil {
			return
		}
	}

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
				active.markUserInput()
				_, _ = active.session.Write(data)
				continue
			}
			switch msg.Type {
			case "input":
				active.markUserInput()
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
			if err := conn.Write(ctx, websocket.MessageBinary, chunk); err != nil {
				return
			}
		}
	}
}

func (s *Server) readLatestManagerPersistedLog(ctx context.Context) []byte {
	if s.store == nil || s.workspaces == nil {
		return nil
	}
	runs, err := s.store.ListManagerRuns(ctx, 1)
	if err != nil || len(runs) == 0 {
		return nil
	}
	latest := runs[0]
	logPath := filepath.Join(s.workspaces.DataDir(), "manager", "runs", latest.ID, "terminal.log")
	raw, err := os.ReadFile(logPath)
	if err != nil || len(raw) == 0 {
		if latest.AuditReport != "" {
			return []byte(latest.AuditReport + "\r\n")
		}
		return nil
	}
	const maxReplay = 256 * 1024
	if len(raw) > maxReplay {
		raw = raw[len(raw)-maxReplay:]
	}
	footer := fmt.Sprintf("\r\n\r\n[SoFa] Manager Run ended (%s / %s). Click Run check now to start a new check.\r\n", latest.Trigger, latest.Status)
	return append(raw, []byte(footer)...)
}
