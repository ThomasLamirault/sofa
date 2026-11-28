// pi-sofa-bridge: lightweight pi extension reporting agent lifecycle state & token usage to SoFa.
const bridgeURL = process.env.SOFA_BRIDGE_URL;
const bridgeToken = process.env.SOFA_BRIDGE_TOKEN;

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
}) {
  let totalIn = 0;
  let totalOut = 0;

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
