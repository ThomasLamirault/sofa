import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { wsTerminalTransport } from "./api";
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
  it("requires an explicit confirmation action for a waiting Deploy run", async () => {
    const fetchMock = vi.fn().mockResolvedValue({ ok: true });
    vi.stubGlobal("fetch", fetchMock);
    const ticket: Ticket = {
      id: "t-deploy",
      board_id: "b-1",
      column_id: "c-deploy",
      stage: "deploy",
      title: "Deploy release",
      description: "",
      priority: "high",
      tags: [],
      repository: "",
      execution_status: "waiting_input",
      column_entered_at: "2026-11-28T10:00:00Z",
      archived_at: null,
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-28T10:00:00Z",
    };
    render(
      <TerminalDrawer
        ticket={ticket}
        runId="run-deploy"
        transport={{ connect: () => ({ sendInput() {}, resize() {}, close() {} }) }}
        onRerun={async () => {}}
        onClose={() => {}}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Approve deployment" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith("/api/runs/run-deploy/confirmation", expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ approved: true }),
      }));
    });
    vi.unstubAllGlobals();
  });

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

  it("reconnects WebSocket automatically when runId changes after a Rerun", async () => {
    writtenChunks.length = 0;
    let connectCount = 0;
    let closeCount = 0;

    Object.defineProperty(window, "matchMedia", {
      writable: true,
      value: vi.fn().mockReturnValue({ matches: false }),
    });

    const transport: TerminalTransport = {
      connect(_ticketId, onData) {
        connectCount++;
        const current = connectCount;
        queueMicrotask(() => onData(`Session #${current} output\r\n`));
        return {
          sendInput() {},
          resize() {},
          close() {
            closeCount++;
          },
        };
      },
    };

    const ticket: Ticket = {
      id: "t-rerun",
      board_id: "b-1",
      column_id: "c-design",
      stage: "design",
      title: "Dark theme",
      description: "",
      priority: "high",
      tags: [],
      repository: "",
      execution_status: "ready",
      column_entered_at: "2026-11-28T10:00:00Z",
      archived_at: null,
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-28T10:00:00Z",
    };

    const { rerender } = render(
      <TerminalDrawer
        ticket={ticket}
        runId="run-old"
        transport={transport}
        onRerun={async () => {}}
        onClose={() => {}}
      />,
    );

    await waitFor(() => {
      expect(writtenChunks.join("")).toContain("Session #1 output");
    });

    // Simulate a new StageRun starting after Rerun
    rerender(
      <TerminalDrawer
        ticket={{ ...ticket, execution_status: "running" }}
        runId="run-new"
        transport={transport}
        onRerun={async () => {}}
        onClose={() => {}}
      />,
    );

    await waitFor(() => {
      expect(connectCount).toBe(2);
      expect(closeCount).toBeGreaterThanOrEqual(1);
      expect(writtenChunks.join("")).toContain("Session #2 output");
    });
  });

  it("wsTerminalTransport decodes split multi-byte UTF-8 binary frames and flushes queued resize on open", () => {
    const sent: string[] = [];
    let instance: FakeWS | null = null;

    class FakeWS {
      static CONNECTING = 0;
      static OPEN = 1;
      readyState = FakeWS.CONNECTING;
      binaryType = "blob";
      onopen: (() => void) | null = null;
      onmessage: ((ev: { data: unknown }) => void) | null = null;
      constructor(_url: string) {
        instance = this;
      }
      send(data: string) {
        sent.push(data);
      }
      close() {}
    }

    const origWS = globalThis.WebSocket;
    (globalThis as unknown as { WebSocket: typeof FakeWS }).WebSocket = FakeWS;
    try {
      const received: string[] = [];
      const conn = wsTerminalTransport.connect("t-1", (chunk) => received.push(chunk));
      expect(instance).not.toBeNull();
      expect(instance!.binaryType).toBe("arraybuffer");

      // Resize called BEFORE socket finishes opening must be queued and sent on open
      conn.resize(30, 120);
      expect(sent).toHaveLength(0);

      instance!.readyState = FakeWS.OPEN;
      instance!.onopen?.();
      expect(sent).toEqual([JSON.stringify({ type: "resize", rows: 30, cols: 120 })]);

      // Split 3-byte UTF-8 box-drawing char '─' (0xE2 0x94 0x80) across two binary frames
      const part1 = new Uint8Array([0x61, 0xe2]).buffer;
      const part2 = new Uint8Array([0x94, 0x80, 0x62]).buffer;
      instance!.onmessage?.({ data: part1 });
      instance!.onmessage?.({ data: part2 });
      expect(received.join("")).toBe("a─b");
    } finally {
      globalThis.WebSocket = origWS;
    }
  });

  it("scrolls the terminal drawer into view on mount and whenever scrollNonce increments", async () => {
    const scrollIntoView = vi.fn();
    const origScrollIntoView = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoView;
    try {
      const transport: TerminalTransport = {
        connect: () => ({ sendInput() {}, resize() {}, close() {} }),
      };
      const ticket: Ticket = {
        id: "t-scroll",
        board_id: "b-1",
        column_id: "c-design",
        stage: "design",
        title: "Scroll test",
        description: "",
        priority: "medium",
        tags: [],
        repository: "",
        execution_status: "running",
        column_entered_at: "2026-12-12T10:00:00Z",
        archived_at: null,
        created_at: "2026-12-12T10:00:00Z",
        updated_at: "2026-12-12T10:00:00Z",
      };

      const { rerender } = render(
        <TerminalDrawer
          ticket={ticket}
          scrollNonce={1}
          transport={transport}
          onRerun={async () => {}}
          onClose={() => {}}
        />,
      );

      await waitFor(() => {
        expect(scrollIntoView).toHaveBeenCalledWith({ behavior: "smooth", block: "end" });
      });
      expect(scrollIntoView).toHaveBeenCalledTimes(1);

      // Re-clicking Terminal on the same ticket increments scrollNonce -> scrolls again
      rerender(
        <TerminalDrawer
          ticket={ticket}
          scrollNonce={2}
          transport={transport}
          onRerun={async () => {}}
          onClose={() => {}}
        />,
      );

      await waitFor(() => {
        expect(scrollIntoView).toHaveBeenCalledTimes(2);
      });
    } finally {
      HTMLElement.prototype.scrollIntoView = origScrollIntoView;
    }
  });
});
