package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/gate"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
	"github.com/ThomasLamirault/SoFa/internal/runner"
	"github.com/ThomasLamirault/SoFa/internal/server"
	"github.com/ThomasLamirault/SoFa/internal/storage"
	"github.com/ThomasLamirault/SoFa/internal/vault"
	"github.com/ThomasLamirault/SoFa/internal/workspace"
	webui "github.com/ThomasLamirault/SoFa/web"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "serve":
		if err := runServe(); err != nil {
			log.Fatalf("sofa serve: %v", err)
		}
	case "unseal":
		if err := runUnseal(); err != nil {
			log.Fatalf("sofa unseal: %v", err)
		}
	default:
		log.Fatalf("unknown command %q (supported: serve, unseal)", cmd)
	}
}

func vaultAddr() string {
	if addr := os.Getenv("SOFA_OPENBAO_ADDR"); addr != "" {
		return addr
	}
	return "http://127.0.0.1:8200"
}

func runServe() error {
	dsn := os.Getenv("SOFA_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa?sslmode=disable"
	}
	addr := os.Getenv("SOFA_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	store, err := storage.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer store.Close()

	vaultClient := vault.NewClient(vaultAddr())
	if tok := os.Getenv("SOFA_OPENBAO_TOKEN"); tok != "" {
		vaultClient.SetToken(tok)
	}

	staticFS, err := webui.FS()
	if err != nil {
		return err
	}

	bridgePath := os.Getenv("SOFA_PI_BRIDGE_PATH")
	if bridgePath == "" {
		if abs, err := filepath.Abs("extensions/pi-sofa-bridge/index.ts"); err == nil {
			if _, statErr := os.Stat(abs); statErr == nil {
				bridgePath = abs
			}
		}
	}

	authFilePath := os.Getenv("SOFA_PI_AUTH_PATH")
	if authFilePath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			authFilePath = filepath.Join(home, ".pi", "agent", "auth.json")
		}
	}

	wsMgr := workspace.NewManager(os.Getenv("SOFA_DATA_DIR"))
	piDriver := runner.NewPiDriver(runner.PiDriverConfig{
		Binary:       os.Getenv("SOFA_PI_BIN"),
		BridgePath:   bridgePath,
		BinCacheDir:  filepath.Join(wsMgr.DataDir(), "pi-bin"),
		AuthFilePath: authFilePath,
	})

	temporalAddr := os.Getenv("SOFA_TEMPORAL_ADDR")
	if temporalAddr == "" {
		temporalAddr = "127.0.0.1:7233"
	}

	var stageOrch server.StageOrchestrator
	var temporalClient client.Client
	if tc, err := client.Dial(client.Options{HostPort: temporalAddr}); err != nil {
		log.Printf("WARN: Temporal unavailable at %s (%v); running without Temporal orchestration", temporalAddr, err)
	} else {
		temporalClient = tc
		defer temporalClient.Close()
		stageOrch = orchestrator.NewTemporalOrchestrator(temporalClient)
	}

	layaScriptPath := os.Getenv("SOFA_LAYA_WORKER_PATH")
	if layaScriptPath == "" {
		if abs, err := filepath.Abs("tools/laya-gate/index.mjs"); err == nil {
			if _, statErr := os.Stat(abs); statErr == nil {
				layaScriptPath = abs
			}
		}
	}
	layaEval := gate.NewLayaEvaluator(gate.LayaConfig{
		NodeBinary: os.Getenv("SOFA_NODE_BIN"),
		ScriptPath: layaScriptPath,
	})
	defer layaEval.Close()
	llmEval := gate.NewLLMEvaluator()
	if piBin := os.Getenv("SOFA_PI_BIN"); piBin != "" {
		llmEval.PiBinary = piBin
	}
	llmEval.AuthFilePath = authFilePath
	gateRouter := gate.NewRouter(layaEval, llmEval)

	srv := server.New(server.Config{
		Store:         store,
		Vault:         vaultClient,
		Runner:        piDriver,
		Workspaces:    wsMgr,
		Orchestrator:  stageOrch,
		GateEvaluator: gateRouter,
		DataDir:       wsMgr.DataDir(),
		StaticFS:      staticFS,
	})
	srv.SetBridgeBaseURL("http://127.0.0.1" + addr)

	var temporalWorker worker.Worker
	if temporalClient != nil {
		temporalWorker = orchestrator.NewWorker(temporalClient, &orchestrator.Activities{
			RunStageFn:               srv.ExecuteStageRun,
			EvaluateTransitionGateFn: srv.EvaluateTransitionGate,
			CleanupWorkspaceFn:       func(_ context.Context, ticketID string) error { return wsMgr.CleanupWorkspace(ticketID) },
			RunFactoryManagerCheckFn: srv.ExecuteManagerCheck,
		})
		if err := temporalWorker.Start(); err != nil {
			return fmt.Errorf("start temporal worker: %w", err)
		}
		defer temporalWorker.Stop()
		log.Printf("Temporal worker listening on task queue %q (%s)", orchestrator.TaskQueue, temporalAddr)
		srv.StartFactoryManager(ctx)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("SoFa listening on http://127.0.0.1%s", addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		_ = httpSrv.Close()
		return nil
	}
}

func runUnseal() error {
	key := readKeychain("sofa-openbao-unseal-key")
	token := readKeychain("sofa-openbao-token")

	reader := bufio.NewReader(os.Stdin)
	if key == "" {
		fmt.Print("OpenBao Unseal Key: ")
		line, _ := reader.ReadString('\n')
		key = strings.TrimSpace(line)
	}
	if token == "" {
		fmt.Print("OpenBao Root Token (optional): ")
		line, _ := reader.ReadString('\n')
		token = strings.TrimSpace(line)
	}

	// First attempt to unseal via the running SoFa server so it caches the Vault token too.
	sofaAddr := os.Getenv("SOFA_ADDR")
	if sofaAddr == "" {
		sofaAddr = ":8080"
	}
	payload, _ := json.Marshal(map[string]string{"unseal_key": key, "token": token})
	httpClient := &http.Client{Timeout: 5 * time.Second}
	if resp, err := httpClient.Post("http://127.0.0.1"+sofaAddr+"/api/vault/unseal", "application/json", bytes.NewReader(payload)); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var st vault.Status
			if err := json.NewDecoder(resp.Body).Decode(&st); err == nil {
				fmt.Printf("OpenBao unsealed via running SoFa server: initialized=%v sealed=%v authenticated=%v\n",
					st.Initialized, st.Sealed, st.Authenticated)
				return nil
			}
		}
	}

	client := vault.NewClient(vaultAddr())
	st, err := client.Unseal(context.Background(), key, token)
	if err != nil {
		return err
	}
	fmt.Printf("OpenBao status: initialized=%v sealed=%v\n", st.Initialized, st.Sealed)
	return nil
}

func readKeychain(service string) string {
	out, err := exec.Command("security", "find-generic-password", "-s", service, "-w").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
