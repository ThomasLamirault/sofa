import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import App from "./App";
import type { Board, BoardFilter, CreateTicketInput, SofaAPI, Stage, Ticket, UpdateTicketInput } from "./types";

function makeInMemoryAPI(initialTickets: Ticket[] = []): {
  api: SofaAPI;
  emitEvent: (eventType: string) => void;
} {
  let nextID = initialTickets.length + 1;
  const tickets: Ticket[] = initialTickets.map((t) => ({ ...t, tags: [...t.tags] }));
  const listeners = new Set<(eventType: string) => void>();

  const stageMeta: { stage: Stage; name: string }[] = [
    { stage: "draft", name: "Draft" },
    { stage: "design", name: "Design" },
    { stage: "implement", name: "Implement" },
    { stage: "test", name: "Test" },
    { stage: "deploy", name: "Deploy" },
    { stage: "done", name: "Done" },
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
        columns: stageMeta.map((m, pos) => ({
          id: `col-${m.stage}`,
          board_id: "board-1",
          stage: m.stage,
          name: m.name,
          position: pos,
          max_concurrency: 1,
          timeout_seconds: 1800,
          tickets: active
            .filter((t) => t.stage === m.stage)
            .sort((a, b) => priorityRank[a.priority] - priorityRank[b.priority]),
        })),
      };
    },
    async createTicket(input: CreateTicketInput): Promise<Ticket> {
      const now = new Date().toISOString();
      const created: Ticket = {
        id: `t-${nextID++}`,
        board_id: "board-1",
        column_id: "col-draft",
        stage: "draft",
        title: input.title,
        description: input.description,
        priority: input.priority,
        tags: [...input.tags],
        repository: input.repository,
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
    async listArchive(): Promise<Ticket[]> {
      return tickets.filter((t) => Boolean(t.archived_at)).map((t) => ({ ...t }));
    },
    subscribeEvents(onEvent: (eventType: string) => void): () => void {
      listeners.add(onEvent);
      return () => listeners.delete(onEvent);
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
    await user.type(within(dialog).getByLabelText(/repository/i), "github.com/ThomasLamirault/SoFa");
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

    // Filter by tag
    await user.type(screen.getByLabelText(/filter by tag/i), "temporal");
    expect(await screen.findByText("Design Temporal workflow")).toBeInTheDocument();
    expect(screen.queryByText("Ship landing page")).not.toBeInTheDocument();

    // Clear filter
    await user.clear(screen.getByLabelText(/filter by tag/i));
    expect(await screen.findByText("Ship landing page")).toBeInTheDocument();

    // Open ticket in Done, edit its title, and reopen it back into Implement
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

    // Open ticket in Implement and archive it
    await user.click(await screen.findByText("Deprecated experiment"));
    const dialog = await screen.findByRole("dialog", { name: /ticket details/i });
    await user.click(within(dialog).getByRole("button", { name: /archive ticket/i }));

    // Removed from active board
    expect(screen.queryByText("Deprecated experiment")).not.toBeInTheDocument();

    // Open Archive panel and verify read-only display
    await user.click(screen.getByRole("button", { name: /archive/i }));
    const archivePanel = await screen.findByRole("region", { name: /archive/i });
    expect(await within(archivePanel).findByText("Deprecated experiment")).toBeInTheDocument();
    expect(within(archivePanel).queryByRole("button", { name: /save changes/i })).not.toBeInTheDocument();
    expect(within(archivePanel).queryByRole("button", { name: /archive ticket/i })).not.toBeInTheDocument();

    // Switch back to board and simulate an external SSE ticket.created event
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
});
