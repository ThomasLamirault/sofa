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

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/coder/websocket"
)

type activeSession struct {
	runID       string
	ticketID    string
	stage       board.Stage
	artifactDir string
	repoDir     string
	repoURL     string
	branch      string
	githubToken string
	tokenBudget int
	session     runner.Session

	mu             sync.RWMutex
	waitingInput   bool
	cancelled      bool
	artifactsSaved bool
	turnDoneOnce   sync.Once
	turnDoneCh     chan board.ExecutionStatus
}

func (a *activeSession) setWaitingInput(v bool) {
	a.mu.Lock()
	a.waitingInput = v
	a.mu.Unlock()
}

func (a *activeSession) isWaitingInput() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.waitingInput
}

func (a *activeSession) markCancelled() {
	a.mu.Lock()
	a.cancelled = true
	a.mu.Unlock()
	a.signalTurnDone(board.StatusCancelled)
}

func (a *activeSession) isCancelled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cancelled
}

func (a *activeSession) signalTurnDone(st board.ExecutionStatus) {
	a.turnDoneOnce.Do(func() {
		a.turnDoneCh <- st
		close(a.turnDoneCh)
	})
}

const maxBugTicketsPerRun = 10

type bridgeEntry struct {
	ticketID          string
	token             string
	bugTicketsCreated int
}

type confirmationRequest struct {
	ticketID string
	result   chan bool
	cancel   context.CancelFunc
}

type terminalManager struct {
	mu            sync.RWMutex
	sessions      map[string]*activeSession // ticketID -> latest session
	bridgeTokens  map[string]bridgeEntry    // runID -> auth entry
	confirmations map[string]*confirmationRequest
}

func newTerminalManager() *terminalManager {
	return &terminalManager{
		sessions:      make(map[string]*activeSession),
		bridgeTokens:  make(map[string]bridgeEntry),
		confirmations: make(map[string]*confirmationRequest),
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
	s.mux.HandleFunc("POST /api/runs/{runID}/confirmation", s.handleRunConfirmation)
	s.mux.HandleFunc("POST /api/internal/runs/{runID}/events", s.handleBridgeEvent)
	s.mux.HandleFunc("POST /api/internal/runs/{runID}/bug-tickets", s.handleCreateBugTicket)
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
	var cancelPending []context.CancelFunc
	for runID, pending := range s.terminals.confirmations {
		if pending.ticketID == ticketID {
			cancelPending = append(cancelPending, pending.cancel)
			delete(s.terminals.confirmations, runID)
		}
	}
	s.terminals.mu.Unlock()
	for _, cancel := range cancelPending {
		cancel()
	}
	if prev != nil {
		prev.markCancelled()
		_ = prev.session.Stop()
	}
}

func (s *Server) handleRunConfirmation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Approved bool `json:"approved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	runID := r.PathValue("runID")
	s.terminals.mu.Lock()
	pending := s.terminals.confirmations[runID]
	if pending == nil {
		s.terminals.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "no pending confirmation for this run"})
		return
	}
	delete(s.terminals.confirmations, runID)
	pending.result <- body.Approved
	s.terminals.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "approval recorded"})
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
	active := s.terminals.sessions[entry.ticketID]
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
	errMsg := body.Error

	switch body.Status {
	case "working", "running":
		st = board.StatusRunning
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	case "waiting_input":
		st = board.StatusWaitingInput
		if active != nil && active.runID == runID {
			active.setWaitingInput(true)
		}
	case "ready", "idle", "done":
		st = board.StatusReady
		finished = true
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	case "failed":
		st = board.StatusFailed
		finished = true
		if active != nil && active.runID == runID {
			active.setWaitingInput(false)
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	// Enforce TokenBudget if configured on the Agent Profile.
	if active != nil && active.runID == runID && active.tokenBudget > 0 && (body.TokensIn+body.TokensOut) > active.tokenBudget {
		st = board.StatusFailed
		finished = true
		errMsg = "token budget exceeded"
		active.markCancelled()
		go func(sess runner.Session) { _ = sess.Stop() }(active.session)
	}

	if active != nil && active.runID == runID && finished {
		s.finalizeArtifactsAndGitOps(r.Context(), active)
	}

	updated, err := s.store.UpdateStageRun(r.Context(), runID, st, body.TokensIn, body.TokensOut, errMsg, finished)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if active != nil && active.runID == runID && finished {
		active.signalTurnDone(st)
	}
	s.events.publish("ticket.updated", map[string]any{
		"id":               entry.ticketID,
		"execution_status": updated.Status,
	})
	if s.orchestrator == nil && finished && st == board.StatusReady && active != nil && active.runID == runID && board.IsGateableStage(active.stage) {
		ticketID := entry.ticketID
		fromStage := active.stage
		rID := runID
		go func() {
			_, _ = s.EvaluateTransitionGate(context.Background(), orchestrator.EvaluateTransitionGateInput{
				TicketID:  ticketID,
				FromStage: fromStage,
				RunID:     rID,
			})
		}()
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCreateBugTicket(w http.ResponseWriter, r *http.Request) {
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
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Priority    board.Priority `json:"priority"`
		Tags        []string       `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	title := strings.TrimSpace(body.Title)
	description := strings.TrimSpace(body.Description)
	if title == "" || description == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title and description are required"})
		return
	}
	priority := body.Priority
	if priority == "" {
		priority = board.PriorityHigh
	}
	if !priority.Valid() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid priority"})
		return
	}

	s.terminals.mu.Lock()
	curEntry, exists := s.terminals.bridgeTokens[runID]
	if !exists {
		s.terminals.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if curEntry.bugTicketsCreated >= maxBugTicketsPerRun {
		s.terminals.mu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "maximum bug tickets per run reached"})
		return
	}
	curEntry.bugTicketsCreated++
	s.terminals.bridgeTokens[runID] = curEntry
	s.terminals.mu.Unlock()

	parent, err := s.store.GetTicket(r.Context(), entry.ticketID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	if !strings.Contains(description, parent.ID) {
		description = fmt.Sprintf("%s\n\n---\nFiled automatically by Test agent for ticket %q (%s).", description, parent.Title, parent.ID)
	}

	tags := append([]string{"bug"}, body.Tags...)
	created, err := s.store.CreateTicket(r.Context(), board.CreateTicketInput{
		Title:          title,
		Description:    description,
		Priority:       priority,
		Tags:           tags,
		ProjectID:      parent.ProjectID,
		Repository:     parent.Repository,
		DeployTargetID: parent.DeployTargetID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	moved, err := s.store.MoveTicket(r.Context(), created.ID, board.StageImplement)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	if s.orchestrator != nil {
		if col, colErr := s.store.GetColumnByID(r.Context(), moved.ColumnID); colErr == nil {
			_ = s.orchestrator.OnStageMoved(r.Context(), moved, col.TimeoutSeconds)
		}
	}

	s.events.publish("ticket.created", created)
	s.events.publish("ticket.moved", moved)
	writeJSON(w, http.StatusCreated, moved)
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
		if replayed := s.readLatestPersistedLog(ctx, ticketID); len(replayed) > 0 {
			_ = conn.Write(ctx, websocket.MessageBinary, replayed)
			_ = conn.Close(websocket.StatusNormalClosure, "historical log")
			return
		}
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("\r\n[SoFa] No active terminal session for this ticket yet.\r\n"))
		_ = conn.Close(websocket.StatusNormalClosure, "no session")
		return
	}

	// Subscribe BEFORE reading History so no output is lost between snapshot and stream.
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
			if err := conn.Write(ctx, websocket.MessageBinary, chunk); err != nil {
				return
			}
		}
	}
}

func (s *Server) readLatestPersistedLog(ctx context.Context, ticketID string) []byte {
	if s.store == nil || s.workspaces == nil {
		return nil
	}
	runs, err := s.store.ListStageRuns(ctx, ticketID)
	if err != nil || len(runs) == 0 {
		return nil
	}
	latest := runs[0]
	artDir, err := s.workspaces.RunArtifactDir(ticketID, latest.ID)
	if err != nil {
		return nil
	}
	logPath := filepath.Join(filepath.Dir(artDir), "terminal.log")
	raw, err := os.ReadFile(logPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	const maxReplay = 256 * 1024
	if len(raw) > maxReplay {
		raw = raw[len(raw)-maxReplay:]
	}
	footer := fmt.Sprintf("\r\n\r\n[SoFa] Session ended (%s / %s). Click Rerun to start a new run.\r\n", latest.Stage, latest.Status)
	return append(raw, []byte(footer)...)
}
