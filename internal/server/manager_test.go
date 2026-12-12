package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/workspace"
	"github.com/coder/websocket"
)

type fakeManagerOrchestrator struct {
	mu               sync.Mutex
	runningWorkflows []orchestrator.RunningWorkflowInfo
	terminated       []string
	doneSignals      []string
	archivedTickets  []string
	configUpdates    []board.FactoryManagerConfig
	runNowCount      int
}

func (f *fakeManagerOrchestrator) OnStageMoved(_ context.Context, _ board.Ticket, _ int) error {
	return nil
}
func (f *fakeManagerOrchestrator) OnRerun(_ context.Context, _ board.Ticket, _ int) error {
	return nil
}
func (f *fakeManagerOrchestrator) OnArchive(_ context.Context, ticketID string) error {
	f.mu.Lock()
	f.archivedTickets = append(f.archivedTickets, ticketID)
	f.mu.Unlock()
	return nil
}
func (f *fakeManagerOrchestrator) EnsureFactoryManager(_ context.Context, cfg board.FactoryManagerConfig) error {
	f.mu.Lock()
	f.configUpdates = append(f.configUpdates, cfg)
	f.mu.Unlock()
	return nil
}
func (f *fakeManagerOrchestrator) OnManagerConfigUpdated(_ context.Context, cfg board.FactoryManagerConfig) error {
	f.mu.Lock()
	f.configUpdates = append(f.configUpdates, cfg)
	f.mu.Unlock()
	return nil
}
func (f *fakeManagerOrchestrator) OnTicketEnteredDone(_ context.Context, ticketID string) error {
	f.mu.Lock()
	f.doneSignals = append(f.doneSignals, ticketID)
	f.mu.Unlock()
	return nil
}
func (f *fakeManagerOrchestrator) TriggerManagerRunNow(_ context.Context) error {
	f.mu.Lock()
	f.runNowCount++
	f.mu.Unlock()
	return nil
}
func (f *fakeManagerOrchestrator) ListRunningTicketWorkflows(_ context.Context) ([]orchestrator.RunningWorkflowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]orchestrator.RunningWorkflowInfo, len(f.runningWorkflows))
	copy(out, f.runningWorkflows)
	return out, nil
}
func (f *fakeManagerOrchestrator) TerminateWorkflow(_ context.Context, workflowID, _ string) error {
	f.mu.Lock()
	f.terminated = append(f.terminated, workflowID)
	f.mu.Unlock()
	return nil
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init", "-b", "main")
	runTestGit(t, dir, "config", "user.email", "test@sofa.local")
	runTestGit(t, dir, "config", "user.name", "SoFa Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "initial")
	return dir
}

func TestFactoryManagerDeterministicAuditBulkCleanupAndPeriodicSkip(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	repoDir := initTestGitRepo(t)
	runTestGit(t, repoDir, "branch", "sofa/orphan-branch-1")

	dataDir := t.TempDir()
	wsMgr := workspace.NewManager(dataDir)
	orch := &fakeManagerOrchestrator{
		runningWorkflows: []orchestrator.RunningWorkflowInfo{
			{WorkflowID: "ticket-ghost-001", RunID: "r1", TicketID: "ghost-001"},
		},
	}

	srv := server.New(server.Config{
		Store:        store,
		Workspaces:   wsMgr,
		Orchestrator: orch,
		DataDir:      dataDir,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Create a project referencing the local test repo.
	proj, err := store.CreateProject(ctx, board.ProjectInput{
		Name:       "TestProj",
		Repository: repoDir,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	_ = proj

	// 1. Manual deterministic check (no AgentProfile assigned).
	res, err := srv.ExecuteManagerCheck(ctx, orchestrator.RunManagerCheckInput{
		Trigger: board.ManagerTriggerManual,
	})
	if err != nil {
		t.Fatalf("ExecuteManagerCheck(manual): %v", err)
	}
	if res.Status != board.ManagerStatusReady {
		t.Fatalf("expected status ready, got %q", res.Status)
	}

	// Verify GET /api/manager returns 2 orphan_cleanup proposals (branch + Temporal workflow).
	resp, err := http.Get(ts.URL + "/api/manager")
	if err != nil {
		t.Fatalf("GET /api/manager: %v", err)
	}
	var state board.FactoryManagerState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	resp.Body.Close()

	if len(state.Proposals) != 2 {
		t.Fatalf("expected 2 deterministic orphan_cleanup proposals, got %d: %+v", len(state.Proposals), state.Proposals)
	}

	// 2. Periodic check with unchanged state -> skipped at 0 tokens (status = unchanged).
	res2, err := srv.ExecuteManagerCheck(ctx, orchestrator.RunManagerCheckInput{
		Trigger: board.ManagerTriggerPeriodic,
	})
	if err != nil {
		t.Fatalf("ExecuteManagerCheck(periodic): %v", err)
	}
	if res2.Status != board.ManagerStatusUnchanged {
		t.Fatalf("expected unchanged periodic skip, got %q", res2.Status)
	}

	// 3. Bulk approve both orphan_cleanup proposals.
	ids := []string{state.Proposals[0].ID, state.Proposals[1].ID}
	bulkBody, _ := json.Marshal(map[string]any{"ids": ids})
	bulkResp, err := http.Post(ts.URL+"/api/manager/proposals/approve-bulk", "application/json", bytes.NewReader(bulkBody))
	if err != nil {
		t.Fatalf("POST approve-bulk: %v", err)
	}
	defer bulkResp.Body.Close()
	if bulkResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on approve-bulk, got %d", bulkResp.StatusCode)
	}

	// Verify orphan branch was deleted and Temporal workflow was terminated.
	branches := runTestGit(t, repoDir, "branch", "--list", "sofa/orphan-branch-1")
	if branches != "" {
		t.Fatalf("expected orphan branch to be deleted, still present: %q", branches)
	}
	orch.mu.Lock()
	terminated := append([]string{}, orch.terminated...)
	orch.mu.Unlock()
	if len(terminated) != 1 || terminated[0] != "ticket-ghost-001" {
		t.Fatalf("expected ticket-ghost-001 to be terminated, got %v", terminated)
	}
}

func TestFactoryManagerHybridAgentProposalsTagSyncDismissSuppressionAndInteractivePTY(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	repoDir := initTestGitRepo(t)
	dataDir := t.TempDir()
	wsMgr := workspace.NewManager(dataDir)
	orch := &fakeManagerOrchestrator{}

	// Create two tickets: ticketA (will get archive_ticket) and ticketB (will get needs_review & dismissed).
	ticketA, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:      "Duplicate web/dist ticket",
		Repository: repoDir,
	})
	if err != nil {
		t.Fatalf("create ticketA: %v", err)
	}
	wsA, err := wsMgr.Prepare(ctx, ticketA.ID, ticketA.Title, repoDir, nil)
	if err != nil {
		t.Fatalf("prepare workspace A: %v", err)
	}
	if err := store.UpdateTicketDelivery(ctx, ticketA.ID, wsA.Branch, "", nil); err != nil {
		t.Fatalf("set branch A: %v", err)
	}

	ticketB, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:      "Needs review ticket",
		Repository: repoDir,
	})
	if err != nil {
		t.Fatalf("create ticketB: %v", err)
	}

	// Fake pi script that submits proposals via Manager Bridge API, writes audit-report.md,
	// signals waiting_input, reads interactive human input from PTY, then signals ready.
	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi-manager")
	script := `#!/bin/sh
curl -s -X POST "$SOFA_MANAGER_PROPOSALS_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"kind":"archive_ticket","fingerprint":"dup-a","title":"Archive duplicate ticketA","reason":"Duplicate of merged fix","ticket_id":"` + ticketA.ID + `"}' >/dev/null
curl -s -X POST "$SOFA_MANAGER_PROPOSALS_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"kind":"needs_review","fingerprint":"rev-b","title":"Review ticketB","reason":"Stale draft","ticket_id":"` + ticketB.ID + `"}' >/dev/null
printf '# Manager Audit Report\nFound 2 items.\n' > "$SOFA_AUDIT_REPORT_PATH"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"waiting_input"}' >/dev/null
printf 'MANAGER_READY_FOR_CHAT\n'
read reply
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":320,"tokens_out":110}' >/dev/null
printf 'MANAGER_GOT:%s\n' "$reply"
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi})
	srv := server.New(server.Config{
		Store:        store,
		Runner:       drv,
		Workspaces:   wsMgr,
		Orchestrator: orch,
		DataDir:      dataDir,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	// Create AgentProfile and assign it to Factory Manager via PATCH /api/manager/config.
	prof, err := store.CreateAgentProfile(ctx, board.AgentProfileInput{
		Name:     "Manager-Bot",
		Provider: "anthropic",
		Model:    "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	enabled := true
	interval := 600
	cfgBody, _ := json.Marshal(board.UpdateFactoryManagerConfigInput{
		Enabled:         &enabled,
		AgentProfileID:  &prof.ID,
		IntervalSeconds: &interval,
	})
	req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/manager/config", bytes.NewReader(cfgBody))
	req.Header.Set("Content-Type", "application/json")
	cfgResp, err := http.DefaultClient.Do(req)
	if err != nil || cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/manager/config failed: %v", err)
	}
	cfgResp.Body.Close()

	// Run hybrid check in goroutine so we can interact over /ws/manager/terminal!
	resCh := make(chan orchestrator.RunManagerCheckResult, 1)
	errCh := make(chan error, 1)
	go func() {
		r, e := srv.ExecuteManagerCheck(ctx, orchestrator.RunManagerCheckInput{
			Trigger: board.ManagerTriggerManual,
		})
		resCh <- r
		errCh <- e
	}()

	// Wait until Manager enters waiting_input.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		stResp, _ := http.Get(ts.URL + "/api/manager")
		if stResp != nil {
			var st board.FactoryManagerState
			_ = json.NewDecoder(stResp.Body).Decode(&st)
			stResp.Body.Close()
			if st.Status == board.ManagerStatusWaitingInput {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	// While user is chatting (waiting_input), another check must be deferred without preempting!
	defRes, err := srv.ExecuteManagerCheck(ctx, orchestrator.RunManagerCheckInput{
		Trigger: board.ManagerTriggerPeriodic,
	})
	if err != nil || !defRes.DeferredDueToInteractiveChat {
		t.Fatalf("expected concurrent check to defer during interactive chat, got res=%+v err=%v", defRes, err)
	}

	// Connect to /ws/manager/terminal and reply to the Manager.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/manager/terminal"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial manager ws: %v", err)
	}
	defer conn.CloseNow()

	inputPayload, _ := json.Marshal(map[string]string{"type": "input", "data": "ack\n"})
	if err := conn.Write(ctx, websocket.MessageText, inputPayload); err != nil {
		t.Fatalf("ws write: %v", err)
	}

	// Wait for Manager Run to complete.
	var runRes orchestrator.RunManagerCheckResult
	select {
	case runRes = <-resCh:
		if runErr := <-errCh; runErr != nil {
			t.Fatalf("ExecuteManagerCheck failed: %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for hybrid manager check")
	}
	if runRes.Status != board.ManagerStatusReady {
		t.Fatalf("expected ready status, got %q", runRes.Status)
	}

	// Verify tags synced on ticketA and ticketB.
	freshA, err := store.GetTicket(ctx, ticketA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(freshA.Tags, board.TagNeedsReview) || !containsString(freshA.Tags, board.TagManagerCancellation) {
		t.Fatalf("expected ticketA to have both manager tags, got %v", freshA.Tags)
	}
	freshB, err := store.GetTicket(ctx, ticketB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(freshB.Tags, board.TagNeedsReview) || containsString(freshB.Tags, board.TagManagerCancellation) {
		t.Fatalf("expected ticketB to have only Needs review tag, got %v", freshB.Tags)
	}

	// Fetch proposals to get IDs.
	proposals, err := store.ListManagerProposals(ctx, board.ProposalStatusPending)
	if err != nil {
		t.Fatal(err)
	}
	var propA, propB board.ManagerProposal
	for _, p := range proposals {
		if p.Fingerprint == "dup-a" {
			propA = p
		}
		if p.Fingerprint == "rev-b" {
			propB = p
		}
	}
	if propA.ID == "" || propB.ID == "" {
		t.Fatalf("missing expected proposals: %+v", proposals)
	}

	// Dismiss propB -> removes Needs review tag AND suppresses re-proposal with same fingerprint!
	dResp, err := http.Post(ts.URL+"/api/manager/proposals/"+propB.ID+"/dismiss", "application/json", nil)
	if err != nil || dResp.StatusCode != http.StatusOK {
		t.Fatalf("dismiss propB failed: %v", err)
	}
	dResp.Body.Close()

	freshB, _ = store.GetTicket(ctx, ticketB.ID)
	if containsString(freshB.Tags, board.TagNeedsReview) {
		t.Fatalf("expected Needs review tag removed after dismiss, got %v", freshB.Tags)
	}
	_, suppressed, err := store.UpsertManagerProposal(ctx, board.CreateManagerProposalInput{
		Kind:        board.ProposalKindNeedsReview,
		Fingerprint: "rev-b",
		Title:       "Review ticketB again",
		Reason:      "Still stale",
		TicketID:    &ticketB.ID,
	})
	if err != nil || !suppressed {
		t.Fatalf("expected dismissed fingerprint to be suppressed, suppressed=%v err=%v", suppressed, err)
	}

	// Approve propA -> archives ticketA AND deletes its local branch!
	aResp, err := http.Post(ts.URL+"/api/manager/proposals/"+propA.ID+"/approve", "application/json", nil)
	if err != nil || aResp.StatusCode != http.StatusOK {
		t.Fatalf("approve propA failed: %v", err)
	}
	aResp.Body.Close()

	freshA, _ = store.GetTicket(ctx, ticketA.ID)
	if freshA.ArchivedAt == nil {
		t.Fatalf("expected ticketA to be archived after approving archive_ticket proposal")
	}
	branchAfter := runTestGit(t, repoDir, "branch", "--list", wsA.Branch)
	if branchAfter != "" {
		t.Fatalf("expected ticketA local branch %q to be deleted on archive_ticket approval, still exists", wsA.Branch)
	}

	// Moving a ticket to Done signals FactoryManagerOrchestrator.OnTicketEnteredDone.
	moveBody, _ := json.Marshal(map[string]string{"stage": "done"})
	mResp, err := http.Post(ts.URL+"/api/tickets/"+ticketB.ID+"/move", "application/json", bytes.NewReader(moveBody))
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("move ticketB to done failed: %v", err)
	}
	mResp.Body.Close()
	orch.mu.Lock()
	doneSigs := append([]string{}, orch.doneSignals...)
	orch.mu.Unlock()
	if len(doneSigs) != 1 || doneSigs[0] != ticketB.ID {
		t.Fatalf("expected OnTicketEnteredDone(%s), got %v", ticketB.ID, doneSigs)
	}
}

func TestFactoryManagerSnapshotIncludesDescriptionsRecentCommitsAndDetectsMergedActiveTicket(t *testing.T) {
	ctx := context.Background()
	store := openIsolatedTestStore(t)

	repoDir := initTestGitRepo(t)
	dataDir := t.TempDir()
	wsMgr := workspace.NewManager(dataDir)
	orch := &fakeManagerOrchestrator{}

	// Project owns the repository; tickets inherit it without setting Ticket.Repository.
	proj, err := store.CreateProject(ctx, board.ProjectInput{
		Name:       "SoFa-Main",
		Repository: repoDir,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// 1. Ticket in implement whose branch has a commit that was merged into main via --no-ff.
	mergedTicket, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:       "Obsolete bug fixed on main",
		Description: "Actual on old branch: bug in deploy.go line 80. Expected: redacted.",
		Priority:    board.PriorityHigh,
		ProjectID:   &proj.ID,
	})
	if err != nil {
		t.Fatalf("create mergedTicket: %v", err)
	}
	if _, err := store.MoveTicket(ctx, mergedTicket.ID, board.StageImplement); err != nil {
		t.Fatalf("move mergedTicket: %v", err)
	}
	wsMerged, err := wsMgr.Prepare(ctx, mergedTicket.ID, mergedTicket.Title, repoDir, nil)
	if err != nil {
		t.Fatalf("prepare workspace for mergedTicket: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsMerged.RepoDir, "fix.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, wsMerged.RepoDir, "add", "fix.txt")
	runTestGit(t, wsMerged.RepoDir, "commit", "-m", "fix(deploy): redact secrets")
	runTestGit(t, repoDir, "merge", "--no-ff", wsMerged.Branch, "-m", "Merge fix into main")
	if err := store.UpdateTicketDelivery(ctx, mergedTicket.ID, wsMerged.Branch, "", nil); err != nil {
		t.Fatalf("set branch for mergedTicket: %v", err)
	}

	// 2. Fresh ticket in design whose branch was just created at main HEAD (0 commits yet) -> must NOT be falsely flagged!
	freshTicket, err := store.CreateTicket(ctx, board.CreateTicketInput{
		Title:       "Fresh in-progress ticket",
		Description: "Work just started in design stage.",
		Priority:    board.PriorityMedium,
		ProjectID:   &proj.ID,
	})
	if err != nil {
		t.Fatalf("create freshTicket: %v", err)
	}
	if _, err := store.MoveTicket(ctx, freshTicket.ID, board.StageDesign); err != nil {
		t.Fatalf("move freshTicket: %v", err)
	}
	wsFresh, err := wsMgr.Prepare(ctx, freshTicket.ID, freshTicket.Title, repoDir, nil)
	if err != nil {
		t.Fatalf("prepare workspace for freshTicket: %v", err)
	}
	if err := store.UpdateTicketDelivery(ctx, freshTicket.ID, wsFresh.Branch, "", nil); err != nil {
		t.Fatalf("set branch for freshTicket: %v", err)
	}

	// Capture snapshot.json and CLI args passed to the Factory Manager AI agent.
	binDir := t.TempDir()
	capturedSnap := filepath.Join(binDir, "snapshot.json")
	capturedArgs := filepath.Join(binDir, "args.txt")
	fakePi := filepath.Join(binDir, "fake-pi-manager-snap")
	script := `#!/bin/sh
cp "$SOFA_SNAPSHOT_PATH" "` + capturedSnap + `"
printf '%s\n' "$@" > "` + capturedArgs + `"
printf '# Audit\nChecked.\n' > "$SOFA_AUDIT_REPORT_PATH"
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":10,"tokens_out":10}' >/dev/null
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{
		Store:        store,
		Runner:       runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi}),
		Workspaces:   wsMgr,
		Orchestrator: orch,
		DataDir:      dataDir,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	prof, err := store.CreateAgentProfile(ctx, board.AgentProfileInput{
		Name:     "Manager-Snap-Bot",
		Provider: "anthropic",
		Model:    "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	if _, err := store.UpdateFactoryManagerConfig(ctx, board.UpdateFactoryManagerConfigInput{
		AgentProfileID: &prof.ID,
	}); err != nil {
		t.Fatalf("assign manager profile: %v", err)
	}

	res, err := srv.ExecuteManagerCheck(ctx, orchestrator.RunManagerCheckInput{
		Trigger: board.ManagerTriggerManual,
	})
	if err != nil || res.Status != board.ManagerStatusReady {
		t.Fatalf("ExecuteManagerCheck failed: res=%+v err=%v", res, err)
	}

	// Verify snapshot.json contains ticket descriptions, inherited repository, and main recent_commits.
	rawSnap, err := os.ReadFile(capturedSnap)
	if err != nil {
		t.Fatalf("read captured snapshot: %v", err)
	}
	var snap struct {
		ActiveTickets []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
			Repository  string `json:"repository"`
		} `json:"active_tickets"`
		Repositories []struct {
			RecentCommits []struct {
				SHA     string `json:"sha"`
				Subject string `json:"subject"`
			} `json:"recent_commits"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(rawSnap, &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	foundDesc := false
	for _, tk := range snap.ActiveTickets {
		if tk.ID == mergedTicket.ID {
			if !strings.Contains(tk.Description, "bug in deploy.go line 80") {
				t.Fatalf("expected ticket description in snapshot, got %q", tk.Description)
			}
			if tk.Repository != repoDir {
				t.Fatalf("expected ticket snapshot to inherit project repository %q, got %q", repoDir, tk.Repository)
			}
			foundDesc = true
		}
	}
	if !foundDesc {
		t.Fatalf("mergedTicket not found in snapshot")
	}
	foundCommit := false
	for _, repo := range snap.Repositories {
		for _, c := range repo.RecentCommits {
			if strings.Contains(c.Subject, "Merge fix into main") {
				foundCommit = true
			}
		}
	}
	if !foundCommit {
		t.Fatalf("expected recent_commits on main to include merge commit, got %+v", snap.Repositories)
	}

	// Verify prompt tells agent to inspect local_path and avoid false-positive workflow alerts.
	rawArgs, _ := os.ReadFile(capturedArgs)
	if !strings.Contains(string(rawArgs), "Do NOT create needs_review proposals solely because an active Ticket has a matching running workflow") {
		t.Fatalf("expected updated Factory Manager lifecycle guidance in prompt")
	}

	// Verify deterministic layer created archive_ticket ONLY for mergedTicket (not freshTicket).
	proposals, err := store.ListManagerProposals(ctx, board.ProposalStatusPending)
	if err != nil {
		t.Fatalf("list proposals: %v", err)
	}
	if len(proposals) != 1 {
		t.Fatalf("expected exactly 1 deterministic proposal for merged non-done ticket, got %d: %+v", len(proposals), proposals)
	}
	p := proposals[0]
	if p.Kind != board.ProposalKindArchiveTicket || p.TicketID == nil || *p.TicketID != mergedTicket.ID {
		t.Fatalf("expected archive_ticket proposal for mergedTicket, got %+v", p)
	}

	// Approving the proposal archives mergedTicket AND cleans up its worktree + local branch even with empty Ticket.Repository!
	aResp, err := http.Post(ts.URL+"/api/manager/proposals/"+p.ID+"/approve", "application/json", nil)
	if err != nil || aResp.StatusCode != http.StatusOK {
		t.Fatalf("approve proposal failed: resp=%v err=%v", aResp, err)
	}
	aResp.Body.Close()

	afterMerged, err := store.GetTicket(ctx, mergedTicket.ID)
	if err != nil || afterMerged.ArchivedAt == nil {
		t.Fatalf("expected mergedTicket archived, got %+v err=%v", afterMerged, err)
	}
	if branchAfter := runTestGit(t, repoDir, "branch", "--list", wsMerged.Branch); branchAfter != "" {
		t.Fatalf("expected merged branch %q deleted after approval, still present: %q", wsMerged.Branch, branchAfter)
	}
	if _, statErr := os.Stat(wsMerged.RepoDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected merged worktree %s removed after approval", wsMerged.RepoDir)
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
