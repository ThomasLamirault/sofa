import { describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FactoryManagerBar } from "./FactoryManagerBar";
import { TerminalDrawer } from "./TerminalDrawer";
import type { FactoryManagerState, TerminalTransport } from "./types";

const sampleState: FactoryManagerState = {
  config: {
    enabled: true,
    agent_profile_id: "prof-1",
    agent_profile_name: "Claude-Supervisor",
    interval_seconds: 1800,
    check_on_done: true,
    system_prompt: "",
    last_checked_at: "2026-12-06T21:00:00Z",
    updated_at: "2026-12-06T21:00:00Z",
  },
  status: "ready",
  active_run_id: "run-1",
  pending_check: false,
  runs: [
    {
      id: "run-1",
      trigger: "done",
      status: "ready",
      summary: "Found 2 proposals",
      audit_report: "# Audit\nDuplicate ticket and orphan branch.",
      tokens_in: 500,
      tokens_out: 120,
      started_at: "2026-12-06T21:00:00Z",
      finished_at: "2026-12-06T21:00:05Z",
    },
  ],
  proposals: [
    {
      id: "prop-1",
      kind: "archive_ticket",
      status: "pending",
      fingerprint: "fp-1",
      title: "Archive duplicate ticket",
      reason: "Already merged into main",
      ticket_id: "t-1",
      ticket_title: "Duplicate fix",
      ticket_stage: "draft",
      branch_name: "sofa/t1-duplicate",
      created_at: "2026-12-06T21:00:05Z",
    },
    {
      id: "prop-2",
      kind: "orphan_cleanup",
      status: "pending",
      fingerprint: "fp-2",
      title: "Terminate orphaned workflow",
      reason: "Ticket missing from Postgres",
      workflow_id: "ticket-ghost-1",
      created_at: "2026-12-06T21:00:05Z",
    },
  ],
};

describe("FactoryManagerBar", () => {
  it("changes check interval, triggers check, approves/dismisses proposals, and supports bulk approve", async () => {
    const user = userEvent.setup();
    const onUpdateConfig = vi.fn().mockResolvedValue(undefined);
    const onTriggerRun = vi.fn().mockResolvedValue(undefined);
    const onApproveProposal = vi.fn().mockResolvedValue(undefined);
    const onDismissProposal = vi.fn().mockResolvedValue(undefined);
    const onBulkApprove = vi.fn().mockResolvedValue(undefined);
    const onOpenTerminal = vi.fn();
    const onOpenSettings = vi.fn();

    render(
      <FactoryManagerBar
        state={sampleState}
        onUpdateConfig={onUpdateConfig}
        onTriggerRun={onTriggerRun}
        onApproveProposal={onApproveProposal}
        onDismissProposal={onDismissProposal}
        onBulkApprove={onBulkApprove}
        onOpenTerminal={onOpenTerminal}
        onOpenSettings={onOpenSettings}
        terminalOpen={false}
      />,
    );

    expect(screen.getByText("Factory Manager")).toBeInTheDocument();
    expect(screen.getByText("2 proposals pending")).toBeInTheDocument();
    expect(screen.getByText("Claude-Supervisor")).toBeInTheDocument();

    // Change interval inline
    await user.selectOptions(screen.getByLabelText("Factory Manager check interval"), "300");
    expect(onUpdateConfig).toHaveBeenCalledWith({ enabled: true, interval_seconds: 300 });

    // Run check now
    await user.click(screen.getByRole("button", { name: /run check now/i }));
    expect(onTriggerRun).toHaveBeenCalledTimes(1);

    // Open terminal
    await user.click(screen.getByRole("button", { name: /^terminal$/i }));
    expect(onOpenTerminal).toHaveBeenCalledTimes(1);

    // Expand proposals
    await user.click(screen.getByRole("button", { name: /2 proposals pending/i }));
    expect(screen.getByText("Archive duplicate ticket")).toBeInTheDocument();
    expect(screen.getByText(/Branch to delete: sofa\/t1-duplicate/)).toBeInTheDocument();

    // Dismiss second proposal
    const dismissButtons = screen.getAllByRole("button", { name: /dismiss/i });
    await user.click(dismissButtons[1]);
    expect(onDismissProposal).toHaveBeenCalledWith("prop-2");

    // Select all & bulk approve with confirmation
    await user.click(screen.getByRole("button", { name: /select all/i }));
    await user.click(screen.getByRole("button", { name: /approve selected \(2\)/i }));
    expect(screen.getByText(/confirm bulk action/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /confirm approve/i }));
    expect(onBulkApprove).toHaveBeenCalledWith(["prop-1", "prop-2"]);
  });

  it("connects TerminalDrawer in Factory Manager mode via connectManager and shows audit report tab", async () => {
    const user = userEvent.setup();
    const sendInput = vi.fn();
    const handlers: { onData?: (chunk: string) => void } = {};
    const transport: TerminalTransport = {
      connect: vi.fn(),
      connectManager: vi.fn((onData) => {
        handlers.onData = onData;
        return { sendInput, resize: vi.fn(), close: vi.fn() };
      }),
    };
    const onTriggerManagerRun = vi.fn().mockResolvedValue(undefined);

    render(
      <TerminalDrawer
        managerState={sampleState}
        transport={transport}
        onTriggerManagerRun={onTriggerManagerRun}
        onClose={vi.fn()}
      />,
    );

    expect(transport.connectManager).toHaveBeenCalledTimes(1);
    act(() => {
      handlers.onData?.("Checking board consistency...\n");
    });

    await waitFor(() => {
      expect(screen.getByText(/Checking board consistency/)).toBeInTheDocument();
    });

    // Send interactive input
    const input = screen.getByLabelText("Terminal input");
    await user.type(input, "inspect branch sofa/t1{enter}");
    expect(sendInput).toHaveBeenCalledWith("inspect branch sofa/t1\n");

    // View audit-report.md tab
    await user.click(screen.getByRole("button", { name: "audit-report.md" }));
    expect(screen.getByText(/Duplicate ticket and orphan branch/)).toBeInTheDocument();
  });
});
