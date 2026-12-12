import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import App from "./App";
import type {
  AgentProfile,
  AgentProfileInput,
  Artifact,
  Board,
  BoardFilter,
  Column,
  CreateTicketInput,
  DeployTarget,
  DeployTargetInput,
  ExecutionStatus,
  Skill,
  SkillLibrary,
  SofaAPI,
  Stage,
  StageRun,
  TerminalTransport,
  Ticket,
  UpdateAgentProfileInput,
  UpdateColumnInput,
  UpdateDeployTargetInput,
  UpdateTicketInput,
  VaultStatus,
} from "./types";

function makeInMemoryAPI(
  initialTickets: Ticket[] = [],
  opts?: {
    vaultStatus?: VaultStatus;
    discoveredSkills?: Skill[];
    artifacts?: Artifact[];
    decisions?: import("./types").GateDecision[];
    vaultSecrets?: string[];
    deployTargets?: import("./types").DeployTarget[];
  },
): {
  api: SofaAPI;
  emitEvent: (eventType: string) => void;
} {
  let nextID = initialTickets.length + 1;
  const tickets: Ticket[] = initialTickets.map((t) => ({ ...t, tags: [...t.tags] }));
  const listeners = new Set<(eventType: string) => void>();

  let vaultStatus: VaultStatus = opts?.vaultStatus ?? {
    initialized: true,
    sealed: false,
    authenticated: true,
  };
  const secrets = new Map<string, string>(opts?.vaultSecrets?.map((name) => [name, "test-secret"]) ?? []);
  const libraries: SkillLibrary[] = [];
  const discoveredSkills: Skill[] = opts?.discoveredSkills ?? [];
  const profiles: AgentProfile[] = [];
  const artifacts: Artifact[] = opts?.artifacts ? [...opts.artifacts] : [];
  const projects: import("./types").Project[] = [];
  const deployTargets = opts?.deployTargets ?? [];

  const columns: Omit<Column, "tickets">[] = [
    { id: "col-draft", board_id: "board-1", stage: "draft", name: "Draft", position: 0, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
    { id: "col-design", board_id: "board-1", stage: "design", name: "Design", position: 1, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
    { id: "col-implement", board_id: "board-1", stage: "implement", name: "Implement", position: 2, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
    { id: "col-test", board_id: "board-1", stage: "test", name: "Test", position: 3, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
    { id: "col-deploy", board_id: "board-1", stage: "deploy", name: "Deploy", position: 4, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
    { id: "col-done", board_id: "board-1", stage: "done", name: "Done", position: 5, stage_prompt: "", max_concurrency: 1, timeout_seconds: 1800 },
  ];

  const priorityRank: Record<Ticket["priority"], number> = { high: 0, medium: 1, low: 2 };

  const api: SofaAPI = {
    async getBoard(filter?: BoardFilter): Promise<Board> {
      const active = tickets.filter((t) => {
        if (t.archived_at) return false;
        if (filter?.repository && t.repository !== filter.repository) return false;
        if (filter?.tag && !t.tags.includes(filter.tag)) return false;
        if (filter?.priority && t.priority !== filter.priority) return false;
        if (filter?.status && t.execution_status !== filter.status) return false;
        return true;
      });

      return {
        id: "board-1",
        name: "SoFa",
        created_at: "2026-11-28T00:00:00Z",
        columns: columns.map((col) => {
          const prof = profiles.find((p) => p.id === col.agent_profile_id);
          return {
            ...col,
            agent_profile_name: prof?.name ?? "",
            tickets: active
              .filter((t) => t.stage === col.stage)
              .sort((a, b) => priorityRank[a.priority] - priorityRank[b.priority]),
          };
        }),
      };
    },
    async createTicket(input: CreateTicketInput): Promise<Ticket> {
      const now = new Date().toISOString();
      const proj = projects.find((p) => p.id === input.project_id);
      const created: Ticket = {
        id: `t-${nextID++}`,
        board_id: "board-1",
        column_id: "col-draft",
        stage: "draft",
        title: input.title,
        description: input.description,
        priority: input.priority,
        tags: [...input.tags],
        repository: input.repository || proj?.repository || "",
        project_id: proj?.id ?? null,
        project_name: proj?.name ?? "",
        execution_status: "idle",
        column_entered_at: now,
        archived_at: null,
        created_at: now,
        updated_at: now,
      };
      tickets.push(created);
      return created;
    },
    async updateTicket(id: string, input: UpdateTicketInput): Promise<Ticket> {
      const found = tickets.find((t) => t.id === id);
      if (!found) throw new Error("not found");
      if (found.archived_at) throw new Error("archived");
      if (input.title !== undefined) found.title = input.title;
      if (input.description !== undefined) found.description = input.description;
      if (input.priority !== undefined) found.priority = input.priority;
      if (input.tags !== undefined) found.tags = [...input.tags];
      if (input.repository !== undefined) found.repository = input.repository;
      return { ...found };
    },
    async moveTicket(id: string, stage: Stage): Promise<Ticket> {
      const found = tickets.find((t) => t.id === id);
      if (!found) throw new Error("not found");
      if (found.archived_at) throw new Error("archived");
      found.stage = stage;
      found.column_id = `col-${stage}`;
      return { ...found };
    },
    async archiveTicket(id: string): Promise<Ticket> {
      const found = tickets.find((t) => t.id === id);
      if (!found) throw new Error("not found");
      found.archived_at = new Date().toISOString();
      return { ...found };
    },
    async rerunTicket(id: string): Promise<StageRun> {
      const found = tickets.find((t) => t.id === id);
      if (!found) throw new Error("not found");
      found.execution_status = "running";
      return {
        id: `run-${Date.now()}`,
        ticket_id: id,
        stage: found.stage,
        session_id: "sess-1",
        status: "running",
        tokens_in: 0,
        tokens_out: 0,
        started_at: new Date().toISOString(),
      };
    },
    async listTicketRuns(): Promise<StageRun[]> {
      return [];
    },
    async listGateDecisions(ticketId: string) {
      return (opts?.decisions ?? []).filter((d) => d.ticket_id === ticketId);
    },
    async listArtifacts(ticketId: string): Promise<Artifact[]> {
      return artifacts.filter((a) => a.ticket_id === ticketId);
    },
    async getReportMarkdown(ticketId: string): Promise<string> {
      const rep = artifacts.find((a) => a.ticket_id === ticketId && a.kind === "final-report.md");
      return rep?.content ?? `# Final Report for ${ticketId}`;
    },
    async listArchive(): Promise<Ticket[]> {
      return tickets.filter((t) => Boolean(t.archived_at)).map((t) => ({ ...t }));
    },
    subscribeEvents(onEvent: (eventType: string) => void): () => void {
      listeners.add(onEvent);
      return () => listeners.delete(onEvent);
    },

    async getVaultStatus(): Promise<VaultStatus> {
      return { ...vaultStatus };
    },
    async initVault() {
      vaultStatus = { initialized: true, sealed: true, authenticated: false };
      return { unseal_key: "unseal-key-1", root_token: "root-token-1" };
    },
    async unsealVault(unsealKey: string, token: string): Promise<VaultStatus> {
      if (unsealKey) vaultStatus.sealed = false;
      if (token) vaultStatus.authenticated = true;
      return { ...vaultStatus };
    },
    async listSecrets(): Promise<string[]> {
      if (vaultStatus.sealed || !vaultStatus.authenticated) return [];
      return Array.from(secrets.keys()).sort();
    },
    async putSecret(name: string, value: string): Promise<void> {
      secrets.set(name, value);
    },
    async deleteSecret(name: string): Promise<void> {
      secrets.delete(name);
    },

    async listSkillLibraries(): Promise<SkillLibrary[]> {
      return [...libraries];
    },
    async createSkillLibrary(label: string, path: string): Promise<SkillLibrary> {
      const lib = { id: `lib-${libraries.length + 1}`, label, path };
      libraries.push(lib);
      return lib;
    },
    async deleteSkillLibrary(id: string): Promise<void> {
      const idx = libraries.findIndex((l) => l.id === id);
      if (idx >= 0) libraries.splice(idx, 1);
    },
    async listSkills(): Promise<Skill[]> {
      return libraries.length > 0 ? [...discoveredSkills] : [];
    },
    async discoverOllamaModels(): Promise<string[]> {
      return ["qwen2.5-coder:32b"];
    },

    async listAgentProfiles(): Promise<AgentProfile[]> {
      return profiles.map((p) => ({ ...p }));
    },
    async createAgentProfile(input: AgentProfileInput): Promise<AgentProfile> {
      const prof: AgentProfile = { ...input, id: `prof-${profiles.length + 1}` };
      profiles.push(prof);
      return prof;
    },
    async updateAgentProfile(id: string, input: UpdateAgentProfileInput): Promise<AgentProfile> {
      const found = profiles.find((p) => p.id === id);
      if (!found) throw new Error("not found");
      Object.assign(found, input);
      return { ...found };
    },
    async deleteAgentProfile(id: string): Promise<void> {
      const idx = profiles.findIndex((p) => p.id === id);
      if (idx >= 0) profiles.splice(idx, 1);
    },

    async listDeployTargets(): Promise<DeployTarget[]> {
      return deployTargets.map((target) => ({ ...target, config: { ...target.config }, allowed_secrets: [...target.allowed_secrets] }));
    },
    async createDeployTarget(input: DeployTargetInput): Promise<DeployTarget> {
      const target = { ...input, id: `target-${deployTargets.length + 1}`, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" };
      deployTargets.push(target);
      return target;
    },
    async updateDeployTarget(id: string, input: UpdateDeployTargetInput): Promise<DeployTarget> {
      const target = deployTargets.find((item) => item.id === id);
      if (!target) throw new Error("not found");
      Object.assign(target, input);
      return { ...target };
    },
    async deleteDeployTarget(id: string): Promise<void> {
      const idx = deployTargets.findIndex((item) => item.id === id);
      if (idx >= 0) deployTargets.splice(idx, 1);
    },

    async updateColumn(id: string, input: UpdateColumnInput): Promise<Column> {
      const col = columns.find((c) => c.id === id);
      if (!col) throw new Error("not found");
      if (input.clear_profile) col.agent_profile_id = null;
      else if (input.agent_profile_id !== undefined) col.agent_profile_id = input.agent_profile_id;
      if (input.stage_prompt !== undefined) col.stage_prompt = input.stage_prompt;
      if (input.max_concurrency !== undefined) col.max_concurrency = input.max_concurrency;
      if (input.timeout_seconds !== undefined) col.timeout_seconds = input.timeout_seconds;
      const prof = profiles.find((p) => p.id === col.agent_profile_id);
      return { ...col, agent_profile_name: prof?.name ?? "", tickets: [] };
    },

    async getSettings() {
      return { repositories_root: "" };
    },
    async updateSettings(input) {
      return { repositories_root: input.repositories_root };
    },
    async listProjects() {
      return projects.map((p) => ({ ...p, variable_names: [...p.variable_names] }));
    },
    async createProject(input) {
      const p = {
        id: `proj-${projects.length + 1}`,
        name: input.name,
        description: input.description,
        repository: input.repository,
        deployment_config: input.deployment_config ?? null,
        variable_names: [],
      };
      projects.push(p);
      return { ...p };
    },
    async updateProject(id, input) {
      const found = projects.find((p) => p.id === id);
      if (!found) throw new Error("not found");
      if (input.name !== undefined) found.name = input.name;
      if (input.description !== undefined) found.description = input.description;
      if (input.repository !== undefined) found.repository = input.repository;
      if (input.clear_deployment) found.deployment_config = null;
      else if (input.deployment_config !== undefined) found.deployment_config = input.deployment_config;
      if (input.transition_gates !== undefined) found.transition_gates = input.transition_gates;
      return { ...found, variable_names: [...found.variable_names] };
    },
    async deleteProject(id) {
      const idx = projects.findIndex((p) => p.id === id);
      if (idx >= 0) projects.splice(idx, 1);
    },
    async putProjectVariable(projectId, name) {
      const found = projects.find((p) => p.id === projectId);
      if (!found) throw new Error("not found");
      if (!found.variable_names.includes(name)) found.variable_names.push(name);
      return { ...found, variable_names: [...found.variable_names] };
    },
    async deleteProjectVariable(projectId, name) {
      const found = projects.find((p) => p.id === projectId);
      if (!found) throw new Error("not found");
      found.variable_names = found.variable_names.filter((v) => v !== name);
      return { ...found, variable_names: [...found.variable_names] };
    },
  };

  return {
    api,
    emitEvent: (ev: string) => {
      for (const fn of listeners) fn(ev);
    },
  };
}

describe("SoFa Kanban Board", () => {
  it("renders all six stages and creates a new Ticket in Draft", async () => {
    const user = userEvent.setup();
    const { api } = makeInMemoryAPI();

    render(<App api={api} />);

    for (const stage of ["Draft", "Design", "Implement", "Test", "Deploy", "Done"]) {
      expect(await screen.findByRole("region", { name: stage })).toBeInTheDocument();
    }

    await user.click(screen.getByRole("button", { name: /new ticket/i }));
    const dialog = screen.getByRole("dialog", { name: /create draft ticket/i });
    await user.type(within(dialog).getByLabelText(/title/i), "Add OpenBao unseal UI");
    await user.type(within(dialog).getByLabelText(/description/i), "Allow unsealing from the dashboard");
    await user.selectOptions(within(dialog).getByLabelText(/priority/i), "high");
    await user.type(within(dialog).getByLabelText(/tags/i), "vault, ui");
    await user.click(within(dialog).getByRole("button", { name: /create ticket/i }));

    const draftColumn = screen.getByRole("region", { name: "Draft" });
    expect(await within(draftColumn).findByText("Add OpenBao unseal UI")).toBeInTheDocument();
    expect(within(draftColumn).getByText("high")).toBeInTheDocument();
    expect(within(draftColumn).getByText("vault")).toBeInTheDocument();
  });

  it("filters tickets by repository, tag, and priority, and lets the user edit and move a ticket", async () => {
    const user = userEvent.setup();
    const now = "2026-11-28T10:00:00Z";
    const { api } = makeInMemoryAPI([
      {
        id: "t-1",
        board_id: "board-1",
        column_id: "col-design",
        stage: "design",
        title: "Design Temporal workflow",
        description: "Long-running workflow per ticket",
        priority: "high",
        tags: ["temporal", "backend"],
        repository: "github.com/ThomasLamirault/SoFa",
        execution_status: "idle",
        column_entered_at: now,
        archived_at: null,
        created_at: now,
        updated_at: now,
      },
      {
        id: "t-2",
        board_id: "board-1",
        column_id: "col-done",
        stage: "done",
        title: "Ship landing page",
        description: "Static docs",
        priority: "low",
        tags: ["frontend"],
        repository: "github.com/ThomasLamirault/docs",
        execution_status: "ready",
        column_entered_at: now,
        archived_at: null,
        created_at: now,
        updated_at: now,
      },
    ]);

    render(<App api={api} />);

    expect(await screen.findByText("Design Temporal workflow")).toBeInTheDocument();
    expect(screen.getByText("Ship landing page")).toBeInTheDocument();

    await user.type(screen.getByLabelText(/filter by tag/i), "temporal");
    expect(await screen.findByText("Design Temporal workflow")).toBeInTheDocument();
    expect(screen.queryByText("Ship landing page")).not.toBeInTheDocument();

    await user.clear(screen.getByLabelText(/filter by tag/i));
    expect(await screen.findByText("Ship landing page")).toBeInTheDocument();

    await user.click(screen.getByText("Ship landing page"));
    const dialog = await screen.findByRole("dialog", { name: /ticket details/i });
    const titleInput = within(dialog).getByLabelText(/title/i);
    await user.clear(titleInput);
    await user.type(titleInput, "Ship landing page v2");
    await user.click(within(dialog).getByRole("button", { name: /save changes/i }));

    await user.selectOptions(within(dialog).getByLabelText(/move to stage/i), "implement");
    await user.click(within(dialog).getByRole("button", { name: /close/i }));

    const implementCol = screen.getByRole("region", { name: "Implement" });
    expect(await within(implementCol).findByText("Ship landing page v2")).toBeInTheDocument();
  });

  it("archives a ticket from any stage into the read-only Archive panel and refreshes on SSE events", async () => {
    const user = userEvent.setup();
    const now = "2026-11-28T10:00:00Z";
    const { api, emitEvent } = makeInMemoryAPI([
      {
        id: "t-1",
        board_id: "board-1",
        column_id: "col-implement",
        stage: "implement",
        title: "Deprecated experiment",
        description: "No longer needed",
        priority: "medium",
        tags: ["spike"],
        repository: "github.com/ThomasLamirault/SoFa",
        execution_status: "idle",
        column_entered_at: now,
        archived_at: null,
        created_at: now,
        updated_at: now,
      },
    ]);

    render(<App api={api} />);

    await user.click(await screen.findByText("Deprecated experiment"));
    const dialog = await screen.findByRole("dialog", { name: /ticket details/i });
    await user.click(within(dialog).getByRole("button", { name: /archive ticket/i }));

    expect(screen.queryByText("Deprecated experiment")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /archive/i }));
    const archivePanel = await screen.findByRole("region", { name: /archive/i });
    expect(await within(archivePanel).findByText("Deprecated experiment")).toBeInTheDocument();
    expect(within(archivePanel).queryByRole("button", { name: /save changes/i })).not.toBeInTheDocument();
    expect(within(archivePanel).queryByRole("button", { name: /archive ticket/i })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /back to board/i }));
    await api.createTicket({
      title: "Arrived via SSE",
      description: "",
      priority: "high",
      tags: [],
      repository: "",
    });
    emitEvent("ticket.created");

    const draftCol = await screen.findByRole("region", { name: "Draft" });
    expect(await within(draftCol).findByText("Arrived via SSE")).toBeInTheDocument();
  });

  it("unseals Vault, saves a secret, creates an Agent Profile with skills, and assigns it to Design", async () => {
    const user = userEvent.setup();
    const { api } = makeInMemoryAPI([], {
      vaultStatus: { initialized: true, sealed: true, authenticated: false },
      discoveredSkills: [
        {
          name: "grill-with-docs",
          description: "Stress-test design specs",
          path: "/Users/thomaslamirault/.gemini/config/skills/grill-with-docs",
          library_id: "lib-1",
        },
      ],
    });

    render(<App api={api} />);

    // Sealed Vault banner is visible
    expect(await screen.findByText(/vault is sealed/i)).toBeInTheDocument();

    // Open Settings -> Vault tab, unseal, and store a secret
    await user.click(screen.getByRole("button", { name: /settings/i }));
    await user.click(screen.getByRole("tab", { name: /vault/i }));

    await user.type(screen.getByLabelText(/unseal key/i), "my-unseal-key");
    await user.type(screen.getByLabelText(/vault token/i), "my-root-token");
    await user.click(screen.getByRole("button", { name: /unseal vault/i }));

    await user.type(screen.getByLabelText(/secret name/i), "anthropic-api-key");
    await user.type(screen.getByLabelText(/secret value/i), "sk-ant-123");
    await user.click(screen.getByRole("button", { name: /save secret/i }));
    expect(await screen.findByText("anthropic-api-key")).toBeInTheDocument();

    // Agent Profiles tab: add Skill Library, check skill & secret, create profile
    await user.click(screen.getByRole("tab", { name: /agent profiles/i }));
    await user.type(screen.getByLabelText(/skill library path/i), "/Users/thomaslamirault/.gemini/config/skills");
    await user.click(screen.getByRole("button", { name: /add library/i }));
    expect(await screen.findByLabelText(/grill-with-docs/i)).toBeInTheDocument();

    await user.type(screen.getByLabelText(/profile name/i), "Claude-Architect");
    await user.type(screen.getByLabelText(/provider/i), "anthropic");
    await user.type(screen.getByLabelText(/^model$/i), "claude-sonnet-4-5");
    await user.click(screen.getByLabelText(/grill-with-docs/i));
    await user.click(screen.getByLabelText(/anthropic-api-key/i));
    await user.click(screen.getByRole("button", { name: /create profile/i }));
    expect(await screen.findByText("Claude-Architect")).toBeInTheDocument();

    // Edit existing Agent Profile: update model & add a custom skill path
    await user.click(screen.getByRole("button", { name: /edit profile claude-architect/i }));
    const modelInput = screen.getByLabelText(/^model$/i);
    await user.clear(modelInput);
    await user.type(modelInput, "claude-opus-4-5");
    await user.type(screen.getByLabelText(/custom skill path/i), "~/skills/pm/prd");
    await user.click(screen.getByRole("button", { name: /add skill path/i }));
    await user.click(screen.getByRole("button", { name: /update profile/i }));
    expect(await screen.findByText(/claude-opus-4-5/i)).toBeInTheDocument();
    expect(screen.getByText("prd")).toBeInTheDocument();

    // Columns tab: assign Claude-Architect to Design
    await user.click(screen.getByRole("tab", { name: /columns/i }));
    const designSelect = await screen.findByLabelText(/design agent profile/i);
    await user.selectOptions(designSelect, "prof-1");

    expect(screen.getByRole("tab", { name: /deploy targets/i })).toBeInTheDocument();

    // Return to Board and verify Design column shows assigned profile name
    await user.click(screen.getByRole("button", { name: /back to board/i }));
    const designCol = await screen.findByRole("region", { name: "Design" });
    expect(await within(designCol).findByText("Claude-Architect")).toBeInTheDocument();
  });

  it("attaches interactive terminal drawer to selected ticket, streams output, sends input, and triggers rerun", async () => {
    const user = userEvent.setup();
    const now = "2026-11-28T10:00:00Z";
    const { api } = makeInMemoryAPI([
      {
        id: "t-term",
        board_id: "board-1",
        column_id: "col-design",
        stage: "design",
        title: "Design auth flow",
        description: "OAuth2 PKCE",
        priority: "high",
        tags: ["auth"],
        repository: "github.com/ThomasLamirault/sofa",
        execution_status: "waiting_input",
        column_entered_at: now,
        archived_at: null,
        created_at: now,
        updated_at: now,
      },
    ]);

    const sentInputs: string[] = [];
    const transport: TerminalTransport = {
      connect(_ticketId, onData) {
        queueMicrotask(() => onData("Agent asks: Which DB should we use?\n"));
        return {
          sendInput(data) {
            sentInputs.push(data);
            onData(`You answered: ${data}`);
          },
          resize() {},
          close() {},
        };
      },
    };

    render(<App api={api} terminalTransport={transport} />);

    // Execution status badge is shown on the card
    const designCol = await screen.findByRole("region", { name: "Design" });
    expect(await within(designCol).findByText(/waiting_input/i)).toBeInTheDocument();

    // Open interactive terminal for the ticket
    await user.click(within(designCol).getByRole("button", { name: /^terminal$/i }));
    const termDrawer = await screen.findByRole("region", { name: /interactive terminal/i });
    expect(await within(termDrawer).findByText(/which db should we use/i)).toBeInTheDocument();

    // Send interactive human answer
    await user.type(within(termDrawer).getByLabelText(/terminal input/i), "PostgreSQL");
    await user.click(within(termDrawer).getByRole("button", { name: /send/i }));
    expect(sentInputs).toContain("PostgreSQL\n");
    expect(await within(termDrawer).findByText(/you answered: postgresql/i)).toBeInTheDocument();

    // Trigger Rerun
    await user.click(within(termDrawer).getByRole("button", { name: /rerun/i }));
    expect(await within(designCol).findByText(/^running$/i)).toBeInTheDocument();
    expect(within(designCol).getByText("1 running")).toBeInTheDocument();
  });

  it("displays coverage badges and Draft PR link and shows artifacts in Details and Archive", async () => {
    const user = userEvent.setup();
    const now = "2026-11-28T10:00:00Z";
    const { api } = makeInMemoryAPI(
      [
        {
          id: "t-done",
          board_id: "board-1",
          column_id: "col-done",
          stage: "done",
          title: "Release billing v2",
          description: "Stripe webhook support",
          priority: "high",
          tags: ["billing"],
          repository: "github.com/ThomasLamirault/sofa",
          pr_url: "https://github.com/ThomasLamirault/sofa/pull/12",
          test_metrics: {
            tests_passed: 24,
            tests_failed: 0,
            code_coverage_pct: 88.4,
            functional_passed: 4,
            functional_total: 5,
          },
          execution_status: "ready",
          column_entered_at: now,
          archived_at: null,
          created_at: now,
          updated_at: now,
        },
      ],
      {
        artifacts: [
          {
            id: "art-1",
            ticket_id: "t-done",
            stage_run_id: "run-1",
            stage: "design",
            kind: "design.md",
            file_path: "/tmp/design.md",
            content: "# Billing Design\nIdempotent webhook handler",
            created_at: now,
          },
          {
            id: "art-2",
            ticket_id: "t-done",
            stage_run_id: "run-4",
            stage: "done",
            kind: "final-report.md",
            file_path: "/tmp/final-report.md",
            content: "# Final Report — Release billing v2\nCoverage 88.4%",
            created_at: now,
          },
        ],
      },
    );

    render(<App api={api} />);

    // Coverage badges and PR link appear on the Done card
    const doneCol = await screen.findByRole("region", { name: "Done" });
    expect(await within(doneCol).findByText(/code 88\.4%/i)).toBeInTheDocument();
    expect(within(doneCol).getByText(/func 4\/5/i)).toBeInTheDocument();
    expect(within(doneCol).getByRole("link", { name: /draft pr/i })).toHaveAttribute(
      "href",
      "https://github.com/ThomasLamirault/sofa/pull/12",
    );

    // Open Ticket Details and inspect Artifacts; no target selector is shown on tickets.
    await user.click(within(doneCol).getByText("Release billing v2"));
    const dialog = await screen.findByRole("dialog", { name: /ticket details/i });
    expect(within(dialog).queryByLabelText(/deploy target/i)).not.toBeInTheDocument();

    expect(await within(dialog).findByText("final-report.md")).toBeInTheDocument();
    expect(within(dialog).getByText(/idempotent webhook handler/i)).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: /export report/i })).toHaveAttribute(
      "href",
      "/api/tickets/t-done/report",
    );

    // Archive and verify artifacts/report link remain accessible in Archive panel
    await user.click(within(dialog).getByRole("button", { name: /archive ticket/i }));
    await user.click(screen.getByRole("button", { name: /^archive$/i }));
    const archivePanel = await screen.findByRole("region", { name: /archive/i });
    expect(await within(archivePanel).findByText("Release billing v2")).toBeInTheDocument();
    expect(within(archivePanel).getByRole("link", { name: /export report/i })).toHaveAttribute(
      "href",
      "/api/tickets/t-done/report",
    );
  });

  it("manages Projects with Vault variables in the Projects tab and associates a new Ticket with a Project", async () => {
    const user = userEvent.setup();
    const { api } = makeInMemoryAPI();

    render(<App api={api} />);
    await screen.findByRole("region", { name: "Draft" });

    // Open Projects tab from the top navigation bar
    await user.click(screen.getByRole("button", { name: /^projects$/i }));
    const projectsPanel = await screen.findByRole("region", { name: /projects/i });

    // Create a Project
    await user.type(within(projectsPanel).getByLabelText(/project name/i), "SoFa App");
    await user.type(within(projectsPanel).getByLabelText(/project repository/i), "~/Workspaces/WorkspaceDev/sofa");
    await user.type(within(projectsPanel).getByLabelText(/project description/i), "Main software factory app");
    await user.click(within(projectsPanel).getByLabelText(/configure deployment for this project/i));
    await user.selectOptions(within(projectsPanel).getByLabelText(/deployment type/i), "lightsail");
    await user.type(within(projectsPanel).getByLabelText(/^host$/i), "203.0.113.10");
    await user.type(within(projectsPanel).getByLabelText(/^user$/i), "deploy");
    await user.type(within(projectsPanel).getByLabelText(/build & deploy instructions/i), "Deploy using compose");
    await user.click(within(projectsPanel).getByRole("button", { name: /create project/i }));

    expect(await within(projectsPanel).findByText("SoFa App")).toBeInTheDocument();
    expect((await api.listProjects())[0].deployment_config?.target_type).toBe("lightsail");
    expect(within(projectsPanel).getByText("lightsail")).toBeInTheDocument();
    expect(within(projectsPanel).getByText(/confirmation required/i)).toBeInTheDocument();

    // Add a Vault variable to the Project
    await user.type(within(projectsPanel).getByLabelText(/variable name/i), "STAGING_API_KEY");
    await user.type(within(projectsPanel).getByLabelText(/variable value/i), "secret-val-123");
    await user.click(within(projectsPanel).getByRole("button", { name: /save variable/i }));
    expect(await within(projectsPanel).findByText("STAGING_API_KEY")).toBeInTheDocument();

    // Configure Laya Transition Gate on Design -> Implement
    await user.selectOptions(
      within(projectsPanel).getByLabelText(/sofa app design → implement mode/i),
      "laya",
    );
    await user.selectOptions(
      within(projectsPanel).getByLabelText(/sofa app design → implement fallback/i),
      "draft",
    );
    await user.click(within(projectsPanel).getByRole("button", { name: /save transition gates/i }));
    expect(await within(projectsPanel).findByText(/transition gates saved/i)).toBeInTheDocument();

    // Return to Board, create a Ticket, and associate it with SoFa App (no separate Repository input on tickets)
    await user.click(screen.getByRole("button", { name: /back to board/i }));
    await user.click(screen.getByRole("button", { name: /new ticket/i }));
    const dialog = screen.getByRole("dialog", { name: /create draft ticket/i });
    expect(within(dialog).queryByLabelText(/repository/i)).not.toBeInTheDocument();
    await user.type(within(dialog).getByLabelText(/title/i), "Add dark theme");
    await user.selectOptions(within(dialog).getByLabelText(/^project$/i), "proj-1");
    await user.click(within(dialog).getByRole("button", { name: /create ticket/i }));

    const draftCol = screen.getByRole("region", { name: "Draft" });
    expect(await within(draftCol).findByText("Add dark theme")).toBeInTheDocument();
    expect(within(draftCol).getByText("SoFa App")).toBeInTheDocument();
  });

  it("saves and reloads the Test → Deploy target without showing selectors on other gates", async () => {
    const user = userEvent.setup();
    const target = {
      id: "target-prod",
      name: "Production",
      target_type: "ssh" as const,
      config: {},
      instructions: "",
      require_confirmation: true,
      allowed_secrets: [],
      default_repository: "",
      created_at: "2026-12-12T00:00:00Z",
      updated_at: "2026-12-12T00:00:00Z",
    };
    const { api } = makeInMemoryAPI([], { deployTargets: [target] });

    const app = render(<App api={api} />);
    await screen.findByRole("region", { name: "Draft" });
    await user.click(screen.getByRole("button", { name: /^projects$/i }));
    const projectsPanel = await screen.findByRole("region", { name: /projects/i });

    await user.type(within(projectsPanel).getByLabelText(/project name/i), "Deployments");
    await user.click(within(projectsPanel).getByRole("button", { name: /create project/i }));

    const testDeployTarget = await within(projectsPanel).findByLabelText(
      /deployments test → deploy deploy target/i,
    );
    expect(within(projectsPanel).queryByLabelText(/deployments draft → design deploy target/i)).not.toBeInTheDocument();
    expect(within(projectsPanel).queryByLabelText(/deployments design → implement deploy target/i)).not.toBeInTheDocument();
    expect(within(projectsPanel).queryByLabelText(/deployments implement → test deploy target/i)).not.toBeInTheDocument();
    expect(within(projectsPanel).queryByLabelText(/deployments deploy → done deploy target/i)).not.toBeInTheDocument();
    expect(within(testDeployTarget).getByRole("option", { name: "None" })).toHaveValue("");
    expect(within(testDeployTarget).getByRole("option", { name: "Production" })).toHaveValue("target-prod");

    await user.selectOptions(testDeployTarget, "target-prod");
    await user.click(within(projectsPanel).getByRole("button", { name: /save transition gates/i }));
    expect(await within(projectsPanel).findByText(/transition gates saved/i)).toBeInTheDocument();
    expect((await api.listProjects())[0].transition_gates?.test?.deploy_target_id).toBe("target-prod");

    app.unmount();
    render(<App api={api} />);
    await screen.findByRole("region", { name: "Draft" });
    await user.click(screen.getByRole("button", { name: /^projects$/i }));
    const reloadedPanel = await screen.findByRole("region", { name: /projects/i });
    expect(await within(reloadedPanel).findByLabelText(/deployments test → deploy deploy target/i)).toHaveValue("target-prod");
  });

  it("creates, edits, and deletes Deploy Targets from Settings", async () => {
    const user = userEvent.setup();
    const { api } = makeInMemoryAPI([], { vaultSecrets: ["deploy-key"] });
    render(<App api={api} />);
    await screen.findByRole("region", { name: "Draft" });
    await user.click(screen.getByRole("button", { name: /^settings$/i }));
    const settings = await screen.findByRole("region", { name: /settings/i });
    const targetsTab = within(settings).getByRole("tab", { name: /deploy targets/i });
    expect(targetsTab).toBeInTheDocument();

    await user.click(targetsTab);
    await user.type(screen.getByLabelText(/target name/i), "Staging deploy");
    await user.selectOptions(screen.getByLabelText(/target type/i), "lightsail");
    await user.type(screen.getByLabelText(/^host$/i), "10.0.0.5");
    await user.type(screen.getByLabelText(/^user$/i), "ubuntu");
    fireEvent.change(screen.getByLabelText(/additional target configuration/i), {
      target: { value: '{"region":"eu-west-3"}' },
    });
    await user.type(screen.getByLabelText(/default repository/i), "https://example.test/repo");
    await user.click(screen.getByLabelText(/deploy-key/i));
    expect(screen.getByLabelText(/require human confirmation/i)).toBeChecked();
    await user.click(screen.getByRole("button", { name: /create target/i }));
    expect(await screen.findByText("Staging deploy")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /edit deploy target staging deploy/i }));
    expect(screen.getByLabelText(/deploy-key/i)).toBeChecked();
    expect(screen.getByLabelText(/^host$/i)).toHaveValue("10.0.0.5");
    expect(screen.getByLabelText(/require human confirmation/i)).toBeChecked();
    const targetName = screen.getByLabelText(/target name/i);
    await user.clear(targetName);
    await user.type(targetName, "Production deploy");
    await user.click(screen.getByLabelText(/require human confirmation/i));
    await user.click(screen.getByRole("button", { name: /update target/i }));
    expect(await screen.findByText("Production deploy")).toBeInTheDocument();
    expect(screen.getByText(/auto-confirm/)).toBeInTheDocument();
    expect(screen.queryByText("Staging deploy")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /delete deploy target production deploy/i }));
    expect(screen.queryByText("Production deploy")).not.toBeInTheDocument();
  });

  it("renders a bottom-right Scroll to top button that smoothly scrolls to top", async () => {
    const user = userEvent.setup();
    const { api } = makeInMemoryAPI();
    const scrollTo = vi.fn();
    const origScrollTo = window.scrollTo;
    window.scrollTo = scrollTo;
    try {
      render(<App api={api} />);
      await screen.findByRole("region", { name: "Draft" });

      const btn = screen.getByRole("button", { name: /scroll to top/i });
      expect(btn).toBeInTheDocument();
      await user.click(btn);
      expect(scrollTo).toHaveBeenCalledWith({ top: 0, behavior: "smooth" });
    } finally {
      window.scrollTo = origScrollTo;
    }
  });

  it("displays per-status ticket counts below each column title", async () => {
    const now = "2026-12-12T10:00:00Z";
    const mk = (id: string, stage: Stage, colId: string, status: ExecutionStatus): Ticket => ({
      id,
      board_id: "board-1",
      column_id: colId,
      stage,
      title: `Ticket ${id}`,
      description: "",
      priority: "medium",
      tags: [],
      repository: "",
      execution_status: status,
      column_entered_at: now,
      archived_at: null,
      created_at: now,
      updated_at: now,
    });
    const { api } = makeInMemoryAPI([
      mk("t1", "implement", "col-implement", "running"),
      mk("t2", "implement", "col-implement", "queued"),
      mk("t3", "implement", "col-implement", "queued"),
      mk("t4", "implement", "col-implement", "waiting_input"),
      mk("t5", "implement", "col-implement", "failed"),
      mk("t6", "draft", "col-draft", "idle"),
    ]);

    render(<App api={api} />);
    const implCol = await screen.findByRole("region", { name: "Implement" });
    const implCounts = within(implCol).getByLabelText("Implement status counts");
    expect(within(implCounts).getByText("1 running")).toBeInTheDocument();
    expect(within(implCounts).getByText("1 waiting")).toBeInTheDocument();
    expect(within(implCounts).getByText("2 queued")).toBeInTheDocument();
    expect(within(implCounts).getByText("1 failed")).toBeInTheDocument();
    expect(within(implCounts).queryByText(/ready/)).not.toBeInTheDocument();

    const draftCol = screen.getByRole("region", { name: "Draft" });
    const draftCounts = within(draftCol).getByLabelText("Draft status counts");
    expect(within(draftCounts).getByText("1 idle")).toBeInTheDocument();
  });
});
