# SoFa — Software Factory

**SoFa** is a Kanban-driven AI software factory built in **Go** and **React**, orchestrated by **Temporal**, secured by **OpenBao**, and paired with an interactive **`xterm.js` PTY terminal** running coding agents (`pi` CLI) under explicit human stage control.

## Features

- **Trello-style Kanban Board** across 6 fixed Stages: `Draft` → `Design` → `Implement` → `Test` → `Deploy` → `Done`
  - **100% manual transitions**: drag cards forward, backward (`Test` → `Implement`), or reopen from `Done` at any time.
  - **Permanent read-only Archive**: archive any Ticket from any Stage (cancelling active runs and cleaning up its local Git Workspace while preserving all Artifacts & reports in the Archive panel).
  - **Priority queue**: non-preemptive per-column scheduling (`High > Medium > Low`, then FIFO) with configurable concurrency.
- **Reusable Agent Profiles & Skills**:
  - Configure named AI profiles (Anthropic, OpenAI, local **Ollama** with `/api/tags` discovery, thinking level, token budget, additional system prompt).
  - Register local **Skill Libraries** (e.g. `~/.gemini/config/skills`) and selectively enable discovered `SKILL.md` skills per profile.
  - Assign any Agent Profile by name to any Column.
- **Interactive PTY Terminal (`xterm.js`)**:
  - Live bidirectional WebSocket PTY streaming with resize support and history replay.
  - Lightweight `pi-sofa-bridge` extension reporting real-time `running`, `waiting_input`, `ready`, `failed`, and token usage.
- **Temporal Orchestration**:
  - Long-running `TicketWorkflow` per Ticket driven by Signals (`StageMoved`, `RerunStage`, `ArchiveTicket`).
  - Continuous heartbeats (no timeout while waiting on human Q&A), automatic retries on technical crashes resuming the same `pi` session ID, and clean mid-run cancellation.
- **OpenBao Vault & Safe Secret Injection**:
  - Persistent OpenBao KV v2 secret store managed from the SoFa Settings UI (Shamir 1-key init/unseal + `sofa unseal` CLI helper compatible with macOS Keychain).
  - Scoped environment injection, ephemeral `chmod 0600` SSH key files cleaned after every run, and streaming `[REDACTED]` log filtering.
- **GitOps, Test Metrics & Final Reports**:
  - Isolated per-Ticket Git Workspace on `sofa/<id>-<slug>` with Artifacts stored outside the target repository.
  - Automatic branch push and GitHub **Draft PR** creation (never auto-merges `main`).
  - Code & functional coverage badges (`test-metrics.json`) and consolidated Markdown final reports (`Done`, optional AI profile or deterministic Go fallback).

## Quick Start

### 1. Start Stateful Infrastructure (PostgreSQL, Temporal, OpenBao)

```bash
make infra-up
make infra-status
```

- PostgreSQL: `127.0.0.1:5432` (`sofa` + `sofa_test`)
- Temporal Server: `127.0.0.1:7233` · Temporal Web UI: `http://127.0.0.1:8233`
- OpenBao Vault: `http://127.0.0.1:8200`

### 2. Build & Run SoFa

```bash
make build
./bin/sofa serve
```

Open `http://127.0.0.1:8080`.

To unseal OpenBao from the CLI (reads `sofa-openbao-unseal-key` / `sofa-openbao-token` from macOS Keychain if present, otherwise prompts):

```bash
./bin/sofa unseal
```

### 3. Run All Tests

```bash
make test
```

## Documentation

- [ARCHITECTURE.md](./ARCHITECTURE.md) — System design, data model, and component boundaries
- [GLOSSARY.md](./GLOSSARY.md) — Ubiquitous domain language
- [PLAN.md](./PLAN.md) — Incremental delivery milestones
- [docs/adr/](./docs/adr/) — Foundational Architecture Decision Records
