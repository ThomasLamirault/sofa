# 0005 — Per-Project Transition Gates with Pluggable Decision Engines (Human, Laya ONNX, Agent Profile)

Status: accepted

SoFa initially enforced 100% manual transitions across all pipeline Stages. To support semi- or fully-automated pipelines per Project without sacrificing human control, we introduce configurable **Transition Gates** on each post-execution boundary (`Design → Implement`, `Implement → Test`, `Test → Deploy`, `Deploy → Done`) while keeping `Draft → Design` manual and preserving manual human overrides at any time.

Each Transition Gate selects one of three pluggable modes: **Human** (default, manual move), **Laya** (local `@receptron/laya` ONNX System 1 decision engine returning calibrated probabilities via a lazy-started persistent Node.js stdio worker with idle shutdown), or **Agent Profile** (direct read-only structured JSON LLM call using the profile's provider, model, and OpenBao secret). Every automated gate is executed as a dedicated Temporal `EvaluateTransitionGate` activity inside `TicketWorkflow` after a `ready` Stage Run, enforcing a confidence threshold (default `0.75`), a consecutive auto-bounce cap (`3`), and automatic escalation to human review on low confidence, failure, or `failed` Stage Runs, with every **Gate Decision** persisted in PostgreSQL and handed off on rejection.

## Considered Options

- **Keep 100% manual transitions**: safe, but requires constant human babysitting for routine Design/Implement/Test handoffs.
- **Embed `laya` as a provider inside `AgentProfile`**: rejected because Laya is a non-generative System 1 classifier without Skills, PTY, or Token Budgets; separating Transition Gates keeps `AgentProfile` focused on coding agents while still allowing any `AgentProfile` to act as a gate evaluator.
- **One-shot Node.js subprocess per Laya evaluation**: rejected because reloading the ~1.7 GB ONNX model on every transition adds multi-second latency; a lazy persistent worker with idle shutdown gives zero startup overhead and ~120 ms decisions while active.

## Consequences

- `TicketWorkflow` can now chain across Stages durably inside Temporal when automated gates return `advance` or `reject`, while remaining immediately cancellable if the human moves or archives the Ticket.
- Projects using the `Laya` mode require Node.js on the host and a one-time ~1.7 GB ONNX weight download into `~/.cache/receptron-laya` on first evaluation.
