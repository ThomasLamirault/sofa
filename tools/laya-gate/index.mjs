import readline from "node:readline";

let layaInstance = null;

async function getLaya() {
  if (layaInstance) return layaInstance;
  let mod;
  try {
    mod = await import("@receptron/laya");
  } catch (err) {
    throw new Error(
      `Failed to load @receptron/laya (run 'npm --prefix tools/laya-gate install'): ${err?.message ?? err}`,
    );
  }
  const Laya = mod.Laya ?? mod.default?.Laya ?? mod.default;
  if (!Laya || typeof Laya.load !== "function") {
    throw new Error("@receptron/laya module does not export Laya.load()");
  }
  console.error("loading @receptron/laya ONNX model (first run downloads ~1.6 GB)...");
  layaInstance = await Laya.load({
    modelDir: process.env.LAYA_MODEL_DIR || undefined,
    cacheDir: process.env.LAYA_CACHE || undefined,
    subfolder: process.env.LAYA_SUBFOLDER || undefined,
  });
  console.error("model ready");
  return layaInstance;
}

function truncateText(s, maxChars) {
  if (!s || typeof s !== "string") return "";
  const trimmed = s.trim();
  return trimmed.length <= maxChars ? trimmed : trimmed.slice(0, maxChars) + "...";
}

// Keep state concise so high-signal fields fit cleanly inside Laya's 512-token window.
function compactState(state) {
  const artifacts = {};
  if (state?.artifacts && typeof state.artifacts === "object") {
    for (const [k, v] of Object.entries(state.artifacts)) {
      artifacts[k] = truncateText(String(v ?? ""), 700);
    }
  }
  const out = {
    ticket: state?.ticket?.title ?? "",
    stage: state?.transition?.from_stage ?? "",
    next_stage: state?.transition?.next_stage ?? "",
    fallback_stage: state?.transition?.fallback_stage ?? "",
    stage_run_status: state?.stage_run?.status ?? "",
    error: truncateText(state?.stage_run?.error_message ?? "", 200),
    test_metrics: state?.test_metrics ?? undefined,
    artifacts,
  };
  return out;
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

rl.on("line", async (line) => {
  if (!line.trim()) return;
  try {
    const req = JSON.parse(line);
    const laya = await getLaya();
    const fromStage = String(req.from_stage ?? "unknown");
    const nextStage = String(req.next_stage ?? "next");
    const fallbackStage = String(req.fallback_stage ?? "draft");
    // Keep criteria concise so question header stays well below Laya's 192-token head_max_len.
    const criteria = truncateText(String(req.criteria ?? "Stage outputs are complete and valid."), 260);

    const result = await laya.systemOne(compactState(req.state ?? {}), {
      route: {
        type: "choice",
        instructions: `Route ticket after "${fromStage}" stage. Criteria: ${criteria}`,
        criteria: {
          advance: `Criteria met; move to ${nextStage}`,
          reject: `Criteria failed or blocking issues; bounce to ${fallbackStage}`,
          escalate: "Uncertain or incomplete evidence; needs human review",
        },
      },
      ready_to_advance: {
        type: "noul",
        instructions: `Does the "${fromStage}" stage satisfy the criteria to advance to "${nextStage}"?`,
      },
    });

    const routeAns = result?.answers?.route;
    const readyAns = result?.answers?.ready_to_advance;
    const choice = routeAns?.choice ?? "escalate";
    const verdict =
      choice === "advance" || choice === "reject" || choice === "escalate" ? choice : "escalate";
    const confidence = Number(routeAns?.answer_confidence ?? 0);
    const readyProb = Number(readyAns?.noul ?? NaN);
    const probs = routeAns?.probabilities ?? {};

    let reason = `Laya chose "${verdict}" (${fromStage} -> ${nextStage}, fallback: ${fallbackStage})`;
    if (probs && Object.keys(probs).length > 0) {
      const summary = Object.entries(probs)
        .map(([k, v]) => `${k}=${Math.round(Number(v) * 100)}%`)
        .join(", ");
      reason += ` [${summary}]`;
    }
    if (!Number.isNaN(readyProb)) {
      reason += `; P(ready)=${Math.round(readyProb * 100)}%`;
    }

    process.stdout.write(
      JSON.stringify({
        verdict,
        confidence: Number.isFinite(confidence) ? confidence : 0,
        reason,
      }) + "\n",
    );
  } catch (err) {
    process.stdout.write(JSON.stringify({ error: err?.message ?? String(err) }) + "\n");
  }
});

rl.on("close", async () => {
  if (layaInstance && typeof layaInstance.close === "function") {
    try {
      await layaInstance.close();
    } catch {
      // ignore close errors
    }
  }
  process.exit(0);
});
