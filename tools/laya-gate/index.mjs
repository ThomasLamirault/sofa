import readline from "node:readline";

let layaInstance = null;
let layaLoading = null;

async function getLaya() {
  if (layaInstance) return layaInstance;
  if (layaLoading) return layaLoading;
  layaLoading = (async () => {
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
    console.error("loading @receptron/laya ONNX model...");
    layaInstance = await Laya.load({
      modelDir: process.env.LAYA_MODEL_DIR || undefined,
      cacheDir: process.env.LAYA_CACHE || undefined,
      subfolder: process.env.LAYA_SUBFOLDER || undefined,
    });
    console.error("model ready");
    return layaInstance;
  })();
  try {
    return await layaLoading;
  } catch (err) {
    layaLoading = null;
    throw err;
  }
}

function truncateText(s, maxChars) {
  if (!s || typeof s !== "string") return "";
  const trimmed = s.trim();
  return trimmed.length <= maxChars ? trimmed : trimmed.slice(0, maxChars) + "...";
}

const PRIMARY_ARTIFACT_BY_STAGE = {
  design: "design.md",
  implement: "implementation.md",
  test: "test-report.md",
  deploy: "deploy-report.md",
};

function formatTestSummary(metrics) {
  if (!metrics || typeof metrics !== "object") return undefined;
  const passed = Number(metrics.tests_passed ?? 0);
  const failed = Number(metrics.tests_failed ?? 0);
  const funcPassed = Number(metrics.functional_passed ?? 0);
  const funcTotal = Number(metrics.functional_total ?? 0);
  const funcPart = funcTotal > 0 ? `; ${funcPassed}/${funcTotal} functional checks passed` : "";
  if (failed > 0 || (funcTotal > 0 && funcPassed < funcTotal)) {
    return `TESTS FAILED (${failed} failed, ${passed} passed${funcPart})`;
  }
  return `ALL TESTS PASSED (${passed} passed, 0 failed${funcPart})`;
}

// Keep state concise and put the current stage's primary deliverable first so high-signal
// fields always fit inside Laya's 512-token window without prior-stage artifacts pushing them out.
function compactState(state, fromStage) {
  const out = {
    stage: fromStage,
    ticket: truncateText(String(state?.ticket?.title ?? ""), 160),
  };
  const errMsg = truncateText(String(state?.stage_run?.error_message ?? ""), 200);
  if (errMsg) {
    out.error = errMsg;
  }
  const testSummary = formatTestSummary(state?.test_metrics);
  if (testSummary) {
    out.test_result = testSummary;
  }

  const artifacts = state?.artifacts && typeof state.artifacts === "object" ? state.artifacts : {};
  const primaryKind = PRIMARY_ARTIFACT_BY_STAGE[fromStage];
  if (primaryKind) {
    const primaryText = truncateText(String(artifacts[primaryKind] ?? ""), 1100);
    out.output = primaryText || `ERROR: Expected deliverable ${primaryKind} was NOT produced by the agent.`;
  } else {
    const firstKey = Object.keys(artifacts)[0];
    out.output = firstKey ? truncateText(String(artifacts[firstKey] ?? ""), 1100) : "";
  }
  return out;
}

function checkObjectiveTestFailure(fromStage, state, fallbackStage) {
  if (fromStage !== "test") return null;
  const metrics = state?.test_metrics;
  if (!metrics || typeof metrics !== "object") return null;
  const failed = Number(metrics.tests_failed ?? 0);
  const passed = Number(metrics.tests_passed ?? 0);
  const funcPassed = Number(metrics.functional_passed ?? 0);
  const funcTotal = Number(metrics.functional_total ?? 0);
  if (failed > 0) {
    return {
      verdict: "reject",
      confidence: 1.0,
      reason: `Objective test failure (${failed} failed, ${passed} passed) — rejected to ${fallbackStage}`,
    };
  }
  if (funcTotal > 0 && funcPassed < funcTotal) {
    return {
      verdict: "reject",
      confidence: 1.0,
      reason: `Objective functional check failure (${funcPassed}/${funcTotal} passed) — rejected to ${fallbackStage}`,
    };
  }
  return null;
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
let pending = Promise.resolve();

async function handleLine(line) {
  if (!line.trim()) return;
  try {
    const req = JSON.parse(line);
    if (req.type === "preload") {
      await getLaya();
      process.stdout.write(JSON.stringify({ ready: true }) + "\n");
      return;
    }
    const fromStage = String(req.from_stage ?? "unknown");
    const nextStage = String(req.next_stage ?? "next");
    const fallbackStage = String(req.fallback_stage ?? "draft");

    const objectiveFailure = checkObjectiveTestFailure(fromStage, req.state ?? {}, fallbackStage);
    if (objectiveFailure) {
      process.stdout.write(JSON.stringify(objectiveFailure) + "\n");
      return;
    }

    const laya = await getLaya();
    // Keep criteria concise so question header stays well below Laya's 192-token head_max_len.
    const criteria = truncateText(String(req.criteria ?? "Stage outputs are complete and valid."), 220);

    // Use a binary advance/reject choice (avoiding a 3rd "escalate" softmax option that caps
    // confidence around ~67%) cross-checked with a calibrated binary noul P(ready) signal.
    // Escalation happens naturally on disagreement or when confidence < gate threshold.
    const result = await laya.systemOne(compactState(req.state ?? {}, fromStage), {
      route: {
        type: "choice",
        instructions: `Decide whether this ${fromStage} stage output should advance to ${nextStage} or be rejected back to ${fallbackStage}. Criteria: ${criteria}`,
        criteria: {
          advance: `Ready to advance to ${nextStage}: deliverable present, checks pass, no unresolved failures`,
          reject: `Must reject to ${fallbackStage}: missing deliverable, failed tests/build, or unresolved blocking errors`,
        },
      },
      ready_to_advance: {
        type: "noul",
        instructions: `Is the ${fromStage} stage complete and passing so it can advance to ${nextStage}?`,
      },
    });

    const routeAns = result?.answers?.route;
    const readyAns = result?.answers?.ready_to_advance;
    const choice = routeAns?.choice === "advance" || routeAns?.choice === "reject" ? routeAns.choice : "escalate";
    const probs = routeAns?.probabilities ?? {};
    const advProb = Number(probs.advance ?? 0);
    const rejProb = Number(probs.reject ?? 0);
    const readyProb = Number(readyAns?.noul ?? NaN);

    let verdict = "escalate";
    let confidence = Number(routeAns?.answer_confidence ?? 0);

    if (choice === "advance" && (Number.isNaN(readyProb) || readyProb >= 0.5)) {
      verdict = "advance";
      if (!Number.isNaN(readyProb)) {
        confidence = advProb >= 0.6 && readyProb >= 0.6 ? Math.max(advProb, readyProb) : (advProb + readyProb) / 2;
      }
    } else if (choice === "reject" && (Number.isNaN(readyProb) || readyProb < 0.5)) {
      verdict = "reject";
      if (!Number.isNaN(readyProb)) {
        const notReady = 1 - readyProb;
        confidence = rejProb >= 0.6 && notReady >= 0.6 ? Math.max(rejProb, notReady) : (rejProb + notReady) / 2;
      }
    } else {
      verdict = "escalate";
      confidence = !Number.isNaN(readyProb)
        ? Math.min(confidence, Math.abs(readyProb - 0.5) * 2)
        : confidence;
    }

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
}

rl.on("line", (line) => {
  pending = pending.then(() => handleLine(line));
});

rl.on("close", async () => {
  await pending;
  if (layaInstance && typeof layaInstance.close === "function") {
    try {
      await layaInstance.close();
    } catch {
      // ignore close errors
    }
  }
  process.exit(0);
});
