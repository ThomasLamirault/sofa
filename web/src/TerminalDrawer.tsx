import { useEffect, useRef, useState } from "react";
import "@xterm/xterm/css/xterm.css";
import { RotateCcw, Send, Terminal as TerminalIcon, X } from "lucide-react";
import type { TerminalConnection, TerminalTransport, Ticket } from "./types";

interface TerminalDrawerProps {
  ticket: Ticket;
  transport: TerminalTransport;
  onRerun: (ticket: Ticket) => Promise<void>;
  onClose: () => void;
}

export function TerminalDrawer({
  ticket,
  transport,
  onRerun,
  onClose,
}: TerminalDrawerProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const connRef = useRef<TerminalConnection | null>(null);
  const [logText, setLogText] = useState("");
  const [lineInput, setLineInput] = useState("");
  const [xtermReady, setXtermReady] = useState(false);

  useEffect(() => {
    setLogText("");
    let cancelled = false;
    let term: { write: (d: string) => void; dispose: () => void; rows: number; cols: number } | null = null;
    let resizeObserver: ResizeObserver | null = null;

    const conn = transport.connect(ticket.id, (chunk) => {
      setLogText((prev) => (prev + chunk).slice(-65536));
      term?.write(chunk);
    });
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
            fontSize: 13,
            theme: {
              background: "#020617",
              foreground: "#e2e8f0",
            },
          });
          const fitAddon = new FitAddon();
          xt.loadAddon(fitAddon);
          xt.open(containerRef.current);
          fitAddon.fit();
          conn.resize(xt.rows, xt.cols);
          xt.onData((data) => conn.sendInput(data));
          term = xt;

          if (typeof ResizeObserver !== "undefined") {
            resizeObserver = new ResizeObserver(() => {
              fitAddon.fit();
              conn.resize(xt.rows, xt.cols);
            });
            resizeObserver.observe(containerRef.current);
          }
          setXtermReady(true);
        } catch {
          setXtermReady(false);
        }
      })();
    }

    return () => {
      cancelled = true;
      resizeObserver?.disconnect();
      term?.dispose();
      conn.close();
      connRef.current = null;
    };
  }, [ticket.id, transport]);

  const handleSend = (e: React.FormEvent) => {
    e.preventDefault();
    if (!lineInput) return;
    connRef.current?.sendInput(lineInput + "\n");
    setLineInput("");
  };

  return (
    <section
      aria-label="Interactive Terminal"
      className="flex h-72 flex-col border-t border-slate-800 bg-slate-950"
    >
      <header className="flex items-center justify-between border-b border-slate-800 bg-slate-900/80 px-4 py-2">
        <div className="flex items-center gap-2.5 text-xs">
          <TerminalIcon className="h-4 w-4 text-indigo-400" />
          <span className="font-semibold text-white">{ticket.title}</span>
          <span className="rounded bg-slate-800 px-1.5 py-0.5 uppercase text-slate-300">
            {ticket.stage}
          </span>
          <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 font-mono text-indigo-300">
            {ticket.execution_status}
          </span>
        </div>
        <div className="flex items-center gap-2">
          {ticket.stage !== "draft" && (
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
        <div ref={containerRef} className={xtermReady ? "h-full w-full p-2" : "hidden"} />
        {!xtermReady && (
          <pre className="h-full w-full overflow-y-auto p-3 font-mono text-xs text-slate-200 whitespace-pre-wrap">
            {logText || "[SoFa] Connected. Waiting for agent output..."}
          </pre>
        )}
      </div>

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
    </section>
  );
}
