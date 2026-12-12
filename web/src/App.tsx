import { useCallback, useEffect, useMemo, useState } from "react";
import {
  DndContext,
  PointerSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import { CSS } from "@dnd-kit/utilities";
import { Archive, ArrowLeft, ArrowUp, Download, ExternalLink, FolderKanban, Lock, Plus, Settings, Terminal as TerminalIcon, X } from "lucide-react";
import { httpSofaAPI, wsTerminalTransport } from "./api";
import { FactoryManagerBar } from "./FactoryManagerBar";
import { ProjectsPanel } from "./ProjectsPanel";
import { SettingsPanel } from "./SettingsPanel";
import { TerminalDrawer } from "./TerminalDrawer";
import type {
  Artifact,
  Board,
  BoardFilter,
  Column,
  DeployTarget,
  ExecutionStatus,
  FactoryManagerState,
  GateDecision,
  Priority,
  Project,
  SofaAPI,
  Stage,
  StageRun,
  TerminalTransport,
  Ticket,
  UpdateFactoryManagerConfigInput,
  VaultStatus,
} from "./types";

interface AppProps {
  api?: SofaAPI;
  terminalTransport?: TerminalTransport;
}

type Theme = "dark" | "light";
const THEME_STORAGE_KEY = "sofa-theme";

function getInitialTheme(): Theme {
  try {
    const storedTheme = window.localStorage.getItem(THEME_STORAGE_KEY);
    return storedTheme === "light" || storedTheme === "dark" ? storedTheme : "dark";
  } catch {
    return "dark";
  }
}

const ALL_STAGES: { value: Stage; label: string }[] = [
  { value: "draft", label: "Draft" },
  { value: "design", label: "Design" },
  { value: "implement", label: "Implement" },
  { value: "test", label: "Test" },
  { value: "deploy", label: "Deploy" },
  { value: "done", label: "Done" },
];

const PRIORITY_STYLES: Record<Priority, string> = {
  high: "bg-rose-500/20 text-rose-300 border-rose-500/40",
  medium: "bg-amber-500/20 text-amber-300 border-amber-500/40",
  low: "bg-sky-500/20 text-sky-300 border-sky-500/40",
};

const STATUS_STYLES: Record<ExecutionStatus, string> = {
  idle: "bg-slate-800 text-slate-400",
  queued: "bg-slate-700 text-slate-200",
  running: "bg-indigo-500/20 text-indigo-300",
  waiting_input: "bg-amber-500/20 text-amber-300",
  ready: "bg-emerald-500/20 text-emerald-300",
  failed: "bg-rose-500/20 text-rose-300",
  cancelled: "bg-slate-700 text-slate-400",
};

const COLUMN_STATUS_ORDER: { status: ExecutionStatus; label: string }[] = [
  { status: "running", label: "running" },
  { status: "waiting_input", label: "waiting" },
  { status: "queued", label: "queued" },
  { status: "ready", label: "ready" },
  { status: "failed", label: "failed" },
  { status: "cancelled", label: "cancelled" },
  { status: "idle", label: "idle" },
];

function TicketTile({
  ticket,
  onSelect,
  onOpenTerminal,
}: {
  ticket: Ticket;
  onSelect: (ticket: Ticket) => void;
  onOpenTerminal: (ticket: Ticket) => void;
}) {
  const { attributes, listeners, setNodeRef, transform, isDragging } = useDraggable({
    id: ticket.id,
    data: { ticket },
  });

  const style = transform ? { transform: CSS.Translate.toString(transform) } : undefined;

  return (
    <article
      ref={setNodeRef}
      style={style}
      {...listeners}
      {...attributes}
      onClick={() => onSelect(ticket)}
      className={`rounded-lg border border-slate-800 bg-slate-900 p-3 shadow-sm transition hover:border-slate-600 cursor-grab active:cursor-grabbing ${
        isDragging ? "opacity-50" : ""
      }`}
    >
      <div className="flex items-start justify-between gap-2">
        <h3 className="text-sm font-medium text-slate-100">{ticket.title}</h3>
        <span
          className={`shrink-0 rounded border px-1.5 py-0.5 text-[11px] font-medium uppercase ${PRIORITY_STYLES[ticket.priority]}`}
        >
          {ticket.priority}
        </span>
      </div>
      {ticket.project_name ? (
        <div className="mt-1.5 inline-flex items-center gap-1 rounded bg-indigo-500/15 px-1.5 py-0.5 text-[11px] font-medium text-indigo-300">
          <FolderKanban className="h-3 w-3" />
          {ticket.project_name}
        </div>
      ) : (
        ticket.repository && (
          <p className="mt-1.5 truncate text-xs text-slate-400">{ticket.repository}</p>
        )
      )}
      {ticket.tags.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1">
          {ticket.tags.map((tag) => {
            const lower = tag.toLowerCase();
            const tagStyle =
              lower === "manager cancellation"
                ? "border border-rose-500/40 bg-rose-500/15 text-rose-300"
                : lower === "needs review"
                  ? "border border-amber-500/40 bg-amber-500/15 text-amber-300"
                  : "bg-slate-800 text-slate-300";
            return (
              <span
                key={tag}
                className={`rounded px-1.5 py-0.5 text-[11px] ${tagStyle}`}
              >
                {tag}
              </span>
            );
          })}
        </div>
      )}
      {(ticket.test_metrics || ticket.pr_url) && (
        <div className="mt-2 flex flex-wrap items-center gap-1.5">
          {ticket.test_metrics && (
            <>
              <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 font-mono text-[10px] text-emerald-300">
                Code {ticket.test_metrics.code_coverage_pct}%
              </span>
              <span className="rounded bg-cyan-500/15 px-1.5 py-0.5 font-mono text-[10px] text-cyan-300">
                Func {ticket.test_metrics.functional_passed}/{ticket.test_metrics.functional_total}
              </span>
            </>
          )}
          {ticket.pr_url && (
            <a
              href={ticket.pr_url}
              target="_blank"
              rel="noreferrer"
              onClick={(e) => e.stopPropagation()}
              className="inline-flex items-center gap-1 rounded bg-purple-500/15 px-1.5 py-0.5 text-[10px] font-medium text-purple-300 hover:bg-purple-500/25"
            >
              <ExternalLink className="h-2.5 w-2.5" />
              Draft PR
            </a>
          )}
        </div>
      )}
      <div className="mt-2.5 flex items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1">
          {ticket.execution_status !== "idle" && (
            <span
              className={`rounded px-1.5 py-0.5 font-mono text-[10px] font-medium ${STATUS_STYLES[ticket.execution_status]}`}
            >
              {ticket.execution_status}
            </span>
          )}
          {ticket.gate_needs_review && (
            <span className="rounded border border-amber-500/40 bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-medium text-amber-200">
              Needs Review
            </span>
          )}
        </div>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onOpenTerminal(ticket);
          }}
          className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 text-[11px] text-slate-300 hover:border-indigo-400 hover:text-white"
        >
          <TerminalIcon className="h-3 w-3" />
          Terminal
        </button>
      </div>
    </article>
  );
}

function BoardColumn({
  column,
  onSelectTicket,
  onOpenTerminal,
  onOpenSettings,
}: {
  column: Column;
  onSelectTicket: (ticket: Ticket) => void;
  onOpenTerminal: (ticket: Ticket) => void;
  onOpenSettings: () => void;
}) {
  const { setNodeRef, isOver } = useDroppable({ id: column.stage });
  const statusCounts = useMemo(() => {
    const counts: Partial<Record<ExecutionStatus, number>> = {};
    for (const t of column.tickets) {
      counts[t.execution_status] = (counts[t.execution_status] ?? 0) + 1;
    }
    return COLUMN_STATUS_ORDER.map((entry) => ({
      ...entry,
      count: counts[entry.status] ?? 0,
    })).filter((entry) => entry.count > 0);
  }, [column.tickets]);
  const runningCount = column.tickets.filter(
    (t) => t.execution_status === "running" || t.execution_status === "waiting_input",
  ).length;

  return (
    <section
      ref={setNodeRef}
      aria-label={column.name}
      className={`flex min-h-[28rem] w-72 shrink-0 flex-col rounded-xl border bg-slate-900/60 p-3 transition ${
        isOver ? "border-indigo-400 bg-indigo-950/30" : "border-slate-800"
      }`}
    >
      <header className="mb-3 space-y-1.5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <h2 className="text-sm font-semibold tracking-wide text-slate-100">{column.name}</h2>
            <span className="rounded-full bg-slate-800 px-2 py-0.5 text-xs text-slate-300">
              {column.tickets.length}
            </span>
          </div>
          <div className="flex items-center gap-1.5">
            <span className="font-mono text-[11px] text-slate-500">
              {runningCount}/{column.max_concurrency}
            </span>
            <button
              type="button"
              aria-label={`Configure ${column.name}`}
              onClick={onOpenSettings}
              className="text-slate-500 hover:text-slate-200"
            >
              <Settings className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
        {statusCounts.length > 0 && (
          <div
            aria-label={`${column.name} status counts`}
            className="flex flex-wrap gap-1"
          >
            {statusCounts.map(({ status, label, count }) => (
              <span
                key={status}
                className={`rounded px-1.5 py-0.5 font-mono text-[10px] font-medium ${STATUS_STYLES[status]}`}
              >
                {count} {label}
              </span>
            ))}
          </div>
        )}
        {column.agent_profile_name && (
          <p className="truncate rounded bg-indigo-500/10 px-2 py-0.5 text-[11px] font-medium text-indigo-300">
            {column.agent_profile_name}
          </p>
        )}
      </header>
      <div className="flex flex-1 flex-col gap-2.5">
        {column.tickets.map((ticket) => (
          <TicketTile
            key={ticket.id}
            ticket={ticket}
            onSelect={onSelectTicket}
            onOpenTerminal={onOpenTerminal}
          />
        ))}
      </div>
    </section>
  );
}

export default function App({
  api = httpSofaAPI,
  terminalTransport = wsTerminalTransport,
}: AppProps) {
  const [theme, setTheme] = useState<Theme>(getInitialTheme);
  const [board, setBoard] = useState<Board | null>(null);
  const [view, setView] = useState<"board" | "projects" | "archive" | "settings">("board");
  const [archivedTickets, setArchivedTickets] = useState<Ticket[]>([]);
  const [vaultStatus, setVaultStatus] = useState<VaultStatus | null>(null);
  const [deployTargets, setDeployTargets] = useState<DeployTarget[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [managerState, setManagerState] = useState<FactoryManagerState | null>(null);
  const [terminalTicketId, setTerminalTicketId] = useState<string | null>(null);
  const [managerTerminalOpen, setManagerTerminalOpen] = useState(false);
  const [terminalScrollNonce, setTerminalScrollNonce] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);

  // Filters
  const [projectFilter, setProjectFilter] = useState("");
  const [tagFilter, setTagFilter] = useState("");
  const [priorityFilter, setPriorityFilter] = useState<Priority | "">("");
  const [statusFilter, setStatusFilter] = useState<ExecutionStatus | "">("");

  // Create form state
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [priority, setPriority] = useState<Priority>("medium");
  const [createProjectId, setCreateProjectId] = useState("");
  const [tagsText, setTagsText] = useState("");
  const [createDeployTargetId, setCreateDeployTargetId] = useState("");

  // Selected ticket detail modal
  const [selectedTicket, setSelectedTicket] = useState<Ticket | null>(null);
  const [selectedArtifacts, setSelectedArtifacts] = useState<Artifact[]>([]);
  const [selectedRuns, setSelectedRuns] = useState<StageRun[]>([]);
  const [selectedDecisions, setSelectedDecisions] = useState<GateDecision[]>([]);
  const [terminalArtifacts, setTerminalArtifacts] = useState<Artifact[]>([]);
  const [terminalRunId, setTerminalRunId] = useState<string>("");
  const [editTitle, setEditTitle] = useState("");
  const [editDescription, setEditDescription] = useState("");
  const [editPriority, setEditPriority] = useState<Priority>("medium");
  const [editProjectId, setEditProjectId] = useState("");
  const [editTagsText, setEditTagsText] = useState("");
  const [editDeployTargetId, setEditDeployTargetId] = useState("");

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
  );

  const activeFilter: BoardFilter = useMemo(
    () => ({
      project_id: projectFilter || undefined,
      tag: tagFilter.trim() || undefined,
      priority: priorityFilter || undefined,
      status: statusFilter || undefined,
    }),
    [projectFilter, tagFilter, priorityFilter, statusFilter],
  );

  const refreshBoard = useCallback(async () => {
    try {
      const data = await api.getBoard(activeFilter);
      setBoard(data);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load board");
    }
  }, [api, activeFilter]);

  const refreshArchive = useCallback(async () => {
    try {
      const data = await api.listArchive();
      setArchivedTickets(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load archive");
    }
  }, [api]);

  const refreshVaultStatus = useCallback(async () => {
    try {
      setVaultStatus(await api.getVaultStatus());
    } catch {
      // Vault may be offline or not configured in dev
    }
  }, [api]);

  const refreshDeployTargets = useCallback(async () => {
    try {
      setDeployTargets(await api.listDeployTargets());
    } catch {
      // Ignore if endpoint unavailable
    }
  }, [api]);

  const refreshProjects = useCallback(async () => {
    try {
      setProjects(await api.listProjects());
    } catch {
      // Ignore if endpoint unavailable
    }
  }, [api]);

  const refreshManager = useCallback(async () => {
    if (!api.getFactoryManager) return;
    try {
      setManagerState(await api.getFactoryManager());
    } catch {
      // Ignore if Factory Manager endpoint unavailable
    }
  }, [api]);

  useEffect(() => {
    void refreshBoard();
  }, [refreshBoard]);

  useEffect(() => {
    void refreshVaultStatus();
    void refreshDeployTargets();
    void refreshProjects();
    void refreshManager();
  }, [refreshVaultStatus, refreshDeployTargets, refreshProjects, refreshManager]);

  useEffect(() => {
    if (view === "archive") {
      void refreshArchive();
    }
  }, [view, refreshArchive]);

  useEffect(() => {
    return api.subscribeEvents(() => {
      void refreshBoard();
      void refreshManager();
      if (view === "archive") {
        void refreshArchive();
      }
    });
  }, [api, refreshBoard, refreshManager, refreshArchive, view]);

  const knownTags = useMemo(() => {
    const set = new Set<string>();
    for (const col of board?.columns ?? []) {
      for (const t of col.tickets) {
        for (const tag of t.tags) set.add(tag);
      }
    }
    return Array.from(set).sort();
  }, [board]);

  const openTicketDetail = (ticket: Ticket) => {
    setSelectedTicket(ticket);
    setEditTitle(ticket.title);
    setEditDescription(ticket.description);
    setEditPriority(ticket.priority);
    setEditProjectId(ticket.project_id ?? "");
    setEditTagsText(ticket.tags.join(", "));
    setEditDeployTargetId(ticket.deploy_target_id ?? "");
    setSelectedArtifacts([]);
    setSelectedRuns([]);
    setSelectedDecisions([]);
    void api.listArtifacts(ticket.id).then(setSelectedArtifacts).catch(() => {});
    void api.listTicketRuns(ticket.id).then(setSelectedRuns).catch(() => {});
    void api.listGateDecisions(ticket.id).then(setSelectedDecisions).catch(() => {});
  };

  useEffect(() => {
    if (!terminalTicketId) {
      setTerminalArtifacts([]);
      setTerminalRunId("");
      return;
    }
    void api.listArtifacts(terminalTicketId).then(setTerminalArtifacts).catch(() => {});
    void api
      .listTicketRuns(terminalTicketId)
      .then((runs) => setTerminalRunId(runs[0]?.id ?? ""))
      .catch(() => {});
  }, [api, terminalTicketId, board]);

  const terminalTicket = useMemo(() => {
    if (!terminalTicketId || !board) return null;
    for (const col of board.columns) {
      const found = col.tickets.find((t) => t.id === terminalTicketId);
      if (found) return found;
    }
    return null;
  }, [board, terminalTicketId]);

  const handleRerunTicket = async (ticket: Ticket) => {
    await api.rerunTicket(ticket.id);
    await refreshBoard();
  };

  const handleDragEnd = async (event: DragEndEvent) => {
    const { active, over } = event;
    if (!over) return;
    const targetStage = over.id as Stage;
    const ticket = active.data.current?.ticket as Ticket | undefined;
    if (!ticket || ticket.stage === targetStage) return;
    await api.moveTicket(ticket.id, targetStage);
    await refreshBoard();
  };

  const handleSelectCreateProject = (projectId: string) => {
    setCreateProjectId(projectId);
    const proj = projects.find((p) => p.id === projectId);
    if (proj?.default_deploy_target_id && !createDeployTargetId) {
      setCreateDeployTargetId(proj.default_deploy_target_id);
    }
  };

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const tags = tagsText
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    await api.createTicket({
      title,
      description,
      priority,
      project_id: createProjectId || undefined,
      tags,
      deploy_target_id: createDeployTargetId || undefined,
    });
    setTitle("");
    setDescription("");
    setPriority("medium");
    setCreateProjectId("");
    setTagsText("");
    setCreateDeployTargetId("");
    setCreateOpen(false);
    await refreshBoard();
  };

  const handleUpdateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedTicket) return;
    const tags = editTagsText
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const updated = await api.updateTicket(selectedTicket.id, {
      title: editTitle,
      description: editDescription,
      priority: editPriority,
      project_id: editProjectId || undefined,
      clear_project: !editProjectId,
      tags,
      deploy_target_id: editDeployTargetId || undefined,
      clear_deploy_target: !editDeployTargetId,
    });
    setSelectedTicket(updated);
    await refreshBoard();
  };

  const handleStageChange = async (stage: Stage) => {
    if (!selectedTicket || selectedTicket.stage === stage) return;
    const moved = await api.moveTicket(selectedTicket.id, stage);
    setSelectedTicket(moved);
    await refreshBoard();
  };

  const handleUpdateManagerConfig = async (input: UpdateFactoryManagerConfigInput) => {
    if (!api.updateFactoryManagerConfig) return;
    try {
      await api.updateFactoryManagerConfig(input);
      await refreshManager();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update Factory Manager config");
    }
  };

  const handleTriggerManagerRun = async () => {
    if (!api.triggerFactoryManagerRun) return;
    try {
      await api.triggerFactoryManagerRun();
      await refreshManager();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to trigger Factory Manager check");
    }
  };

  const handleApproveManagerProposal = async (id: string) => {
    if (!api.approveManagerProposal) return;
    try {
      await api.approveManagerProposal(id);
      await Promise.all([refreshBoard(), refreshManager()]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to approve proposal");
    }
  };

  const handleDismissManagerProposal = async (id: string) => {
    if (!api.dismissManagerProposal) return;
    try {
      await api.dismissManagerProposal(id);
      await Promise.all([refreshBoard(), refreshManager()]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to dismiss proposal");
    }
  };

  const handleBulkApproveManagerProposals = async (ids: string[]) => {
    if (!api.bulkApproveManagerProposals) return;
    try {
      await api.bulkApproveManagerProposals(ids);
      await Promise.all([refreshBoard(), refreshManager()]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to bulk approve proposals");
    }
  };

  const openTicketTerminal = (ticket: Ticket) => {
    setManagerTerminalOpen(false);
    setTerminalTicketId(ticket.id);
    setTerminalScrollNonce((n) => n + 1);
  };

  const openManagerTerminal = () => {
    setTerminalTicketId(null);
    setManagerTerminalOpen(true);
    setTerminalScrollNonce((n) => n + 1);
  };

  const handleArchiveSelected = async () => {
    if (!selectedTicket) return;
    await api.archiveTicket(selectedTicket.id);
    setSelectedTicket(null);
    await refreshBoard();
    if (view === "archive") {
      await refreshArchive();
    }
  };

  useEffect(() => {
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // Keep the in-memory preference active when storage is unavailable.
    }
  }, [theme]);

  return (
    <div data-theme={theme} className="flex min-h-screen flex-col bg-slate-950 text-slate-100">
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-slate-800 px-6 py-3.5">
        <div className="flex items-center gap-3">
          <h1 className="text-lg font-bold tracking-tight text-white">SoFa</h1>
          <span className="rounded bg-indigo-500/15 px-2 py-0.5 text-xs font-medium text-indigo-300">
            Software Factory
          </span>
          <a
            href="http://127.0.0.1:8233"
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1 rounded border border-slate-800 px-2 py-0.5 text-xs text-slate-400 hover:border-slate-600 hover:text-slate-200"
          >
            <ExternalLink className="h-3 w-3" />
            Temporal UI
          </a>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="Filter by project"
            value={projectFilter}
            onChange={(e) => setProjectFilter(e.target.value)}
            className="rounded-lg border border-slate-800 bg-slate-900 px-2.5 py-1.5 text-xs text-slate-200"
          >
            <option value="">All projects</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>

          <input
            aria-label="Filter by tag"
            list="sofa-tag-options"
            value={tagFilter}
            onChange={(e) => setTagFilter(e.target.value)}
            placeholder="Tag..."
            className="w-32 rounded-lg border border-slate-800 bg-slate-900 px-2.5 py-1.5 text-xs text-slate-200 placeholder:text-slate-500"
          />
          <datalist id="sofa-tag-options">
            {knownTags.map((tag) => (
              <option key={tag} value={tag} />
            ))}
          </datalist>

          <select
            aria-label="Filter by priority"
            value={priorityFilter}
            onChange={(e) => setPriorityFilter(e.target.value as Priority | "")}
            className="rounded-lg border border-slate-800 bg-slate-900 px-2.5 py-1.5 text-xs text-slate-200"
          >
            <option value="">All priorities</option>
            <option value="high">High</option>
            <option value="medium">Medium</option>
            <option value="low">Low</option>
          </select>

          <select
            aria-label="Filter by status"
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value as ExecutionStatus | "")}
            className="rounded-lg border border-slate-800 bg-slate-900 px-2.5 py-1.5 text-xs text-slate-200"
          >
            <option value="">All statuses</option>
            <option value="idle">Idle</option>
            <option value="queued">Queued</option>
            <option value="running">Running</option>
            <option value="waiting_input">Waiting input</option>
            <option value="ready">Ready</option>
            <option value="failed">Failed</option>
            <option value="cancelled">Cancelled</option>
          </select>

          <button
            type="button"
            onClick={() => setView((v) => (v === "archive" ? "board" : "archive"))}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm font-medium text-slate-200 hover:bg-slate-800"
          >
            {view === "archive" ? (
              <>
                <ArrowLeft className="h-4 w-4" />
                Back to Board
              </>
            ) : (
              <>
                <Archive className="h-4 w-4" />
                Archive
              </>
            )}
          </button>

          <button
            type="button"
            onClick={() => setView((v) => (v === "settings" ? "board" : "settings"))}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm font-medium text-slate-200 hover:bg-slate-800"
          >
            {view === "settings" ? (
              <>
                <ArrowLeft className="h-4 w-4" />
                Back to Board
              </>
            ) : (
              <>
                <Settings className="h-4 w-4" />
                Settings
              </>
            )}
          </button>

          <button
            type="button"
            onClick={() => setView((v) => (v === "projects" ? "board" : "projects"))}
            className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-3 py-1.5 text-sm font-medium text-indigo-200 hover:bg-indigo-500/25"
          >
            {view === "projects" ? (
              <>
                <ArrowLeft className="h-4 w-4" />
                Back to Board
              </>
            ) : (
              <>
                <FolderKanban className="h-4 w-4" />
                Projects
              </>
            )}
          </button>

          <button
            type="button"
            onClick={() => setCreateOpen(true)}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
          >
            <Plus className="h-4 w-4" />
            New Ticket
          </button>
        </div>
      </header>

      {vaultStatus && (!vaultStatus.initialized || vaultStatus.sealed || !vaultStatus.authenticated) && (
        <div className="flex items-center justify-between border-b border-amber-500/30 bg-amber-950/40 px-6 py-2 text-xs text-amber-200">
          <span className="inline-flex items-center gap-2">
            <Lock className="h-3.5 w-3.5" />
            {!vaultStatus.initialized
              ? "OpenBao Vault is uninitialized."
              : vaultStatus.sealed
                ? "OpenBao Vault is sealed — unseal it in Settings to use secrets."
                : "OpenBao Vault requires a token — unlock it in Settings."}
          </span>
          <button
            type="button"
            onClick={() => setView("settings")}
            className="rounded border border-amber-400/40 px-2 py-0.5 text-xs font-medium text-amber-100 hover:bg-amber-900/40"
          >
            Unlock Vault
          </button>
        </div>
      )}

      {error && (
        <div className="mx-6 mt-4 rounded-lg border border-rose-500/40 bg-rose-950/50 px-4 py-2 text-sm text-rose-200">
          {error}
        </div>
      )}

      <main className="flex-1 overflow-x-auto p-6">
        {view === "projects" ? (
          <ProjectsPanel
            api={api}
            deployTargets={deployTargets}
            vaultStatus={vaultStatus}
            onProjectsChanged={async () => {
              await refreshProjects();
              await refreshBoard();
            }}
            onOpenSettings={() => setView("settings")}
          />
        ) : view === "settings" ? (
          <SettingsPanel
            api={api}
            board={board}
            vaultStatus={vaultStatus}
            onRefreshBoard={refreshBoard}
            onRefreshVaultStatus={refreshVaultStatus}
            theme={theme}
            onThemeChange={setTheme}
          />
        ) : view === "archive" ? (
          <section aria-label="Archive" className="mx-auto max-w-4xl space-y-3">
            <div className="flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Archive (Read-Only)</h2>
              <span className="text-xs text-slate-400">{archivedTickets.length} archived</span>
            </div>
            {archivedTickets.length === 0 ? (
              <p className="rounded-xl border border-slate-800 bg-slate-900/50 p-6 text-sm text-slate-400">
                No archived tickets yet.
              </p>
            ) : (
              <div className="space-y-2.5">
                {archivedTickets.map((ticket) => (
                  <article
                    key={ticket.id}
                    className="rounded-xl border border-slate-800 bg-slate-900/70 p-4"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <h3 className="text-sm font-semibold text-slate-100">{ticket.title}</h3>
                        {ticket.description && (
                          <p className="mt-1 text-xs text-slate-400">{ticket.description}</p>
                        )}
                      </div>
                      <div className="flex items-center gap-2">
                        <span className="rounded bg-slate-800 px-2 py-0.5 text-[11px] uppercase text-slate-300">
                          {ticket.stage}
                        </span>
                        <span
                          className={`rounded border px-1.5 py-0.5 text-[11px] font-medium uppercase ${PRIORITY_STYLES[ticket.priority]}`}
                        >
                          {ticket.priority}
                        </span>
                      </div>
                    </div>
                    <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-xs text-slate-500">
                      <div className="flex flex-wrap items-center gap-2">
                        {ticket.repository && <span>{ticket.repository}</span>}
                        {ticket.tags.map((tag) => (
                          <span key={tag} className="rounded bg-slate-800 px-1.5 py-0.5 text-slate-300">
                            {tag}
                          </span>
                        ))}
                        {ticket.test_metrics && (
                          <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 font-mono text-[11px] text-emerald-300">
                            Code {ticket.test_metrics.code_coverage_pct}% · Func {ticket.test_metrics.functional_passed}/{ticket.test_metrics.functional_total}
                          </span>
                        )}
                      </div>
                      <a
                        href={`/api/tickets/${encodeURIComponent(ticket.id)}/report`}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-950 px-2 py-1 text-xs text-indigo-300 hover:border-indigo-400"
                      >
                        <Download className="h-3.5 w-3.5" />
                        Export Report
                      </a>
                    </div>
                  </article>
                ))}
              </div>
            )}
          </section>
        ) : board ? (
          <>
            {managerState && (
              <FactoryManagerBar
                state={managerState}
                onUpdateConfig={handleUpdateManagerConfig}
                onTriggerRun={handleTriggerManagerRun}
                onApproveProposal={handleApproveManagerProposal}
                onDismissProposal={handleDismissManagerProposal}
                onBulkApprove={handleBulkApproveManagerProposals}
                onOpenTerminal={() => {
                  if (managerTerminalOpen) {
                    setManagerTerminalOpen(false);
                  } else {
                    openManagerTerminal();
                  }
                }}
                onOpenSettings={() => setView("settings")}
                terminalOpen={managerTerminalOpen}
              />
            )}
            <DndContext sensors={sensors} onDragEnd={(ev) => void handleDragEnd(ev)}>
              <div className="flex gap-4">
                {board.columns.map((column) => (
                  <BoardColumn
                    key={column.id}
                    column={column}
                    onSelectTicket={openTicketDetail}
                    onOpenTerminal={openTicketTerminal}
                    onOpenSettings={() => setView("settings")}
                  />
                ))}
              </div>
            </DndContext>
          </>
        ) : (
          <p className="text-sm text-slate-400">Loading board...</p>
        )}
      </main>

      {view === "board" && managerTerminalOpen && managerState && (
        <TerminalDrawer
          managerState={managerState}
          scrollNonce={terminalScrollNonce}
          transport={terminalTransport}
          onTriggerManagerRun={handleTriggerManagerRun}
          onClose={() => setManagerTerminalOpen(false)}
        />
      )}

      {view === "board" && !managerTerminalOpen && terminalTicket && (
        <TerminalDrawer
          ticket={terminalTicket}
          runId={terminalRunId}
          scrollNonce={terminalScrollNonce}
          artifacts={terminalArtifacts}
          transport={terminalTransport}
          onRerun={handleRerunTicket}
          onSwitchToManager={managerState ? openManagerTerminal : undefined}
          onClose={() => setTerminalTicketId(null)}
        />
      )}

      {createOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
          <div
            role="dialog"
            aria-label="Create Draft Ticket"
            className="w-full max-w-lg rounded-xl border border-slate-800 bg-slate-900 p-6 shadow-xl"
          >
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Create Draft Ticket</h2>
              <button
                type="button"
                aria-label="Close"
                onClick={() => setCreateOpen(false)}
                className="text-slate-400 hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={(e) => void handleCreateSubmit(e)} className="space-y-3">
              <div>
                <label htmlFor="ticket-title" className="block text-xs font-medium text-slate-300">
                  Title
                </label>
                <input
                  id="ticket-title"
                  required
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                />
              </div>
              <div>
                <label
                  htmlFor="ticket-description"
                  className="block text-xs font-medium text-slate-300"
                >
                  Description
                </label>
                <textarea
                  id="ticket-description"
                  rows={3}
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                />
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label
                    htmlFor="ticket-priority"
                    className="block text-xs font-medium text-slate-300"
                  >
                    Priority
                  </label>
                  <select
                    id="ticket-priority"
                    value={priority}
                    onChange={(e) => setPriority(e.target.value as Priority)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  >
                    <option value="high">High</option>
                    <option value="medium">Medium</option>
                    <option value="low">Low</option>
                  </select>
                </div>
                <div>
                  <label htmlFor="ticket-tags" className="block text-xs font-medium text-slate-300">
                    Tags (comma-separated)
                  </label>
                  <input
                    id="ticket-tags"
                    value={tagsText}
                    onChange={(e) => setTagsText(e.target.value)}
                    placeholder="backend, auth"
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  />
                </div>
              </div>
              <div>
                <label htmlFor="ticket-project" className="block text-xs font-medium text-slate-300">
                  Project
                </label>
                <select
                  id="ticket-project"
                  value={createProjectId}
                  onChange={(e) => handleSelectCreateProject(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                >
                  <option value="">None (no project)</option>
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                      {p.repository ? ` (${p.repository})` : ""}
                    </option>
                  ))}
                </select>
              </div>
              {deployTargets.length > 0 && (
                <div>
                  <label htmlFor="ticket-deploy-target" className="block text-xs font-medium text-slate-300">
                    Deploy Target
                  </label>
                  <select
                    id="ticket-deploy-target"
                    value={createDeployTargetId}
                    onChange={(e) => setCreateDeployTargetId(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  >
                    <option value="">None</option>
                    {deployTargets.map((dt) => (
                      <option key={dt.id} value={dt.id}>
                        {dt.name} ({dt.target_type})
                      </option>
                    ))}
                  </select>
                </div>
              )}
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setCreateOpen(false)}
                  className="rounded-lg border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
                >
                  Create Ticket
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {selectedTicket && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
          <div
            role="dialog"
            aria-label="Ticket Details"
            className="w-full max-w-lg rounded-xl border border-slate-800 bg-slate-900 p-6 shadow-xl"
          >
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Ticket Details</h2>
              <button
                type="button"
                aria-label="Close"
                onClick={() => setSelectedTicket(null)}
                className="text-slate-400 hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={(e) => void handleUpdateSubmit(e)} className="space-y-3">
              <div>
                <label htmlFor="edit-title" className="block text-xs font-medium text-slate-300">
                  Title
                </label>
                <input
                  id="edit-title"
                  required
                  value={editTitle}
                  onChange={(e) => setEditTitle(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                />
              </div>
              <div>
                <label
                  htmlFor="edit-description"
                  className="block text-xs font-medium text-slate-300"
                >
                  Description
                </label>
                <textarea
                  id="edit-description"
                  rows={3}
                  value={editDescription}
                  onChange={(e) => setEditDescription(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                />
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label
                    htmlFor="edit-priority"
                    className="block text-xs font-medium text-slate-300"
                  >
                    Priority
                  </label>
                  <select
                    id="edit-priority"
                    value={editPriority}
                    onChange={(e) => setEditPriority(e.target.value as Priority)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  >
                    <option value="high">High</option>
                    <option value="medium">Medium</option>
                    <option value="low">Low</option>
                  </select>
                </div>
                <div>
                  <label htmlFor="move-stage" className="block text-xs font-medium text-slate-300">
                    Move to Stage
                  </label>
                  <select
                    id="move-stage"
                    value={selectedTicket.stage}
                    onChange={(e) => void handleStageChange(e.target.value as Stage)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  >
                    {ALL_STAGES.map((st) => (
                      <option key={st.value} value={st.value}>
                        {st.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label htmlFor="edit-project" className="block text-xs font-medium text-slate-300">
                    Project
                  </label>
                  <select
                    id="edit-project"
                    value={editProjectId}
                    onChange={(e) => setEditProjectId(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  >
                    <option value="">None (no project)</option>
                    {projects.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                        {p.repository ? ` (${p.repository})` : ""}
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label htmlFor="edit-tags" className="block text-xs font-medium text-slate-300">
                    Tags
                  </label>
                  <input
                    id="edit-tags"
                    value={editTagsText}
                    onChange={(e) => setEditTagsText(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                  />
                </div>
              </div>
              <div>
                <label htmlFor="edit-deploy-target" className="block text-xs font-medium text-slate-300">
                  Deploy Target
                </label>
                <select
                  id="edit-deploy-target"
                  value={editDeployTargetId}
                  onChange={(e) => setEditDeployTargetId(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                >
                  <option value="">None</option>
                  {deployTargets.map((dt) => (
                    <option key={dt.id} value={dt.id}>
                      {dt.name} ({dt.target_type})
                    </option>
                  ))}
                </select>
              </div>
              {selectedRuns.length > 0 && (
                <div className="space-y-1.5 border-t border-slate-800 pt-3">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-400">
                    Stage Runs ({selectedRuns.length})
                  </h3>
                  <div className="max-h-28 space-y-1 overflow-y-auto text-xs">
                    {selectedRuns.map((run) => (
                      <div
                        key={run.id}
                        className="flex items-center justify-between rounded bg-slate-950/70 px-2.5 py-1 text-slate-300"
                      >
                        <span className="uppercase">{run.stage}</span>
                        <span className="font-mono text-slate-400">
                          {run.status} · {run.tokens_in} in / {run.tokens_out} out
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
              {selectedDecisions.length > 0 && (
                <div className="space-y-1.5 border-t border-slate-800 pt-3">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-400">
                    Gate Decisions ({selectedDecisions.length})
                  </h3>
                  <div className="max-h-32 space-y-1.5 overflow-y-auto text-xs">
                    {selectedDecisions.map((dec) => (
                      <div
                        key={dec.id}
                        className="rounded bg-slate-950/70 px-2.5 py-1.5 text-slate-300 space-y-0.5"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-medium uppercase">
                            {dec.from_stage} → {dec.to_stage}
                          </span>
                          <span className="font-mono text-[11px] text-slate-400">
                            {dec.verdict} · {Math.round(dec.confidence * 100)}% · {dec.engine}
                          </span>
                        </div>
                        {dec.reason && <p className="text-[11px] text-slate-400">{dec.reason}</p>}
                      </div>
                    ))}
                  </div>
                </div>
              )}
              {selectedArtifacts.length > 0 && (
                <div className="space-y-2 border-t border-slate-800 pt-3">
                  <div className="flex items-center justify-between">
                    <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-400">
                      Artifacts
                    </h3>
                    <a
                      href={`/api/tickets/${encodeURIComponent(selectedTicket.id)}/report`}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 rounded border border-indigo-500/40 bg-indigo-500/10 px-2 py-0.5 text-xs text-indigo-300 hover:bg-indigo-500/20"
                    >
                      <Download className="h-3 w-3" />
                      Export Report
                    </a>
                  </div>
                  <div className="max-h-40 space-y-2 overflow-y-auto">
                    {selectedArtifacts.map((art) => (
                      <details
                        key={art.id}
                        open
                        className="rounded-lg border border-slate-800 bg-slate-950/70 p-2 text-xs"
                      >
                        <summary className="cursor-pointer font-medium text-slate-200">
                          {art.kind} <span className="text-slate-500">({art.stage})</span>
                        </summary>
                        <pre className="mt-1.5 whitespace-pre-wrap font-mono text-[11px] text-slate-300">
                          {art.content}
                        </pre>
                      </details>
                    ))}
                  </div>
                </div>
              )}
              <div className="flex items-center justify-between pt-2">
                <button
                  type="button"
                  onClick={() => void handleArchiveSelected()}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/10 px-3 py-1.5 text-sm font-medium text-rose-300 hover:bg-rose-500/20"
                >
                  <Archive className="h-4 w-4" />
                  Archive Ticket
                </button>
                <button
                  type="submit"
                  className="rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
                >
                  Save Changes
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
      <button
        type="button"
        aria-label="Scroll to top"
        title="Back to top"
        onClick={() => window.scrollTo?.({ top: 0, behavior: "smooth" })}
        className="fixed bottom-5 right-5 z-40 inline-flex h-10 w-10 items-center justify-center rounded-full border border-indigo-500/40 bg-slate-900/90 text-slate-200 shadow-lg backdrop-blur transition hover:border-indigo-400 hover:bg-indigo-600 hover:text-white"
      >
        <ArrowUp className="h-4 w-4" />
      </button>
    </div>
  );
}
