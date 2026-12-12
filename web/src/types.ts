export type Stage = "draft" | "design" | "implement" | "test" | "deploy" | "done";

export type Priority = "high" | "medium" | "low";

export type ExecutionStatus =
  | "idle"
  | "queued"
  | "running"
  | "waiting_input"
  | "ready"
  | "failed"
  | "cancelled";

export type TransitionGateMode = "human" | "laya" | "agent_profile";

export type GateVerdict = "advance" | "reject" | "escalate";

export interface TransitionGate {
  mode: TransitionGateMode;
  agent_profile_id?: string | null;
  fallback_stage: Stage;
  confidence_threshold: number;
  criteria: string;
  deploy_target_id?: string | null;
}

export interface GateDecision {
  id: string;
  ticket_id: string;
  stage_run_id?: string | null;
  from_stage: Stage;
  to_stage: Stage;
  engine: TransitionGateMode;
  verdict: GateVerdict;
  confidence: number;
  reason: string;
  created_at: string;
}

export interface TestMetrics {
  tests_passed: number;
  tests_failed: number;
  code_coverage_pct: number;
  functional_passed: number;
  functional_total: number;
}

export interface Artifact {
  id: string;
  ticket_id: string;
  stage_run_id: string;
  stage: Stage;
  kind: string;
  file_path: string;
  content: string;
  created_at: string;
}

export interface Ticket {
  id: string;
  board_id: string;
  column_id: string;
  stage: Stage;
  title: string;
  description: string;
  priority: Priority;
  tags: string[];
  project_id?: string | null;
  project_name?: string;
  repository: string;
  deploy_target_id?: string | null;
  branch_name?: string;
  pr_url?: string;
  test_metrics?: TestMetrics | null;
  execution_status: ExecutionStatus;
  gate_needs_review?: boolean;
  auto_reject_count?: number;
  column_entered_at: string;
  archived_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface Column {
  id: string;
  board_id: string;
  stage: Stage;
  name: string;
  position: number;
  agent_profile_id?: string | null;
  agent_profile_name?: string;
  stage_prompt: string;
  max_concurrency: number;
  timeout_seconds: number;
  tickets: Ticket[];
}

export interface Board {
  id: string;
  name: string;
  columns: Column[];
  created_at: string;
}

export interface BoardFilter {
  project_id?: string;
  repository?: string;
  tag?: string;
  priority?: Priority | "";
  status?: ExecutionStatus | "";
}

export interface CreateTicketInput {
  title: string;
  description: string;
  priority: Priority;
  tags: string[];
  project_id?: string;
  repository?: string;
}

export interface UpdateTicketInput {
  title?: string;
  description?: string;
  priority?: Priority;
  tags?: string[];
  project_id?: string;
  clear_project?: boolean;
  repository?: string;
}

export interface VaultStatus {
  initialized: boolean;
  sealed: boolean;
  authenticated: boolean;
}

export interface VaultInitResult {
  unseal_key: string;
  root_token: string;
}

export interface SkillLibrary {
  id: string;
  label: string;
  path: string;
}

export interface Skill {
  name: string;
  description: string;
  path: string;
  library_id: string;
}

export interface AgentProfile {
  id: string;
  name: string;
  runner_type: string;
  provider: string;
  model: string;
  base_url: string;
  api_key_secret_name: string;
  thinking_level: string;
  token_budget: number;
  system_prompt: string;
  selected_skills: string[];
  allowed_secrets: string[];
}

export type AgentProfileInput = Omit<AgentProfile, "id">;
export type UpdateAgentProfileInput = Partial<AgentProfileInput>;

export type DeployTargetType = "ssh" | "lightsail" | "docker-host" | "custom";

export type DeployTargetInput = Omit<DeployTarget, "id" | "created_at" | "updated_at">;
export type UpdateDeployTargetInput = Partial<DeployTargetInput>;

export interface UpdateColumnInput {
  agent_profile_id?: string;
  clear_profile?: boolean;
  stage_prompt?: string;
  max_concurrency?: number;
  timeout_seconds?: number;
}

export interface StageRun {
  id: string;
  ticket_id: string;
  stage: Stage;
  agent_profile_id?: string | null;
  session_id: string;
  status: ExecutionStatus;
  tokens_in: number;
  tokens_out: number;
  error_message?: string;
  started_at: string;
  ended_at?: string | null;
}

export interface TerminalConnection {
  sendInput(data: string): void;
  resize(rows: number, cols: number): void;
  close(): void;
}

export interface TerminalTransport {
  connect(ticketId: string, onData: (chunk: string) => void): TerminalConnection;
  connectManager?(onData: (chunk: string) => void): TerminalConnection;
}

export type ManagerTrigger = "periodic" | "done" | "manual";
export type ManagerRunStatus =
  | "idle"
  | "running"
  | "waiting_input"
  | "ready"
  | "unchanged"
  | "failed"
  | "cancelled";
export type ProposalKind = "archive_ticket" | "needs_review" | "orphan_cleanup";
export type ProposalStatus = "pending" | "approved" | "dismissed";

export interface FactoryManagerConfig {
  enabled: boolean;
  agent_profile_id?: string | null;
  agent_profile_name?: string;
  interval_seconds: number;
  check_on_done: boolean;
  system_prompt: string;
  last_state_hash?: string;
  last_checked_at?: string | null;
  next_check_at?: string | null;
  updated_at: string;
}

export interface UpdateFactoryManagerConfigInput {
  enabled?: boolean;
  agent_profile_id?: string;
  clear_profile?: boolean;
  interval_seconds?: number;
  check_on_done?: boolean;
  system_prompt?: string;
}

export interface ManagerRun {
  id: string;
  trigger: ManagerTrigger;
  trigger_ticket_id?: string | null;
  status: ManagerRunStatus;
  state_hash?: string;
  summary: string;
  audit_report?: string;
  tokens_in: number;
  tokens_out: number;
  error_message?: string;
  started_at: string;
  finished_at?: string | null;
}

export interface ManagerProposal {
  id: string;
  manager_run_id?: string | null;
  kind: ProposalKind;
  status: ProposalStatus;
  fingerprint: string;
  title: string;
  reason: string;
  ticket_id?: string | null;
  ticket_title?: string;
  ticket_stage?: Stage;
  project_id?: string | null;
  project_name?: string;
  repository?: string;
  branch_name?: string;
  worktree_path?: string;
  workflow_id?: string;
  metadata?: Record<string, unknown>;
  created_at: string;
  resolved_at?: string | null;
}

export interface FactoryManagerState {
  config: FactoryManagerConfig;
  status: ManagerRunStatus;
  active_run_id?: string;
  pending_check: boolean;
  runs: ManagerRun[];
  proposals: ManagerProposal[];
}

export interface BulkApproveResult {
  approved: ManagerProposal[];
  errors: Record<string, string>;
}

export interface AppSettings {
  repositories_root: string;
}

export interface DeployTarget {
  id: string;
  name: string;
  target_type: "ssh" | "lightsail" | "docker-host" | "custom";
  config: Record<string, unknown>;
  instructions: string;
  require_confirmation: boolean;
  allowed_secrets: string[];
  default_repository: string;
  created_at: string;
  updated_at: string;
}

export interface ProjectDeploymentConfig {
  target_type: "ssh" | "lightsail" | "docker-host" | "custom";
  config: Record<string, unknown>;
  instructions: string;
  require_confirmation: boolean;
  allowed_secrets: string[];
}

export interface Project {
  id: string;
  name: string;
  description: string;
  repository: string;
  deployment_config?: ProjectDeploymentConfig | null;
  variable_names: string[];
  transition_gates?: Partial<Record<Stage, TransitionGate>>;
}

export interface ProjectInput {
  name: string;
  description: string;
  repository: string;
  deployment_config?: ProjectDeploymentConfig;
  transition_gates?: Partial<Record<Stage, TransitionGate>>;
}

export interface UpdateProjectInput {
  name?: string;
  description?: string;
  repository?: string;
  deployment_config?: ProjectDeploymentConfig;
  clear_deployment?: boolean;
  transition_gates?: Partial<Record<Stage, TransitionGate>>;
}

export interface SofaAPI {
  getBoard(filter?: BoardFilter): Promise<Board>;
  createTicket(input: CreateTicketInput): Promise<Ticket>;
  updateTicket(id: string, input: UpdateTicketInput): Promise<Ticket>;
  moveTicket(id: string, stage: Stage): Promise<Ticket>;
  archiveTicket(id: string): Promise<Ticket>;
  rerunTicket(id: string): Promise<StageRun>;
  listTicketRuns(id: string): Promise<StageRun[]>;
  listGateDecisions(ticketId: string): Promise<GateDecision[]>;
  listArtifacts(ticketId: string): Promise<Artifact[]>;
  getReportMarkdown(ticketId: string): Promise<string>;
  listArchive(): Promise<Ticket[]>;
  subscribeEvents(onEvent: (eventType: string) => void): () => void;

  getVaultStatus(): Promise<VaultStatus>;
  initVault(): Promise<VaultInitResult>;
  unsealVault(unsealKey: string, token: string): Promise<VaultStatus>;
  listSecrets(): Promise<string[]>;
  putSecret(name: string, value: string): Promise<void>;
  deleteSecret(name: string): Promise<void>;

  listSkillLibraries(): Promise<SkillLibrary[]>;
  createSkillLibrary(label: string, path: string): Promise<SkillLibrary>;
  deleteSkillLibrary(id: string): Promise<void>;
  listSkills(): Promise<Skill[]>;
  discoverOllamaModels(baseUrl?: string): Promise<string[]>;
  discoverProviderModels?(provider: string, baseUrl?: string): Promise<string[]>;

  listAgentProfiles(): Promise<AgentProfile[]>;
  createAgentProfile(input: AgentProfileInput): Promise<AgentProfile>;
  updateAgentProfile(id: string, input: UpdateAgentProfileInput): Promise<AgentProfile>;
  deleteAgentProfile(id: string): Promise<void>;

  listDeployTargets(): Promise<DeployTarget[]>;
  createDeployTarget(input: DeployTargetInput): Promise<DeployTarget>;
  updateDeployTarget(id: string, input: UpdateDeployTargetInput): Promise<DeployTarget>;
  deleteDeployTarget(id: string): Promise<void>;

  updateColumn(id: string, input: UpdateColumnInput): Promise<Column>;

  getSettings(): Promise<AppSettings>;
  updateSettings(input: AppSettings): Promise<AppSettings>;

  listProjects(): Promise<Project[]>;
  createProject(input: ProjectInput): Promise<Project>;
  updateProject(id: string, input: UpdateProjectInput): Promise<Project>;
  deleteProject(id: string): Promise<void>;
  putProjectVariable(projectId: string, name: string, value: string): Promise<Project>;
  deleteProjectVariable(projectId: string, name: string): Promise<Project>;

  getFactoryManager?(): Promise<FactoryManagerState>;
  updateFactoryManagerConfig?(input: UpdateFactoryManagerConfigInput): Promise<FactoryManagerConfig>;
  triggerFactoryManagerRun?(): Promise<{ status: string }>;
  getManagerRunLog?(runId: string): Promise<{ run_id: string; log: string }>;
  approveManagerProposal?(id: string): Promise<ManagerProposal>;
  dismissManagerProposal?(id: string): Promise<ManagerProposal>;
  bulkApproveManagerProposals?(ids: string[]): Promise<BulkApproveResult>;
}
