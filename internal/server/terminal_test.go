package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
	"github.com/coder/websocket"
)

func TestTerminalWebSocketStreamingBridgeCallbacksAndRerun(t *testing.T) {
	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}
	ctx := context.Background()
	store, err := storage.OpenForTest(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("reset store: %v", err)
	}

	// Fake pi script that posts waiting_input to SOFA_BRIDGE_URL, emits >5KB of multi-byte UTF-8
	// box-drawing chars (crossing 4KB PTY read boundaries), waits for human input, then posts ready.
	binDir := t.TempDir()
	fakePi := filepath.Join(binDir, "fake-pi")
	script := `#!/bin/sh
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"waiting_input"}' >/dev/null
awk 'BEGIN { for (i=0; i<2000; i++) printf "─"; printf "\n" }'
printf 'QUESTION: proceed?\n'
read answer
curl -s -X POST "$SOFA_BRIDGE_URL" \
  -H "Authorization: Bearer $SOFA_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"status":"ready","tokens_in":1200,"tokens_out":450}' >/dev/null
printf 'CONFIRMED:%s\n' "$answer"
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := runner.NewPiDriver(runner.PiDriverConfig{Binary: fakePi})

	dataDir := t.TempDir()
	var srv *server.Server
	var ts *httptest.Server
	srv = server.New(server.Config{
		Store:   store,
		Runner:  drv,
		DataDir: dataDir,
	})
	ts = httptest.NewServer(srv)
	defer ts.Close()
	srv.SetBridgeBaseURL(ts.URL)

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 1. Create Agent Profile and assign it to Design column
	code, raw := doJSON(http.MethodPost, "/api/agent-profiles", map[string]any{
		"name":     "Design-Bot",
		"provider": "anthropic",
		"model":    "claude-sonnet-4-5",
	})
	if code != http.StatusCreated {
		t.Fatalf("create profile: %d %s", code, raw)
	}
	var prof struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &prof)

	_, boardRaw := doJSON(http.MethodGet, "/api/board", nil)
	var b struct {
		Columns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(boardRaw, &b)
	var designColID string
	for _, c := range b.Columns {
		if c.Stage == "design" {
			designColID = c.ID
		}
	}
	code, raw = doJSON(http.MethodPatch, "/api/columns/"+designColID, map[string]any{
		"agent_profile_id": prof.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("assign profile to design: %d %s", code, raw)
	}

	// 2. Create ticket and move it to Design -> triggers StageRun
	code, raw = doJSON(http.MethodPost, "/api/tickets", map[string]any{
		"title":    "Interactive terminal ticket",
		"priority": "high",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket: %d %s", code, raw)
	}
	var ticket struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &ticket)

	code, raw = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/move", map[string]any{"stage": "design"})
	if code != http.StatusOK {
		t.Fatalf("move to design: %d %s", code, raw)
	}

	// Trigger run explicitly via rerun endpoint (or automatic on move — rerun starts a fresh StageRun)
	code, raw = doJSON(http.MethodPost, "/api/tickets/"+ticket.ID+"/rerun", nil)
	if code != http.StatusAccepted {
		t.Fatalf("POST /api/tickets/%s/rerun expected 202, got %d: %s", ticket.ID, code, raw)
	}
	var runResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &runResp)
	if runResp.ID == "" {
		t.Fatalf("expected non-empty run id, got %s", raw)
	}

	// 3. Reject unauthorized bridge callback
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/runs/"+runResp.ID+"/events", strings.NewReader(`{"status":"failed"}`))
	unauthReq.Header.Set("Authorization", "Bearer wrong-token")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong bridge token, got %d", unauthResp.StatusCode)
	}

	// 4. Connect WebSocket to /ws/tickets/{id}/terminal
	wsCtx, wsCancel := context.WithTimeout(ctx, 10*time.Second)
	defer wsCancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/tickets/" + ticket.ID + "/terminal"
	conn, _, err := websocket.Dial(wsCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial terminal ws: %v", err)
	}
	defer conn.CloseNow()

	var termOut strings.Builder
	readUntil := func(substr string) {
		t.Helper()
		for !strings.Contains(termOut.String(), substr) {
			msgType, data, err := conn.Read(wsCtx)
			if err != nil {
				t.Fatalf("ws read before %q: %v (got %q)", substr, err, termOut.String())
			}
			if msgType != websocket.MessageBinary {
				t.Fatalf("expected binary websocket frame for PTY stream to avoid RFC 6455 UTF-8 split disconnects, got %v", msgType)
			}
			termOut.Write(data)
		}
	}

	readUntil("QUESTION: proceed?")

	// Send resize + human answer over WebSocket
	_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"type":"resize","rows":40,"cols":120}`))
	if err := conn.Write(wsCtx, websocket.MessageText, []byte(`{"type":"input","data":"approved\n"}`)); err != nil {
		t.Fatalf("ws write input: %v", err)
	}

	readUntil("CONFIRMED:approved")

	// 5. Verify StageRun tokens and ticket status updated via bridge callback
	deadline := time.Now().Add(3 * time.Second)
	for {
		code, runsRaw := doJSON(http.MethodGet, "/api/tickets/"+ticket.ID+"/runs", nil)
		if code == http.StatusOK && strings.Contains(string(runsRaw), `"tokens_in":1200`) && strings.Contains(string(runsRaw), `"status":"ready"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for stage run metrics; last response (%d): %s", code, runsRaw)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 6. Reconnect a second WebSocket and verify history replay includes prior output
	conn2, _, err := websocket.Dial(wsCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial second terminal ws: %v", err)
	}
	defer conn2.CloseNow()
	_, replay, err := conn2.Read(wsCtx)
	if err != nil {
		t.Fatalf("read replay: %v", err)
	}
	if !strings.Contains(string(replay), "CONFIRMED:approved") {
		t.Fatalf("expected history replay to contain CONFIRMED:approved, got %q", string(replay))
	}

	// 7. Simulate server restart (empty in-memory sessions) -> WS replays persisted terminal.log from disk
	restartedSrv := server.New(server.Config{
		Store:   store,
		Runner:  drv,
		DataDir: dataDir,
	})
	restartedTS := httptest.NewServer(restartedSrv)
	defer restartedTS.Close()

	restartedWSURL := "ws" + strings.TrimPrefix(restartedTS.URL, "http") + "/ws/tickets/" + ticket.ID + "/terminal"
	conn3, _, err := websocket.Dial(wsCtx, restartedWSURL, nil)
	if err != nil {
		t.Fatalf("dial restarted terminal ws: %v", err)
	}
	defer conn3.CloseNow()
	var persistedOut strings.Builder
	for {
		_, chunk, err := conn3.Read(wsCtx)
		if err != nil {
			break
		}
		persistedOut.Write(chunk)
	}
	if !strings.Contains(persistedOut.String(), "CONFIRMED:approved") {
		t.Fatalf("expected persisted terminal.log replay after restart, got %q", persistedOut.String())
	}
}
