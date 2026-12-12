import { useEffect, useRef, useState } from "react";
import "@xterm/xterm/css/xterm.css";
import { Play, RefreshCw, RotateCcw, Send, ShieldCheck, Terminal as TerminalIcon, X } from "lucide-react";
import type {
  Artifact,
  FactoryManagerState,
  TerminalConnection,
  TerminalTransport,
  Ticket,
} from "./types";

interface TerminalDrawerProps {
  ticket?: Ticket;
  managerState?: FactoryManagerState;
  runId?: string;
  scrollNonce?: number;
  artifacts?: Artifact[];
  transport: TerminalTransport;
  onRerun?: (ticket: Ticket) => Promise<void>;
  onTriggerManagerRun?: () => Promise<void>;
  onSwitchToManager?: () => void;
  onClose: () => void;
}

export function TerminalDrawer({
  ticket,
  managerState,
  runId = "",
  scrollNonce = 0,
  artifacts = [],
  transport,
  onRerun,
  onTriggerManagerRun,
  onSwitchToManager,
  onClose,
}: TerminalDrawerProps) {
  const isManagerMode = !ticket && !!managerState;
  const targetKey = isManagerMode ? "__factory_manager__" : ticket?.id ?? "";
  const effectiveRunId = isManagerMode ? (managerState?.active_run_id ?? managerState?.runs[0]?.id ?? "") : runId;

  const sectionRef = useRef<HTMLElement | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const connRef = useRef<TerminalConnection | null>(null);
  const fitRef = useRef<(() => void) | null>(null);
  const [logText, setLogText] = useState("");
  const [lineInput, setLineInput] = useState("");
  const [xtermReady, setXtermReady] = useState(false);
  const [activeTab, setActiveTab] = useState<string>("terminal");
  const [heightPx, setHeightPx] = useState(288);
  const [reconnectNonce, setReconnectNonce] = useState(0);
  const [approvalPending, setApprovalPending] = useState(false);
  const [approvalError, setApprovalError] = useState("");

  useEffect(() => {
    setActiveTab("terminal");
  }, [targetKey]);

  useEffect(() => {
    if (!targetKey) return;
    const raf = window.requestAnimationFrame(() => {
      sectionRef.current?.scrollIntoView?.({ behavior: "smooth", block: "end" });
    });
    return () => window.cancelAnimationFrame(raf);
  }, [targetKey, scrollNonce]);

  useEffect(() => {
    if (activeTab !== "terminal") return;
    const raf = window.requestAnimationFrame(() => {
      fitRef.current?.();
    });
    return () => window.cancelAnimationFrame(raf);
  }, [activeTab, heightPx]);

  useEffect(() => {
    if (!targetKey) return;
    setLogText("");
    setXtermReady(false);
    let cancelled = false;
    let term: { write: (d: string) => void; dispose: () => void; rows: number; cols: number } | null = null;
    let resizeObserver: ResizeObserver | null = null;
    const pendingChunks: string[] = [];

    const onChunk = (chunk: string) => {
      setLogText((prev) => (prev + chunk).slice(-65536));
      if (term) {
        term.write(chunk);
      } else {
        pendingChunks.push(chunk);
      }
    };

    const conn = isManagerMode
      ? (transport.connectManager
          ? transport.connectManager(onChunk)
          : transport.connect("__factory_manager__", onChunk))
      : transport.connect(ticket!.id, onChunk);
    connRef.current = conn;

    // Lazy-load xterm.js in real browser environments (skip cleanly in jsdom)
    if (containerRef.current && typeof window !== "undefined" && typeof window.matchMedia === "function") {
      void (async () => {
        try {
          const [{ Terminal: XTerm }, { FitAddon }] = await Promise.all([
            import("@xterm/xterm"),
            import("@xterm/addon-fit"),
          ]);
          if (cancelled || !containerRef.current) return;
          const xt = new XTerm({
            cursorBlink: true,
            scrollback: 10000,
            fontSize: 13,
            theme: {
              background: "#020617",
              foreground: "#e2e8f0",
            },
          });
          const fitAddon = new FitAddon();
          xt.loadAddon(fitAddon);
          xt.open(containerRef.current);

          term = xt;
          if (pendingChunks.length > 0) {
            xt.write(pendingChunks.join(""));
            pendingChunks.length = 0;
          }

          const syncSize = () => {
            if (cancelled) return;
            try {
              fitAddon.fit();
              if (xt.rows > 0 && xt.cols > 0) {
                conn.resize(xt.rows, xt.cols);
              }
            } catch {
              // Ignore fit errors when tab is hidden
            }
          };
          fitRef.current = syncSize;
          syncSize();
          xt.onData((data) => conn.sendInput(data));

          if (typeof ResizeObserver !== "undefined") {
            resizeObserver = new ResizeObserver(syncSize);
            resizeObserver.observe(containerRef.current);
          }
          setXtermReady(true);
          window.requestAnimationFrame(syncSize);
        } catch {
          setXtermReady(false);
        }
      })();
    }

    return () => {
      cancelled = true;
      fitRef.current = null;
      resizeObserver?.disconnect();
      term?.dispose();
      conn.close();
      connRef.current = null;
    };
  }, [targetKey, isManagerMode, ticket?.stage, effectiveRunId, reconnectNonce, transport]);

  const handleResizeStart = (e: React.MouseEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const startH = heightPx;
    const onMove = (ev: MouseEvent) => {
      const next = Math.min(600, Math.max(180, startH + (startY - ev.clientY)));
      setHeightPx(next);
    };
    const onUp = () => {
      window.removeEventListener("mousemove", onMove);
      window.removeEventListener("mouseup", onUp);
    };
    window.addEventListener("mousemove", onMove);
    window.addEventListener("mouseup", onUp);
  };

  const approveDeployment = async () => {
    if (!runId || approvalPending) return;
    setApprovalPending(true);
    setApprovalError("");
    try {
      const response = await fetch(`/api/runs/${encodeURIComponent(runId)}/confirmation`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ approved: true }),
      });
      if (!response.ok) throw new Error(await response.text() || `HTTP ${response.status}`);
    } catch (error) {
      setApprovalError(error instanceof Error ? error.message : "Unable to approve deployment");
    } finally {
      setApprovalPending(false);
    }
  };

  const handleSend = (e: React.FormEvent) => {
    e.preventDefault();
    if (!lineInput) return;
    connRef.current?.sendInput(lineInput + "\n");
    setLineInput("");
  };

  // Deduplicate latest artifact per kind for quick tabs
  const latestByKind = new Map<string, Artifact>();
  for (const art of artifacts) {
    if (!latestByKind.has(art.kind)) {
      latestByKind.set(art.kind, art);
    }
  }
  const latestManagerReport = isManagerMode ? managerState?.runs[0]?.audit_report : undefined;
  const artifactTabs = Array.from(latestByKind.values());
  const selectedArtifact = activeTab !== "terminal" && activeTab !== "audit-report" ? latestByKind.get(activeTab) : undefined;

  return (
    <section
      ref={sectionRef}
      aria-label="Interactive Terminal"
      style={{ height: `${heightPx}px` }}
      className="flex flex-col border-t border-slate-800 bg-slate-950"
    >
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label="Resize terminal drawer"
        onMouseDown={handleResizeStart}
        className="h-1.5 w-full cursor-row-resize bg-slate-900 hover:bg-indigo-500/40"
      />
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 bg-slate-900/80 px-4 py-1.5">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          {isManagerMode ? (
            <>
              <ShieldCheck className="h-4 w-4 text-indigo-400" />
              <span className="font-semibold text-white">Factory Manager</span>
              <span className="rounded bg-slate-800 px-1.5 py-0.5 uppercase text-slate-300">
                supervisor
              </span>
              <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 font-mono text-indigo-300">
                {managerState?.status ?? "idle"}
              </span>
            </>
          ) : (
            <>
              <TerminalIcon className="h-4 w-4 text-indigo-400" />
              <span className="font-semibold text-white">{ticket?.title}</span>
              <span className="rounded bg-slate-800 px-1.5 py-0.5 uppercase text-slate-300">
                {ticket?.stage}
              </span>
              <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 font-mono text-indigo-300">
                {ticket?.execution_status}
              </span>
            </>
          )}
          <div className="ml-2 flex items-center gap-1">
            <button
              type="button"
              onClick={() => setActiveTab("terminal")}
              className={`rounded px-2 py-0.5 text-[11px] ${
                activeTab === "terminal"
                  ? "bg-indigo-600 text-white"
                  : "bg-slate-800 text-slate-300 hover:bg-slate-700"
              }`}
            >
              PTY
            </button>
            {isManagerMode && latestManagerReport && (
              <button
                type="button"
                onClick={() => setActiveTab("audit-report")}
                className={`rounded px-2 py-0.5 text-[11px] ${
                  activeTab === "audit-report"
                    ? "bg-indigo-600 text-white"
                    : "bg-slate-800 text-slate-300 hover:bg-slate-700"
                }`}
              >
                audit-report.md
              </button>
            )}
            {artifactTabs.map((art) => (
              <button
                key={art.kind}
                type="button"
                onClick={() => setActiveTab(art.kind)}
                className={`rounded px-2 py-0.5 text-[11px] ${
                  activeTab === art.kind
                    ? "bg-indigo-600 text-white"
                    : "bg-slate-800 text-slate-300 hover:bg-slate-700"
                }`}
              >
                {art.kind}
              </button>
            ))}
          </div>
        </div>
        <div className="flex items-center gap-2">
          {!isManagerMode && onSwitchToManager && (
            <button
              type="button"
              onClick={onSwitchToManager}
              className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2 py-1 text-xs font-medium text-indigo-300 hover:bg-slate-700 hover:text-white"
            >
              <ShieldCheck className="h-3.5 w-3.5" />
              Factory Manager
            </button>
          )}
          <button
            type="button"
            title="Reconnect terminal stream"
            onClick={() => setReconnectNonce((n) => n + 1)}
            className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2 py-1 text-xs font-medium text-slate-300 hover:bg-slate-700 hover:text-white"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            Reconnect
          </button>
          {isManagerMode && onTriggerManagerRun && (
            <button
              type="button"
              onClick={() => void onTriggerManagerRun()}
              className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs font-medium text-slate-200 hover:bg-slate-700"
            >
              <Play className="h-3.5 w-3.5" />
              Run check now
            </button>
          )}
          {!isManagerMode && ticket && ticket.stage !== "draft" && onRerun && (
            <button
              type="button"
              onClick={() => void onRerun(ticket)}
              className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs font-medium text-slate-200 hover:bg-slate-700"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              Rerun
            </button>
          )}
          <button
            type="button"
            aria-label="Close terminal"
            onClick={onClose}
            className="text-slate-400 hover:text-white"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </header>

      <div className="relative flex-1 overflow-hidden">
        <div
          ref={containerRef}
          className={activeTab === "terminal" ? "h-full w-full p-2" : "hidden"}
        />
        {activeTab === "terminal" && !xtermReady && (
          <pre className="absolute inset-0 h-full w-full overflow-y-auto bg-slate-950 p-3 font-mono text-xs text-slate-200 whitespace-pre-wrap">
            {logText || "[SoFa] Connected. Waiting for agent output..."}
          </pre>
        )}
        {activeTab === "audit-report" && latestManagerReport && (
          <pre className="h-full w-full overflow-y-auto p-3 font-mono text-xs text-slate-200 whitespace-pre-wrap">
            {latestManagerReport}
          </pre>
        )}
        {selectedArtifact && (
          <pre className="h-full w-full overflow-y-auto p-3 font-mono text-xs text-slate-200 whitespace-pre-wrap">
            {selectedArtifact.content}
          </pre>
        )}
      </div>

      {ticket && ticket.stage === "deploy" && ticket.execution_status === "waiting_input" && runId && (
        <div className="flex items-center justify-between gap-3 border-t border-amber-500/30 bg-amber-500/10 px-3 py-2">
          <div className="text-xs text-amber-100">
            <strong>Deployment approval required.</strong> The Deploy agent has not started yet.
            {approvalError && <p role="alert" className="mt-1 text-rose-300">{approvalError}</p>}
          </div>
          <button
            type="button"
            onClick={() => void approveDeployment()}
            disabled={approvalPending}
            className="shrink-0 rounded-md bg-amber-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-amber-400 disabled:opacity-50"
          >
            {approvalPending ? "Approving…" : "Approve deployment"}
          </button>
        </div>
      )}
      {activeTab === "terminal" && (
        <form
          onSubmit={handleSend}
          className="flex items-center gap-2 border-t border-slate-800 bg-slate-900/60 px-3 py-2"
        >
          <input
            aria-label="Terminal input"
            value={lineInput}
            onChange={(e) => setLineInput(e.target.value)}
            placeholder="Answer agent question or send input..."
            className="flex-1 rounded-md border border-slate-700 bg-slate-950 px-3 py-1 text-xs font-mono text-white placeholder:text-slate-500"
          />
          <button
            type="submit"
            className="inline-flex items-center gap-1 rounded-md bg-indigo-600 px-3 py-1 text-xs font-medium text-white hover:bg-indigo-500"
          >
            <Send className="h-3.5 w-3.5" />
            Send
          </button>
        </form>
      )}
    </section>
  );
}
