import { useMemo, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronUp,
  Clock,
  Play,
  ShieldCheck,
  Terminal as TerminalIcon,
  X,
} from "lucide-react";
import type {
  FactoryManagerState,
  ManagerProposal,
  ManagerRunStatus,
  ProposalKind,
  UpdateFactoryManagerConfigInput,
} from "./types";

interface FactoryManagerBarProps {
  state: FactoryManagerState;
  onUpdateConfig: (input: UpdateFactoryManagerConfigInput) => Promise<void>;
  onTriggerRun: () => Promise<void>;
  onApproveProposal: (id: string) => Promise<void>;
  onDismissProposal: (id: string) => Promise<void>;
  onBulkApprove: (ids: string[]) => Promise<void>;
  onOpenTerminal: () => void;
  onOpenSettings: () => void;
  terminalOpen: boolean;
}

const INTERVAL_OPTIONS: { label: string; seconds: number }[] = [
  { label: "Off (Paused)", seconds: 0 },
  { label: "Every 5m", seconds: 300 },
  { label: "Every 15m", seconds: 900 },
  { label: "Every 30m", seconds: 1800 },
  { label: "Every 1h", seconds: 3600 },
  { label: "Every 6h", seconds: 21600 },
];

const MANAGER_STATUS_STYLES: Record<ManagerRunStatus, string> = {
  idle: "bg-slate-800 text-slate-300",
  running: "bg-indigo-500/20 text-indigo-300",
  waiting_input: "bg-amber-500/20 text-amber-300",
  ready: "bg-emerald-500/20 text-emerald-300",
  unchanged: "bg-slate-800 text-emerald-300",
  failed: "bg-rose-500/20 text-rose-300",
  cancelled: "bg-slate-700 text-slate-400",
};

const PROPOSAL_GROUPS: { kind: ProposalKind; label: string; badgeClass: string }[] = [
  {
    kind: "archive_ticket",
    label: "Archive Ticket Proposals",
    badgeClass: "border-rose-500/40 bg-rose-500/15 text-rose-300",
  },
  {
    kind: "needs_review",
    label: "Needs Review",
    badgeClass: "border-amber-500/40 bg-amber-500/15 text-amber-300",
  },
  {
    kind: "orphan_cleanup",
    label: "Orphan Cleanup (Git / Temporal)",
    badgeClass: "border-sky-500/40 bg-sky-500/15 text-sky-300",
  },
];

function formatTimeShort(iso?: string | null): string {
  if (!iso) return "never";
  try {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "never";
    return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  } catch {
    return "never";
  }
}

export function FactoryManagerBar({
  state,
  onUpdateConfig,
  onTriggerRun,
  onApproveProposal,
  onDismissProposal,
  onBulkApprove,
  onOpenTerminal,
  onOpenSettings,
  terminalOpen,
}: FactoryManagerBarProps) {
  const [expanded, setExpanded] = useState(false);
  const [activeSubTab, setActiveSubTab] = useState<"proposals" | "runs">("proposals");
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [confirmBulk, setConfirmBulk] = useState(false);
  const [busy, setBusy] = useState(false);
  const [selectedRunId, setSelectedRunId] = useState<string>("");

  const pendingProposals = useMemo(
    () => state.proposals.filter((p) => p.status === "pending"),
    [state.proposals],
  );

  const groupedProposals = useMemo(() => {
    const map = new Map<ProposalKind, ManagerProposal[]>();
    for (const g of PROPOSAL_GROUPS) {
      map.set(g.kind, []);
    }
    for (const p of pendingProposals) {
      map.get(p.kind)?.push(p);
    }
    return map;
  }, [pendingProposals]);

  const effectiveInterval = state.config.enabled ? state.config.interval_seconds : 0;

  const handleIntervalChange = async (seconds: number) => {
    setBusy(true);
    try {
      await onUpdateConfig({
        enabled: seconds > 0,
        interval_seconds: seconds > 0 ? seconds : state.config.interval_seconds || 1800,
      });
    } finally {
      setBusy(false);
    }
  };

  const handleRunNow = async () => {
    setBusy(true);
    try {
      await onTriggerRun();
    } finally {
      setBusy(false);
    }
  };

  const toggleSelect = (id: string) => {
    setConfirmBulk(false);
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const selectedPending = useMemo(
    () => pendingProposals.filter((p) => selectedIds.includes(p.id)),
    [pendingProposals, selectedIds],
  );

  const handleBulkConfirm = async () => {
    if (selectedPending.length === 0) return;
    setBusy(true);
    try {
      await onBulkApprove(selectedPending.map((p) => p.id));
      setSelectedIds([]);
      setConfirmBulk(false);
    } finally {
      setBusy(false);
    }
  };

  const selectedRun = useMemo(() => {
    if (selectedRunId) {
      const found = state.runs.find((r) => r.id === selectedRunId);
      if (found) return found;
    }
    return state.runs[0] ?? null;
  }, [state.runs, selectedRunId]);

  const bulkSummary = useMemo(() => {
    let tickets = 0;
    let branches = 0;
    let workflows = 0;
    for (const p of selectedPending) {
      if (p.kind === "archive_ticket") tickets++;
      if (p.branch_name) branches++;
      if (p.workflow_id) workflows++;
    }
    return { tickets, branches, workflows };
  }, [selectedPending]);

  return (
    <section
      aria-label="Factory Manager"
      className="mb-4 rounded-xl border border-slate-800 bg-slate-900/80 shadow-sm"
    >
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5">
        <div className="flex flex-wrap items-center gap-2.5">
          <button
            type="button"
            onClick={() => setExpanded((e) => !e)}
            className="inline-flex items-center gap-2 text-left"
            aria-expanded={expanded}
          >
            <ShieldCheck className="h-4 w-4 text-indigo-400" />
            <span className="text-sm font-semibold text-white">Factory Manager</span>
            {expanded ? (
              <ChevronUp className="h-4 w-4 text-slate-400" />
            ) : (
              <ChevronDown className="h-4 w-4 text-slate-400" />
            )}
          </button>

          <span
            className={`rounded px-2 py-0.5 font-mono text-[11px] ${MANAGER_STATUS_STYLES[state.status]}`}
          >
            {state.status}
          </span>

          {state.pending_check && (
            <span className="rounded border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-300">
              Check pending (chat active)
            </span>
          )}

          {pendingProposals.length > 0 ? (
            <button
              type="button"
              onClick={() => {
                setActiveSubTab("proposals");
                setExpanded(true);
              }}
              className="rounded-full border border-rose-500/40 bg-rose-500/15 px-2.5 py-0.5 text-xs font-medium text-rose-200 hover:bg-rose-500/25"
            >
              {pendingProposals.length} proposal{pendingProposals.length > 1 ? "s" : ""} pending
            </button>
          ) : (
            <span className="text-xs text-slate-400">Board consistent</span>
          )}

          <span className="inline-flex items-center gap-1 text-xs text-slate-400">
            <Clock className="h-3.5 w-3.5" />
            Last check: {formatTimeShort(state.config.last_checked_at)}
          </span>

          {state.config.agent_profile_name ? (
            <span className="rounded bg-slate-800 px-2 py-0.5 text-[11px] text-indigo-300">
              {state.config.agent_profile_name}
            </span>
          ) : (
            <button
              type="button"
              onClick={onOpenSettings}
              className="rounded bg-slate-800 px-2 py-0.5 text-[11px] text-slate-400 hover:text-indigo-300"
            >
              Go audit only · Assign Agent Profile
            </button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="Factory Manager check interval"
            disabled={busy}
            value={effectiveInterval}
            onChange={(e) => void handleIntervalChange(Number(e.target.value))}
            className="rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs text-slate-200"
          >
            {INTERVAL_OPTIONS.map((opt) => (
              <option key={opt.seconds} value={opt.seconds}>
                {opt.label}
              </option>
            ))}
          </select>

          <button
            type="button"
            disabled={busy || state.status === "running"}
            onClick={() => void handleRunNow()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-500/40 bg-indigo-600/20 px-2.5 py-1 text-xs font-medium text-indigo-200 hover:bg-indigo-600/30 disabled:opacity-50"
          >
            <Play className="h-3.5 w-3.5" />
            Run check now
          </button>

          <button
            type="button"
            onClick={onOpenTerminal}
            className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium ${
              terminalOpen
                ? "border-indigo-500 bg-indigo-600 text-white"
                : "border-slate-700 bg-slate-800 text-slate-200 hover:bg-slate-700"
            }`}
          >
            <TerminalIcon className="h-3.5 w-3.5" />
            Terminal
          </button>
        </div>
      </div>

      {expanded && (
        <div className="border-t border-slate-800 px-4 py-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setActiveSubTab("proposals")}
                className={`rounded-md px-2.5 py-1 text-xs font-medium ${
                  activeSubTab === "proposals"
                    ? "bg-indigo-600 text-white"
                    : "bg-slate-800 text-slate-300 hover:bg-slate-700"
                }`}
              >
                Proposals ({pendingProposals.length})
              </button>
              <button
                type="button"
                onClick={() => setActiveSubTab("runs")}
                className={`rounded-md px-2.5 py-1 text-xs font-medium ${
                  activeSubTab === "runs"
                    ? "bg-indigo-600 text-white"
                    : "bg-slate-800 text-slate-300 hover:bg-slate-700"
                }`}
              >
                Manager Runs ({state.runs.length})
              </button>
            </div>

            {activeSubTab === "proposals" && pendingProposals.length > 0 && (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => {
                    setConfirmBulk(false);
                    if (selectedPending.length === pendingProposals.length) {
                      setSelectedIds([]);
                    } else {
                      setSelectedIds(pendingProposals.map((p) => p.id));
                    }
                  }}
                  className="text-xs text-slate-400 hover:text-slate-200"
                >
                  {selectedPending.length === pendingProposals.length ? "Clear selection" : "Select all"}
                </button>
                {selectedPending.length > 0 && !confirmBulk && (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => setConfirmBulk(true)}
                    className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
                  >
                    <Check className="h-3.5 w-3.5" />
                    Approve selected ({selectedPending.length})
                  </button>
                )}
              </div>
            )}
          </div>

          {confirmBulk && selectedPending.length > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/40 bg-amber-950/40 px-3 py-2 text-xs text-amber-200">
              <span>
                Confirm bulk action on <strong>{selectedPending.length}</strong> proposal(s):{" "}
                {bulkSummary.tickets} ticket archive(s), {bulkSummary.branches} local Git branch delete(s),{" "}
                {bulkSummary.workflows} Temporal workflow termination(s).
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void handleBulkConfirm()}
                  className="rounded bg-emerald-600 px-2.5 py-1 font-medium text-white hover:bg-emerald-500"
                >
                  Confirm Approve
                </button>
                <button
                  type="button"
                  onClick={() => setConfirmBulk(false)}
                  className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-slate-300 hover:text-white"
                >
                  Cancel
                </button>
              </div>
            </div>
          )}

          {activeSubTab === "proposals" ? (
            pendingProposals.length === 0 ? (
              <p className="text-xs text-slate-400">
                No pending proposals. Click &ldquo;Run check now&rdquo; or open the Terminal to inspect global consistency.
              </p>
            ) : (
              <div className="space-y-3">
                {PROPOSAL_GROUPS.map((group) => {
                  const items = groupedProposals.get(group.kind) ?? [];
                  if (items.length === 0) return null;
                  return (
                    <div key={group.kind} className="space-y-1.5">
                      <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-400">
                        {group.label} ({items.length})
                      </h3>
                      <div className="space-y-1.5">
                        {items.map((p) => (
                          <div
                            key={p.id}
                            className="flex flex-wrap items-start justify-between gap-3 rounded-lg border border-slate-800 bg-slate-950/70 p-2.5"
                          >
                            <div className="flex items-start gap-2.5 min-w-0 flex-1">
                              <input
                                type="checkbox"
                                aria-label={`Select proposal ${p.title}`}
                                checked={selectedIds.includes(p.id)}
                                onChange={() => toggleSelect(p.id)}
                                className="mt-1 rounded border-slate-700 bg-slate-900"
                              />
                              <div className="min-w-0 flex-1 space-y-1">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className={`rounded border px-1.5 py-0.5 text-[10px] font-medium uppercase ${group.badgeClass}`}>
                                    {p.kind.replace("_", " ")}
                                  </span>
                                  <span className="text-xs font-medium text-slate-100">{p.title}</span>
                                </div>
                                {p.reason && <p className="text-xs text-slate-400">{p.reason}</p>}
                                <div className="flex flex-wrap gap-2 text-[11px] font-mono text-slate-500">
                                  {p.ticket_title && <span>Ticket: {p.ticket_title} ({p.ticket_stage})</span>}
                                  {p.branch_name && (
                                    <span className="text-rose-300/90">
                                      Branch to delete: {p.branch_name}
                                    </span>
                                  )}
                                  {p.worktree_path && <span>Worktree: {p.worktree_path}</span>}
                                  {p.workflow_id && <span>Workflow: {p.workflow_id}</span>}
                                </div>
                              </div>
                            </div>
                            <div className="flex shrink-0 items-center gap-1.5">
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => void onApproveProposal(p.id)}
                                className="inline-flex items-center gap-1 rounded-md bg-emerald-600/90 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
                              >
                                <Check className="h-3.5 w-3.5" />
                                Approve
                              </button>
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => void onDismissProposal(p.id)}
                                className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-slate-300 hover:bg-slate-800 hover:text-white disabled:opacity-50"
                              >
                                <X className="h-3.5 w-3.5" />
                                Dismiss
                              </button>
                            </div>
                          </div>
                        ))}
                      </div>
                    </div>
                  );
                })}
              </div>
            )
          ) : state.runs.length === 0 ? (
            <p className="text-xs text-slate-400">No Manager Runs recorded yet.</p>
          ) : (
            <div className="grid gap-3 md:grid-cols-2">
              <div className="max-h-52 space-y-1 overflow-y-auto pr-1">
                {state.runs.map((run) => (
                  <button
                    key={run.id}
                    type="button"
                    onClick={() => setSelectedRunId(run.id)}
                    className={`flex w-full items-center justify-between rounded-lg border px-2.5 py-1.5 text-left text-xs ${
                      selectedRun?.id === run.id
                        ? "border-indigo-500/60 bg-indigo-950/40 text-white"
                        : "border-slate-800 bg-slate-950/60 text-slate-300 hover:border-slate-700"
                    }`}
                  >
                    <span className="flex items-center gap-2">
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 uppercase text-[10px]">
                        {run.trigger}
                      </span>
                      <span className={`rounded px-1.5 py-0.5 font-mono text-[10px] ${MANAGER_STATUS_STYLES[run.status]}`}>
                        {run.status}
                      </span>
                      <span className="text-slate-400">{formatTimeShort(run.started_at)}</span>
                    </span>
                    <span className="font-mono text-[11px] text-slate-400">
                      {run.tokens_in} in / {run.tokens_out} out
                    </span>
                  </button>
                ))}
              </div>
              {selectedRun && (
                <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-2.5 text-xs">
                  <div className="mb-1.5 flex items-center justify-between text-slate-300">
                    <span className="font-semibold">Audit Report ({selectedRun.trigger})</span>
                    <span className="font-mono text-[11px] text-slate-400">{selectedRun.status}</span>
                  </div>
                  <pre className="max-h-40 overflow-y-auto whitespace-pre-wrap font-mono text-[11px] text-slate-300">
                    {selectedRun.audit_report || selectedRun.summary || selectedRun.error_message || "No report recorded."}
                  </pre>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  );
}
