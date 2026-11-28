import { render, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TerminalDrawer } from "./TerminalDrawer";
import type { TerminalTransport, Ticket } from "./types";

const writtenChunks: string[] = [];
const fitCalls: number[] = [];

vi.mock("@xterm/xterm", () => ({
  Terminal: class MockXTerm {
    rows = 24;
    cols = 100;
    loadAddon() {}
    open() {}
    write(chunk: string) {
      writtenChunks.push(chunk);
    }
    onData() {}
    dispose() {}
  },
}));

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class MockFitAddon {
    fit() {
      fitCalls.push(1);
    }
  },
}));

describe("TerminalDrawer xterm buffering", () => {
  it("buffers initial WebSocket chunks arriving before async xterm.js mounts and flushes them in order", async () => {
    writtenChunks.length = 0;
    fitCalls.length = 0;

    // Enable browser xterm path in jsdom
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      value: vi.fn().mockReturnValue({ matches: false }),
    });

    const resizes: Array<{ rows: number; cols: number }> = [];
    const transport: TerminalTransport = {
      connect(_ticketId, onData) {
        // Emit history chunks synchronously BEFORE dynamic import("@xterm/xterm") resolves
        onData("Line 1: initial replay\r\n");
        onData("Line 2: agent thinking\r\n");
        return {
          sendInput() {},
          resize(rows, cols) {
            resizes.push({ rows, cols });
          },
          close() {},
        };
      },
    };

    const ticket: Ticket = {
      id: "t-buf",
      board_id: "b-1",
      column_id: "c-design",
      stage: "design",
      title: "Dark theme",
      description: "",
      priority: "high",
      tags: [],
      repository: "~/Workspaces/WorkspaceDev/sofa",
      execution_status: "running",
      column_entered_at: "2026-11-28T10:00:00Z",
      archived_at: null,
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-28T10:00:00Z",
    };

    render(
      <TerminalDrawer
        ticket={ticket}
        transport={transport}
        onRerun={async () => {}}
        onClose={() => {}}
      />,
    );

    await waitFor(() => {
      expect(writtenChunks.join("")).toContain("Line 1: initial replay");
      expect(writtenChunks.join("")).toContain("Line 2: agent thinking");
    });
    expect(fitCalls.length).toBeGreaterThan(0);
    expect(resizes.length).toBeGreaterThan(0);
  });
});
