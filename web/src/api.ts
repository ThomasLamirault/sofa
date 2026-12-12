import type {
  AgentProfile,
  AgentProfileInput,
  AppSettings,
  Artifact,
  Board,
  BoardFilter,
  BulkApproveResult,
  Column,
  CreateTicketInput,
  DeployTarget,
  DeployTargetInput,
  FactoryManagerConfig,
  FactoryManagerState,
  GateDecision,
  ManagerProposal,
  Project,
  ProjectInput,
  Skill,
  SkillLibrary,
  SofaAPI,
  Stage,
  StageRun,
  TerminalConnection,
  TerminalTransport,
  Ticket,
  UpdateAgentProfileInput,
  UpdateColumnInput,
  UpdateDeployTargetInput,
  UpdateFactoryManagerConfigInput,
  UpdateProjectInput,
  UpdateTicketInput,
  VaultInitResult,
  VaultStatus,
} from "./types";

async function requestJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: { "Content-Type": "application/json", ...(init?.headers ?? {}) },
    ...init,
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || `HTTP ${res.status}`);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export const httpSofaAPI: SofaAPI = {
  getBoard(filter?: BoardFilter): Promise<Board> {
    const params = new URLSearchParams();
    if (filter?.project_id) params.set("project_id", filter.project_id);
    if (filter?.repository) params.set("repository", filter.repository);
    if (filter?.tag) params.set("tag", filter.tag);
    if (filter?.priority) params.set("priority", filter.priority);
    if (filter?.status) params.set("status", filter.status);
    const qs = params.toString();
    return requestJSON<Board>(qs ? `/api/board?${qs}` : "/api/board");
  },

  createTicket(input: CreateTicketInput): Promise<Ticket> {
    return requestJSON<Ticket>("/api/tickets", {
      method: "POST",
      body: JSON.stringify(input),
    });
  },

  updateTicket(id: string, input: UpdateTicketInput): Promise<Ticket> {
    return requestJSON<Ticket>(`/api/tickets/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  moveTicket(id: string, stage: Stage): Promise<Ticket> {
    return requestJSON<Ticket>(`/api/tickets/${encodeURIComponent(id)}/move`, {
      method: "POST",
      body: JSON.stringify({ stage }),
    });
  },

  archiveTicket(id: string): Promise<Ticket> {
    return requestJSON<Ticket>(`/api/tickets/${encodeURIComponent(id)}/archive`, {
      method: "POST",
    });
  },

  rerunTicket(id: string): Promise<StageRun> {
    return requestJSON<StageRun>(`/api/tickets/${encodeURIComponent(id)}/rerun`, {
      method: "POST",
    });
  },

  listTicketRuns(id: string): Promise<StageRun[]> {
    return requestJSON<StageRun[]>(`/api/tickets/${encodeURIComponent(id)}/runs`);
  },

  listGateDecisions(ticketId: string): Promise<GateDecision[]> {
    return requestJSON<GateDecision[]>(`/api/tickets/${encodeURIComponent(ticketId)}/decisions`);
  },

  listArtifacts(ticketId: string): Promise<Artifact[]> {
    return requestJSON<Artifact[]>(`/api/tickets/${encodeURIComponent(ticketId)}/artifacts`);
  },

  async getReportMarkdown(ticketId: string): Promise<string> {
    const res = await fetch(`/api/tickets/${encodeURIComponent(ticketId)}/report`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.text();
  },

  listArchive(): Promise<Ticket[]> {
    return requestJSON<Ticket[]>("/api/archive");
  },

  subscribeEvents(onEvent: (eventType: string) => void): () => void {
    if (typeof EventSource === "undefined") {
      return () => {};
    }
    const es = new EventSource("/api/events");
    const types = [
      "ticket.created",
      "ticket.updated",
      "ticket.moved",
      "ticket.archived",
      "column.updated",
      "manager.updated",
    ];
    const handler = (ev: Event) => onEvent(ev.type);
    for (const t of types) {
      es.addEventListener(t, handler);
    }
    return () => {
      for (const t of types) {
        es.removeEventListener(t, handler);
      }
      es.close();
    };
  },

  getVaultStatus(): Promise<VaultStatus> {
    return requestJSON<VaultStatus>("/api/vault/status");
  },

  initVault(): Promise<VaultInitResult> {
    return requestJSON<VaultInitResult>("/api/vault/init", { method: "POST" });
  },

  unsealVault(unsealKey: string, token: string): Promise<VaultStatus> {
    return requestJSON<VaultStatus>("/api/vault/unseal", {
      method: "POST",
      body: JSON.stringify({ unseal_key: unsealKey, token }),
    });
  },

  listSecrets(): Promise<string[]> {
    return requestJSON<string[]>("/api/vault/secrets");
  },

  async putSecret(name: string, value: string): Promise<void> {
    await requestJSON(`/api/vault/secrets/${encodeURIComponent(name)}`, {
      method: "PUT",
      body: JSON.stringify({ value }),
    });
  },

  async deleteSecret(name: string): Promise<void> {
    await requestJSON(`/api/vault/secrets/${encodeURIComponent(name)}`, {
      method: "DELETE",
    });
  },

  listSkillLibraries(): Promise<SkillLibrary[]> {
    return requestJSON<SkillLibrary[]>("/api/skill-libraries");
  },

  createSkillLibrary(label: string, path: string): Promise<SkillLibrary> {
    return requestJSON<SkillLibrary>("/api/skill-libraries", {
      method: "POST",
      body: JSON.stringify({ label, path }),
    });
  },

  async deleteSkillLibrary(id: string): Promise<void> {
    await requestJSON(`/api/skill-libraries/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  listSkills(): Promise<Skill[]> {
    return requestJSON<Skill[]>("/api/skills");
  },

  discoverOllamaModels(baseUrl?: string): Promise<string[]> {
    const qs = baseUrl ? `?base_url=${encodeURIComponent(baseUrl)}` : "";
    return requestJSON<string[]>(`/api/providers/ollama/models${qs}`);
  },

  discoverProviderModels(provider: string, baseUrl?: string): Promise<string[]> {
    const p = provider.trim().toLowerCase() || "ollama";
    if (p === "ollama") {
      return this.discoverOllamaModels(baseUrl);
    }
    return requestJSON<string[]>(`/api/providers/${encodeURIComponent(p)}/models`);
  },

  listAgentProfiles(): Promise<AgentProfile[]> {
    return requestJSON<AgentProfile[]>("/api/agent-profiles");
  },

  createAgentProfile(input: AgentProfileInput): Promise<AgentProfile> {
    return requestJSON<AgentProfile>("/api/agent-profiles", {
      method: "POST",
      body: JSON.stringify(input),
    });
  },

  updateAgentProfile(id: string, input: UpdateAgentProfileInput): Promise<AgentProfile> {
    return requestJSON<AgentProfile>(`/api/agent-profiles/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  async deleteAgentProfile(id: string): Promise<void> {
    await requestJSON(`/api/agent-profiles/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  listDeployTargets(): Promise<DeployTarget[]> {
    return requestJSON<DeployTarget[]>("/api/deploy-targets");
  },

  createDeployTarget(input: DeployTargetInput): Promise<DeployTarget> {
    return requestJSON<DeployTarget>("/api/deploy-targets", {
      method: "POST",
      body: JSON.stringify(input),
    });
  },

  updateDeployTarget(id: string, input: UpdateDeployTargetInput): Promise<DeployTarget> {
    return requestJSON<DeployTarget>(`/api/deploy-targets/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  async deleteDeployTarget(id: string): Promise<void> {
    await requestJSON(`/api/deploy-targets/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  updateColumn(id: string, input: UpdateColumnInput): Promise<Column> {
    return requestJSON<Column>(`/api/columns/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  getSettings(): Promise<AppSettings> {
    return requestJSON<AppSettings>("/api/settings");
  },

  updateSettings(input: AppSettings): Promise<AppSettings> {
    return requestJSON<AppSettings>("/api/settings", {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  listProjects(): Promise<Project[]> {
    return requestJSON<Project[]>("/api/projects");
  },

  createProject(input: ProjectInput): Promise<Project> {
    return requestJSON<Project>("/api/projects", {
      method: "POST",
      body: JSON.stringify(input),
    });
  },

  updateProject(id: string, input: UpdateProjectInput): Promise<Project> {
    return requestJSON<Project>(`/api/projects/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  async deleteProject(id: string): Promise<void> {
    await requestJSON(`/api/projects/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  putProjectVariable(projectId: string, name: string, value: string): Promise<Project> {
    return requestJSON<Project>(
      `/api/projects/${encodeURIComponent(projectId)}/variables/${encodeURIComponent(name)}`,
      {
        method: "PUT",
        body: JSON.stringify({ value }),
      },
    );
  },

  deleteProjectVariable(projectId: string, name: string): Promise<Project> {
    return requestJSON<Project>(
      `/api/projects/${encodeURIComponent(projectId)}/variables/${encodeURIComponent(name)}`,
      {
        method: "DELETE",
      },
    );
  },

  getFactoryManager(): Promise<FactoryManagerState> {
    return requestJSON<FactoryManagerState>("/api/manager");
  },

  updateFactoryManagerConfig(input: UpdateFactoryManagerConfigInput): Promise<FactoryManagerConfig> {
    return requestJSON<FactoryManagerConfig>("/api/manager/config", {
      method: "PATCH",
      body: JSON.stringify(input),
    });
  },

  triggerFactoryManagerRun(): Promise<{ status: string }> {
    return requestJSON<{ status: string }>("/api/manager/run", {
      method: "POST",
    });
  },

  getManagerRunLog(runId: string): Promise<{ run_id: string; log: string }> {
    return requestJSON<{ run_id: string; log: string }>(
      `/api/manager/runs/${encodeURIComponent(runId)}/log`,
    );
  },

  approveManagerProposal(id: string): Promise<ManagerProposal> {
    return requestJSON<ManagerProposal>(`/api/manager/proposals/${encodeURIComponent(id)}/approve`, {
      method: "POST",
    });
  },

  dismissManagerProposal(id: string): Promise<ManagerProposal> {
    return requestJSON<ManagerProposal>(`/api/manager/proposals/${encodeURIComponent(id)}/dismiss`, {
      method: "POST",
    });
  },

  bulkApproveManagerProposals(ids: string[]): Promise<BulkApproveResult> {
    return requestJSON<BulkApproveResult>("/api/manager/proposals/approve-bulk", {
      method: "POST",
      body: JSON.stringify({ ids }),
    });
  },
};

function openWebSocketTerminal(wsPath: string, onData: (chunk: string) => void): TerminalConnection {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  const ws = new WebSocket(`${proto}//${window.location.host}${wsPath}`);
  ws.binaryType = "arraybuffer";
  const decoder = new TextDecoder("utf-8");
  let pendingResize: { rows: number; cols: number } | null = null;

  ws.onopen = () => {
    if (pendingResize) {
      ws.send(JSON.stringify({ type: "resize", rows: pendingResize.rows, cols: pendingResize.cols }));
      pendingResize = null;
    }
  };

  ws.onmessage = (ev) => {
    if (ev.data instanceof ArrayBuffer) {
      const text = decoder.decode(new Uint8Array(ev.data), { stream: true });
      if (text) onData(text);
    } else if (typeof ev.data === "string") {
      onData(ev.data);
    }
  };

  return {
    sendInput(data: string) {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "input", data }));
      }
    },
    resize(rows: number, cols: number) {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "resize", rows, cols }));
      } else {
        pendingResize = { rows, cols };
      }
    },
    close() {
      ws.close();
    },
  };
}

export const wsTerminalTransport: TerminalTransport = {
  connect(ticketId: string, onData: (chunk: string) => void): TerminalConnection {
    return openWebSocketTerminal(`/ws/tickets/${encodeURIComponent(ticketId)}/terminal`, onData);
  },
  connectManager(onData: (chunk: string) => void): TerminalConnection {
    return openWebSocketTerminal("/ws/manager/terminal", onData);
  },
};
