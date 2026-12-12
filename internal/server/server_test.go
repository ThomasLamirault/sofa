package server_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openIsolatedTestStore(t *testing.T) *storage.Store {
	t.Helper()

	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}
	ctx := context.Background()

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("failed to open test postgres admin pool: %v", err)
	}
	t.Cleanup(admin.Close)

	schemaSuffix := make([]byte, 12)
	if _, err := rand.Read(schemaSuffix); err != nil {
		t.Fatalf("generate isolated test schema name: %v", err)
	}
	schema := "sofa_test_" + hex.EncodeToString(schemaSuffix)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated test schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated test schema %s: %v", schema, err)
		}
	})

	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test postgres config: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema
	store, err := storage.OpenWithPoolConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("failed to open isolated test postgres store: %v", err)
	}
	t.Cleanup(store.Close)
	return store
}

func openTestServer(t *testing.T) *server.Server {
	t.Helper()
	return server.New(server.Config{Store: openIsolatedTestStore(t)})
}

func TestIsolatedTestStoresDoNotResetEachOther(t *testing.T) {
	storeA := openIsolatedTestStore(t)
	storeB := openIsolatedTestStore(t)

	input := board.CreateTicketInput{
		Title:    "ticket in an isolated test schema",
		Priority: board.PriorityMedium,
		Tags:     []string{},
	}
	ticketA, err := storeA.CreateTicket(context.Background(), input)
	if err != nil {
		t.Fatalf("create ticket in first test schema: %v", err)
	}
	ticketB, err := storeB.CreateTicket(context.Background(), input)
	if err != nil {
		t.Fatalf("create ticket in second test schema: %v", err)
	}

	if err := storeA.ResetForTest(context.Background()); err != nil {
		t.Fatalf("reset first test schema: %v", err)
	}
	if _, err := storeA.GetTicket(context.Background(), ticketA.ID); !errors.Is(err, board.ErrNotFound) {
		t.Fatalf("expected reset to remove ticket from first test schema, got %v", err)
	}
	if _, err := storeB.GetTicket(context.Background(), ticketB.ID); err != nil {
		t.Fatalf("reset in first test schema removed ticket from second schema: %v", err)
	}
}

func TestHealthEndpointReturnsOK(t *testing.T) {
	srv := server.New(server.Config{})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}
	if body.Status != "ok" {
		t.Fatalf("expected status 'ok', got %q", body.Status)
	}
}

func TestGetBoardReturnsDefaultBoardWithSixStages(t *testing.T) {
	srv := openTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var board struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Columns []struct {
			ID             string `json:"id"`
			Stage          string `json:"stage"`
			Name           string `json:"name"`
			Position       int    `json:"position"`
			MaxConcurrency int    `json:"max_concurrency"`
			TimeoutSeconds int    `json:"timeout_seconds"`
			Tickets        []any  `json:"tickets"`
		} `json:"columns"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&board); err != nil {
		t.Fatalf("failed to decode board: %v", err)
	}

	if board.ID == "" {
		t.Fatalf("expected non-empty board id")
	}

	expectedStages := []struct {
		stage string
		name  string
	}{
		{"draft", "Draft"},
		{"design", "Design"},
		{"implement", "Implement"},
		{"test", "Test"},
		{"deploy", "Deploy"},
		{"done", "Done"},
	}
	if len(board.Columns) != len(expectedStages) {
		t.Fatalf("expected %d columns, got %d", len(expectedStages), len(board.Columns))
	}
	for i, want := range expectedStages {
		col := board.Columns[i]
		if col.Stage != want.stage || col.Name != want.name || col.Position != i {
			t.Fatalf("column %d mismatch: got (%q, %q, pos=%d), want (%q, %q, pos=%d)",
				i, col.Stage, col.Name, col.Position, want.stage, want.name, i)
		}
		if col.MaxConcurrency != 1 {
			t.Fatalf("column %q expected default max_concurrency=1, got %d", col.Stage, col.MaxConcurrency)
		}
		if col.Tickets == nil {
			t.Fatalf("column %q expected empty tickets slice, got nil", col.Stage)
		}
	}
}

func TestCreateTicketPlacesItInDraftOrderedByPriority(t *testing.T) {
	srv := openTestServer(t)

	createTicket := func(payload map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/tickets", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&out)
		return rec.Code, out
	}

	// Reject empty title
	if code, _ := createTicket(map[string]any{"title": "   ", "priority": "high"}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty title, got %d", code)
	}
	// Reject invalid priority
	if code, _ := createTicket(map[string]any{"title": "Bad", "priority": "urgent"}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid priority, got %d", code)
	}

	codeLow, low := createTicket(map[string]any{
		"title":       "Low prio ticket",
		"description": "Nice to have",
		"priority":    "low",
		"tags":        []string{"chore", "docs"},
		"repository":  "https://github.com/ThomasLamirault/demo",
	})
	if codeLow != http.StatusCreated {
		t.Fatalf("expected 201 for low ticket, got %d: %v", codeLow, low)
	}

	codeHigh, high := createTicket(map[string]any{
		"title":       "High prio ticket",
		"description": "Ship ASAP",
		"priority":    "high",
		"tags":        []string{"backend"},
		"repository":  "https://github.com/ThomasLamirault/demo",
	})
	if codeHigh != http.StatusCreated {
		t.Fatalf("expected 201 for high ticket, got %d: %v", codeHigh, high)
	}
	if high["stage"] != "draft" || high["execution_status"] != "idle" {
		t.Fatalf("expected created ticket in draft/idle, got stage=%v status=%v", high["stage"], high["execution_status"])
	}

	// Verify ordering through GET /api/board (High before Low in Draft)
	req := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/board status %d", rec.Code)
	}

	var b struct {
		Columns []struct {
			Stage   string `json:"stage"`
			Tickets []struct {
				ID         string   `json:"id"`
				Title      string   `json:"title"`
				Priority   string   `json:"priority"`
				Tags       []string `json:"tags"`
				Repository string   `json:"repository"`
			} `json:"tickets"`
		} `json:"columns"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&b); err != nil {
		t.Fatalf("decode board: %v", err)
	}

	draft := b.Columns[0]
	if draft.Stage != "draft" || len(draft.Tickets) != 2 {
		t.Fatalf("expected 2 tickets in draft, got %+v", draft)
	}
	if draft.Tickets[0].Title != "High prio ticket" || draft.Tickets[1].Title != "Low prio ticket" {
		t.Fatalf("expected High before Low, got %q then %q", draft.Tickets[0].Title, draft.Tickets[1].Title)
	}
	if len(draft.Tickets[1].Tags) != 2 || draft.Tickets[1].Repository != "https://github.com/ThomasLamirault/demo" {
		t.Fatalf("expected tags and repository preserved, got %+v", draft.Tickets[1])
	}
}

func TestUpdateAndMoveTicketAcrossAnyStageIncludingReopenFromDone(t *testing.T) {
	srv := openTestServer(t)

	doJSON := func(method, path string, payload any) (int, map[string]any) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&out)
		return rec.Code, out
	}

	code, created := doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":      "Build login",
		"priority":   "medium",
		"repository": "https://github.com/ThomasLamirault/demo",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket failed: %d %v", code, created)
	}
	id := created["id"].(string)

	// Update fields
	code, updated := doJSON(http.MethodPatch, "/api/tickets/"+id, map[string]any{
		"title":       "Build OAuth login",
		"description": "Use PKCE",
		"priority":    "high",
		"tags":        []string{"auth", "security"},
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on PATCH, got %d: %v", code, updated)
	}
	if updated["title"] != "Build OAuth login" || updated["priority"] != "high" {
		t.Fatalf("unexpected updated ticket: %v", updated)
	}

	// Move Draft -> Design -> Done -> Implement (reopen from Done!)
	for _, stage := range []string{"design", "done", "implement"} {
		code, moved := doJSON(http.MethodPost, "/api/tickets/"+id+"/move", map[string]any{"stage": stage})
		if code != http.StatusOK {
			t.Fatalf("move to %s failed: %d %v", stage, code, moved)
		}
		if moved["stage"] != stage {
			t.Fatalf("expected stage %s, got %v", stage, moved["stage"])
		}
	}

	// Reject invalid stage
	if code, _ := doJSON(http.MethodPost, "/api/tickets/"+id+"/move", map[string]any{"stage": "nonexistent"}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid stage, got %d", code)
	}

	// Confirm via GET /api/board that ticket sits in implement and nowhere else
	req := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var b struct {
		Columns []struct {
			Stage   string `json:"stage"`
			Tickets []struct {
				ID string `json:"id"`
			} `json:"tickets"`
		} `json:"columns"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&b)

	for _, col := range b.Columns {
		if col.Stage == "implement" {
			if len(col.Tickets) != 1 || col.Tickets[0].ID != id {
				t.Fatalf("expected ticket %s in implement, got %+v", id, col.Tickets)
			}
		} else if len(col.Tickets) != 0 {
			t.Fatalf("expected 0 tickets in %s, got %d", col.Stage, len(col.Tickets))
		}
	}
}

func TestArchiveTicketFromAnyStageMakesItReadOnlyAndMovesToArchive(t *testing.T) {
	srv := openTestServer(t)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	code, raw := doJSON(http.MethodPost, "/api/tickets", map[string]any{"title": "Active draft", "priority": "low"})
	if code != http.StatusCreated {
		t.Fatalf("create draft: %d %s", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{"title": "Archive from implement", "priority": "high"})
	if code != http.StatusCreated {
		t.Fatalf("create second: %d %s", code, raw)
	}
	var created map[string]any
	_ = json.Unmarshal(raw, &created)
	id := created["id"].(string)

	// Move to implement, then archive directly from implement
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+id+"/move", map[string]any{"stage": "implement"})
	if code != http.StatusOK {
		t.Fatalf("move to implement: %d %s", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+id+"/archive", nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on archive, got %d: %s", code, raw)
	}
	var archived map[string]any
	_ = json.Unmarshal(raw, &archived)
	if archived["archived_at"] == nil {
		t.Fatalf("expected archived_at to be set, got %v", archived)
	}

	// Board must only contain the remaining active draft ticket
	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var b struct {
		Columns []struct {
			Stage   string `json:"stage"`
			Tickets []struct {
				ID string `json:"id"`
			} `json:"tickets"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &b)
	for _, col := range b.Columns {
		for _, tk := range col.Tickets {
			if tk.ID == id {
				t.Fatalf("archived ticket %s must not appear on active board (found in %s)", id, col.Stage)
			}
		}
	}

	// Archive endpoint must contain the archived ticket
	code, archRaw := doJSON(http.MethodGet, "/api/archive", nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/archive, got %d: %s", code, archRaw)
	}
	var archiveList []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Stage string `json:"stage"`
	}
	if err := json.Unmarshal(archRaw, &archiveList); err != nil {
		t.Fatalf("decode archive list: %v", err)
	}
	if len(archiveList) != 1 || archiveList[0].ID != id || archiveList[0].Stage != "implement" {
		t.Fatalf("unexpected archive list: %+v", archiveList)
	}

	// Archived ticket is permanently read-only: PATCH, move, and re-archive must all return 409 Conflict
	if c, _ := doJSON(http.MethodPatch, "/api/tickets/"+id, map[string]any{"title": "Nope"}); c != http.StatusConflict {
		t.Fatalf("expected 409 on PATCH archived ticket, got %d", c)
	}
	if c, _ := doJSON(http.MethodPost, "/api/tickets/"+id+"/move", map[string]any{"stage": "done"}); c != http.StatusConflict {
		t.Fatalf("expected 409 on move archived ticket, got %d", c)
	}
	if c, _ := doJSON(http.MethodPost, "/api/tickets/"+id+"/archive", nil); c != http.StatusConflict {
		t.Fatalf("expected 409 on re-archiving ticket, got %d", c)
	}
}

func TestGetBoardFiltersByRepositoryTagPriorityAndStatus(t *testing.T) {
	srv := openTestServer(t)

	post := func(payload map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/tickets", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create ticket failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	post(map[string]any{
		"title":      "API auth",
		"priority":   "high",
		"tags":       []string{"backend", "auth"},
		"repository": "github.com/ThomasLamirault/api",
	})
	post(map[string]any{
		"title":      "Web polish",
		"priority":   "low",
		"tags":       []string{"frontend"},
		"repository": "github.com/ThomasLamirault/web",
	})
	post(map[string]any{
		"title":      "API metrics",
		"priority":   "medium",
		"tags":       []string{"backend", "obs"},
		"repository": "github.com/ThomasLamirault/api",
	})

	getTitles := func(query string) []string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/board"+query, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/board%s failed: %d %s", query, rec.Code, rec.Body.String())
		}
		var b struct {
			Columns []struct {
				Tickets []struct {
					Title string `json:"title"`
				} `json:"tickets"`
			} `json:"columns"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&b); err != nil {
			t.Fatalf("decode board: %v", err)
		}
		if len(b.Columns) != 6 {
			t.Fatalf("expected 6 columns even when filtered, got %d", len(b.Columns))
		}
		var titles []string
		for _, c := range b.Columns {
			for _, tk := range c.Tickets {
				titles = append(titles, tk.Title)
			}
		}
		return titles
	}

	if got := getTitles("?repository=github.com/ThomasLamirault/web"); len(got) != 1 || got[0] != "Web polish" {
		t.Fatalf("repository filter mismatch: %v", got)
	}
	if got := getTitles("?tag=backend"); len(got) != 2 || got[0] != "API auth" || got[1] != "API metrics" {
		t.Fatalf("tag filter mismatch: %v", got)
	}
	if got := getTitles("?priority=high&tag=backend"); len(got) != 1 || got[0] != "API auth" {
		t.Fatalf("combined priority+tag filter mismatch: %v", got)
	}
	if got := getTitles("?status=running"); len(got) != 0 {
		t.Fatalf("status filter mismatch: expected 0, got %v", got)
	}
}

func TestSSEEventsStreamReceivesTicketMutations(t *testing.T) {
	srv := openTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer sseResp.Body.Close()

	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/events, got %d", sseResp.StatusCode)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	// Read SSE lines in background
	eventCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		var buf strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if strings.Contains(buf.String(), "event: ticket.created") {
					eventCh <- buf.String()
					return
				}
				buf.Reset()
				continue
			}
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}()

	// Trigger a ticket creation via HTTP
	payload := `{"title":"Realtime card","priority":"high"}`
	resp, err := http.Post(ts.URL+"/api/tickets", "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("post ticket: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	select {
	case ev := <-eventCh:
		if !strings.Contains(ev, "Realtime card") {
			t.Fatalf("expected SSE payload to mention ticket title, got:\n%s", ev)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for ticket.created SSE event")
	}
}

func TestServesEmbeddedSPAAndReturns404ForUnknownAPI(t *testing.T) {
	staticFS := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><html><body>SoFa SPA</body></html>")},
		"assets/app.js": {Data: []byte("console.log('sofa');")},
	}
	srv := server.New(server.Config{StaticFS: staticFS})

	// Root serves index.html
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SoFa SPA") {
		t.Fatalf("GET / expected SPA index, got %d %q", rec.Code, rec.Body.String())
	}

	// Static asset serves asset content
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log('sofa')") {
		t.Fatalf("GET /assets/app.js expected asset, got %d %q", rec.Code, rec.Body.String())
	}

	// Client-side SPA route falls back to index.html
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/archive", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SoFa SPA") {
		t.Fatalf("GET /archive expected SPA fallback, got %d %q", rec.Code, rec.Body.String())
	}

	// Unknown /api/* route must return 404, not index.html
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/unknown expected 404, got %d %q", rec.Code, rec.Body.String())
	}
}
