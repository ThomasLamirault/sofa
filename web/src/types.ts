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

export interface Ticket {
  id: string;
  board_id: string;
  column_id: string;
  stage: Stage;
  title: string;
  description: string;
  priority: Priority;
  tags: string[];
  repository: string;
  execution_status: ExecutionStatus;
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
  repository: string;
}

export interface UpdateTicketInput {
  title?: string;
  description?: string;
  priority?: Priority;
  tags?: string[];
  repository?: string;
}

export interface SofaAPI {
  getBoard(filter?: BoardFilter): Promise<Board>;
  createTicket(input: CreateTicketInput): Promise<Ticket>;
  updateTicket(id: string, input: UpdateTicketInput): Promise<Ticket>;
  moveTicket(id: string, stage: Stage): Promise<Ticket>;
  archiveTicket(id: string): Promise<Ticket>;
  listArchive(): Promise<Ticket[]>;
  subscribeEvents(onEvent: (eventType: string) => void): () => void;
}
