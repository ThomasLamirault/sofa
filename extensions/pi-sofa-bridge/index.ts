// pi-sofa-bridge: lightweight pi extension reporting agent lifecycle state & token usage to SoFa,
// and exposing the report_bug_ticket tool during the Test stage.
const bridgeURL = process.env.SOFA_BRIDGE_URL;
const bugTicketURL = process.env.SOFA_BUG_TICKET_URL;
const managerProposalsURL = process.env.SOFA_MANAGER_PROPOSALS_URL;
const bridgeToken = process.env.SOFA_BRIDGE_TOKEN;
const stage = process.env.SOFA_STAGE;

async function report(payload: {
  status: "working" | "waiting_input" | "ready" | "failed";
  tokens_in?: number;
  tokens_out?: number;
  error?: string;
}) {
  if (!bridgeURL || !bridgeToken) return;
  try {
    await fetch(bridgeURL, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${bridgeToken}`,
      },
      body: JSON.stringify(payload),
    });
  } catch {
    // Non-fatal: bridge notifications must never crash the agent session.
  }
}

export default function sofaBridgeExtension(pi: {
  on: (event: string, handler: (ev: any) => void | Promise<void>) => void;
  registerTool?: (tool: any) => void;
}) {
  let totalIn = 0;
  let totalOut = 0;

  if (stage === "test" && bugTicketURL && bridgeToken && typeof pi.registerTool === "function") {
    pi.registerTool({
      name: "report_bug_ticket",
      label: "Report Bug Ticket",
      description:
        "Create a bug Ticket directly in the SoFa Implement column with a detailed bug description so an Implement agent can fix it. Call once per distinct bug found during testing.",
      parameters: {
        type: "object",
        properties: {
          title: {
            type: "string",
            description: "Concise bug title",
          },
          description: {
            type: "string",
            description:
              "Detailed bug description with reproduction steps, expected vs actual behavior, and relevant files/tests",
          },
          priority: {
            type: "string",
            enum: ["high", "medium", "low"],
            description: "Ticket priority (defaults to high)",
          },
          tags: {
            type: "array",
            items: { type: "string" },
            description: "Optional tags (the 'bug' tag is added automatically)",
          },
        },
        required: ["title", "description"],
      },
      async execute(_toolCallId: string, params: {
        title: string;
        description: string;
        priority?: "high" | "medium" | "low";
        tags?: string[];
      }) {
        const res = await fetch(bugTicketURL, {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            Authorization: `Bearer ${bridgeToken}`,
          },
          body: JSON.stringify({
            title: params.title,
            description: params.description,
            priority: params.priority ?? "high",
            tags: params.tags ?? [],
          }),
        });
        const text = await res.text();
        if (!res.ok) {
          throw new Error(`Failed to create bug ticket (HTTP ${res.status}): ${text}`);
        }
        let created: any = {};
        try {
          created = JSON.parse(text);
        } catch {
          created = { raw: text };
        }
        return {
          content: [
            {
              type: "text",
              text: `Created bug Ticket ${created.id ?? ""} ("${created.title ?? params.title}") in stage "${created.stage ?? "implement"}".`,
            },
          ],
          details: created,
        };
      },
    });
  }

  if (stage === "manager" && managerProposalsURL && bridgeToken && typeof pi.registerTool === "function") {
    pi.registerTool({
      name: "propose_manager_action",
      label: "Propose Factory Manager Action",
      description:
        "Submit a non-destructive Factory Manager proposal (archive_ticket, needs_review, or orphan_cleanup). SoFa automatically synchronizes 'Needs review' and 'manager cancellation' tags on target Tickets and waits for explicit human approval before executing any cleanup.",
      parameters: {
        type: "object",
        properties: {
          kind: {
            type: "string",
            enum: ["archive_ticket", "needs_review", "orphan_cleanup"],
            description: "Proposal type",
          },
          title: {
            type: "string",
            description: "Concise proposal title",
          },
          reason: {
            type: "string",
            description: "Clear evidence-backed reason referencing exact Ticket IDs, branches, or commits",
          },
          fingerprint: {
            type: "string",
            description: "Optional stable deduplication key (e.g. duplicate|<ticket-id>|<other-id>)",
          },
          ticket_id: {
            type: "string",
            description: "Target Ticket UUID (required for archive_ticket and needs_review)",
          },
          repository: {
            type: "string",
            description: "Repository local path or URL (for orphan_cleanup)",
          },
          branch_name: {
            type: "string",
            description: "Git branch name (for orphan_cleanup or archive_ticket)",
          },
          worktree_path: {
            type: "string",
            description: "Orphaned Git worktree path (for orphan_cleanup)",
          },
          workflow_id: {
            type: "string",
            description: "Orphaned Temporal workflow ID (for orphan_cleanup)",
          },
        },
        required: ["kind", "title", "reason"],
      },
      async execute(_toolCallId: string, params: Record<string, any>) {
        const res = await fetch(managerProposalsURL, {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            Authorization: `Bearer ${bridgeToken}`,
          },
          body: JSON.stringify(params),
        });
        const text = await res.text();
        if (!res.ok) {
          throw new Error(`Failed to submit manager proposal (HTTP ${res.status}): ${text}`);
        }
        let result: any = {};
        try {
          result = JSON.parse(text);
        } catch {
          result = { raw: text };
        }
        if (result.suppressed) {
          return {
            content: [
              {
                type: "text",
                text: `Proposal suppressed (previously dismissed by human): "${params.title}".`,
              },
            ],
            details: result,
          };
        }
        return {
          content: [
            {
              type: "text",
              text: `Submitted ${params.kind} proposal ${result.proposal?.id ?? ""}: "${params.title}".`,
            },
          ],
          details: result,
        };
      },
    });
  }

  pi.on("agent_start", async () => {
    await report({ status: "working" });
  });

  pi.on("tool_call", async (ev: any) => {
    if (ev?.toolName === "ask_question" || ev?.name === "ask_question") {
      await report({ status: "waiting_input", tokens_in: totalIn, tokens_out: totalOut });
    }
  });

  const addUsage = (usage: any): boolean => {
    if (!usage) return false;
    const inTok =
      Number(usage.input ?? usage.inputTokens ?? 0) +
      Number(usage.cacheRead ?? 0) +
      Number(usage.cacheWrite ?? 0);
    const outTok = Number(usage.output ?? usage.outputTokens ?? 0);
    if (inTok > 0 || outTok > 0) {
      totalIn += inTok;
      totalOut += outTok;
      return true;
    }
    return false;
  };

  pi.on("turn_end", async (ev: any) => {
    const usage = ev?.message?.usage ?? ev?.usage;
    if (addUsage(usage)) {
      await report({ status: "working", tokens_in: totalIn, tokens_out: totalOut });
    }
  });

  pi.on("agent_end", async (ev: any) => {
    if (totalIn === 0 && totalOut === 0 && Array.isArray(ev?.messages)) {
      for (const msg of ev.messages) {
        addUsage(msg?.usage);
      }
    }
    if (ev?.error) {
      await report({
        status: "failed",
        tokens_in: totalIn,
        tokens_out: totalOut,
        error: String(ev.error),
      });
      return;
    }
    await report({
      status: "ready",
      tokens_in: totalIn,
      tokens_out: totalOut,
    });
  });
}
