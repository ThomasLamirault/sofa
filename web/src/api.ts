import type {
  Board,
  BoardFilter,
  CreateTicketInput,
  SofaAPI,
  Stage,
  Ticket,
  UpdateTicketInput,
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
  return (await res.json()) as T;
}

export const httpSofaAPI: SofaAPI = {
  getBoard(filter?: BoardFilter): Promise<Board> {
    const params = new URLSearchParams();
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

  listArchive(): Promise<Ticket[]> {
    return requestJSON<Ticket[]>("/api/archive");
  },

  subscribeEvents(onEvent: (eventType: string) => void): () => void {
    if (typeof EventSource === "undefined") {
      return () => {};
    }
    const es = new EventSource("/api/events");
    const types = ["ticket.created", "ticket.updated", "ticket.moved", "ticket.archived"];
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
};
