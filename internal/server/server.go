package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/gate"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/storage"
	"github.com/ThomasLamirault/SoFa/internal/vault"
	"github.com/ThomasLamirault/SoFa/internal/workspace"
)

type StageOrchestrator interface {
	OnStageMoved(ctx context.Context, ticket board.Ticket, timeoutSeconds int) error
	OnRerun(ctx context.Context, ticket board.Ticket, timeoutSeconds int) error
	OnArchive(ctx context.Context, ticketID string) error
}

type Config struct {
	Store         *storage.Store
	Vault         *vault.Client
	Runner        runner.AgentRunner
	Workspaces    *workspace.Manager
	Orchestrator  StageOrchestrator
	GateEvaluator gate.Evaluator
	DataDir       string
	StaticFS      fs.FS
}

type Server struct {
	mux          *http.ServeMux
	store        *storage.Store
	vault        *vault.Client
	runner       runner.AgentRunner
	workspaces   *workspace.Manager
	orchestrator StageOrchestrator
	managerOrch  FactoryManagerOrchestrator
	gates        gate.Evaluator
	scheduler    *orchestrator.PriorityScheduler
	dataDir      string
	events       *eventBroker
	terminals    *terminalManager
	manager      *factoryManagerRuntime

	bridgeMu      sync.RWMutex
	bridgeBaseURL string
}

func New(cfg Config) *Server {
	mux := http.NewServeMux()
	ws := cfg.Workspaces
	if ws == nil {
		ws = workspace.NewManager(cfg.DataDir)
	}
	gates := cfg.GateEvaluator
	if gates == nil {
		gates = gate.NewRouter(nil, gate.NewLLMEvaluator())
	}
	var mgrOrch FactoryManagerOrchestrator
	if mo, ok := cfg.Orchestrator.(FactoryManagerOrchestrator); ok {
		mgrOrch = mo
	}
	s := &Server{
		mux:          mux,
		store:        cfg.Store,
		vault:        cfg.Vault,
		runner:       cfg.Runner,
		workspaces:   ws,
		orchestrator: cfg.Orchestrator,
		managerOrch:  mgrOrch,
		gates:        gates,
		scheduler:    orchestrator.NewPriorityScheduler(),
		dataDir:      cfg.DataDir,
		events:       newEventBroker(),
		terminals:    newTerminalManager(),
		manager:      newFactoryManagerRuntime(),
	}
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /api/board", s.handleGetBoard)
	mux.HandleFunc("POST /api/tickets", s.handleCreateTicket)
	mux.HandleFunc("PATCH /api/tickets/{id}", s.handleUpdateTicket)
	mux.HandleFunc("POST /api/tickets/{id}/move", s.handleMoveTicket)
	mux.HandleFunc("POST /api/tickets/{id}/archive", s.handleArchiveTicket)
	mux.HandleFunc("GET /api/archive", s.handleListArchive)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	s.registerVaultRoutes()
	s.registerSkillRoutes()
	s.registerConfigRoutes()
	s.registerProjectRoutes()
	s.registerGateRoutes()
	s.registerTerminalRoutes()
	s.registerDeliveryRoutes()
	s.registerManagerRoutes()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	if cfg.StaticFS != nil {
		mux.Handle("/", spaHandler(cfg.StaticFS))
	}
	return s
}

func spaHandler(staticFS fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(staticFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if clean != "" {
			if f, err := staticFS.Open(clean); err == nil {
				_ = f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		indexBytes, err := fs.ReadFile(staticFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexBytes)
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleGetBoard(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	q := r.URL.Query()
	filter := board.BoardFilter{
		ProjectID:  q.Get("project_id"),
		Repository: q.Get("repository"),
		Tag:        q.Get("tag"),
		Priority:   board.Priority(q.Get("priority")),
		Status:     board.ExecutionStatus(q.Get("status")),
	}
	b, err := s.store.GetDefaultBoard(r.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) handleCreateTicket(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	var in board.CreateTicketInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	t, err := s.store.CreateTicket(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.events.publish("ticket.created", t)
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleUpdateTicket(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	id := r.PathValue("id")
	var in board.UpdateTicketInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	t, err := s.store.UpdateTicket(r.Context(), id, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.events.publish("ticket.updated", t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleMoveTicket(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	id := r.PathValue("id")
	var body struct {
		Stage board.Stage `json:"stage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	t, err := s.store.MoveTicket(r.Context(), id, body.Stage)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// A move supersedes any active session or pending human confirmation in
	// every mode, including the non-Temporal fallback.
	s.stopTicketSession(id)
	if s.orchestrator != nil {
		if col, colErr := s.store.GetColumnByID(r.Context(), t.ColumnID); colErr == nil {
			_ = s.orchestrator.OnStageMoved(r.Context(), t, col.TimeoutSeconds)
		}
	}
	if t.Stage == board.StageDone {
		s.notifyTicketEnteredDone(r.Context(), t.ID)
	}
	s.events.publish("ticket.moved", t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) archiveTicketInternal(ctx context.Context, id string, deleteBranch bool) (board.Ticket, error) {
	t, err := s.store.ArchiveTicket(ctx, id)
	if err != nil {
		return board.Ticket{}, err
	}
	s.stopTicketSession(id)
	if s.orchestrator != nil {
		_ = s.orchestrator.OnArchive(ctx, id)
	}
	if s.workspaces != nil {
		if deleteBranch || s.orchestrator == nil {
			_ = s.workspaces.CleanupWorkspaceWithOptions(id, t.BranchName, deleteBranch)
		}
	}
	s.events.publish("ticket.archived", t)
	return t, nil
}

func (s *Server) handleArchiveTicket(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	id := r.PathValue("id")
	var opts struct {
		DeleteBranch bool `json:"delete_branch"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
	}
	t, err := s.archiveTicketInternal(r.Context(), id, opts.DeleteBranch)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleListArchive(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store not configured"})
		return
	}
	tickets, err := s.store.ListArchivedTickets(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tickets)
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, board.ErrInvalidInput):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, board.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, board.ErrArchived):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
