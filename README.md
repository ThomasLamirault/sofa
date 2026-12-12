# SoFa — Software Factory

![Status: Alpha](https://img.shields.io/badge/status-alpha-amber)

![SoFa — AI Software Factory](./docs/assets/sofa-hero.jpg)

> [!WARNING]
> **Alpha Software**: SoFa is currently in **Alpha** and under active development. Features, configuration formats, APIs, and database schemas may change rapidly. Review generated code, Draft PRs, and deployment commands carefully before running against production infrastructure.

**SoFa (Software Factory)** is a self-hosted, Kanban-driven AI software factory built in **Go** and **React**, orchestrated by **Temporal**, secured by **OpenBao**, and paired with an interactive **`xterm.js` PTY terminal** running coding agents (`pi` CLI) under explicit human stage control.

> Move a Ticket from **Draft** → **Design** → **Implement** → **Test** → **Deploy** → **Done** on a Trello-style board, assign a dedicated AI profile and Skills to each column, answer the agent live in the embedded terminal, review Draft PRs and coverage badges, and export a consolidated final report.

## Live Preview

![SoFa Live Board & Factory Manager Animation](./docs/assets/sofa-live-demo.svg)

*Tickets flowing across `Draft → Design (grilling) → Implement → Test (Laya Gate) → Deploy → Done`, while the Board-wide **Factory Manager** audits PostgreSQL, Git branches, and Temporal workflows, flags duplicate Tickets (`Needs review` + `manager cancellation`), and applies approved cleanups atomically.*

---

## Architecture Overview

SoFa runs its Go server natively on your host (giving direct access to local Skill Libraries, `pi`, Ollama, Git, and SSH) while running stateful infrastructure (**PostgreSQL**, **Temporal + Web UI**, and **OpenBao**) in Docker Compose.

```mermaid
flowchart LR
    UI["React + Tailwind + xterm.js SPA (go:embed)"] <-->|REST / SSE / WS PTY| Go["Go Backend (sofa)"]
    Go <--> PG[("PostgreSQL 16")]
    Go <--> Temporal["Temporal Server + UI"]
    Go <--> Vault[("OpenBao KV v2")]
    Go <--> Pi["pi CLI (PTY + pi-sofa-bridge)"]
    Pi --> LLMs["Anthropic / OpenAI / Local Ollama"]
    Pi --> Git["Isolated Git Workspaces + Draft PR"]
    Pi --> Targets["Deploy Targets (SSH VM / Lightsail / Docker)"]
```

---

## Key Features

- **Kanban Board with Explicit Stage Control & Transition Gates**
  - Six fixed pipeline Stages (`Draft`, `Design`, `Implement`, `Test`, `Deploy`, `Done`) with per-column status breakdown badges (`running`, `queued`, `waiting_input`, `ready`, `failed`, etc.), smooth auto-scroll to the terminal drawer, and a floating scroll-to-top button.
  - Drag Tickets forward, backward (`Test` → `Implement` hands off `test-report.md`), or reopen from `Done` at any time — plus optional per-Project **Transition Gates** (`human`, `laya` ONNX gate, or `agent_profile` LLM gate) with calibrated confidence thresholds and anti-loop bounce caps.
  - Non-preemptive per-column priority queue (`High > Medium > Low`, then FIFO) with configurable concurrency and execution timeout.
  - Permanent read-only **Archive** accessible from any Stage: cancels active runs, cleans up the local Git Workspace, and preserves all Artifacts, Stage Runs, and final reports.
- **Board-Wide Factory Manager (Hybrid Consistency Supervisor)**
  - Collapsible horizontal bar spanning all six Stages with a configurable check interval, automatic audits whenever a Ticket enters `Done`, and a shared interactive PTY terminal.
  - Deterministic Go collector (PostgreSQL tickets with descriptions & inherited repos + Git branches/worktrees + 30 most recent `main`/`master` commits & merge parents + Temporal workflows, with 0-token hash skip when unchanged) automatically detects orphaned resources and already-merged branches across **all** stages.
  - Paired with an assigned Agent Profile that performs read-only verification against `main`/`master` in each repository's `local_path` to identify obsolete or duplicate Tickets with concrete commit/file evidence.
  - Strictly non-destructive proposals (`archive_ticket` with synchronized `Needs review` + `manager cancellation` tags, `needs_review`, and `orphan_cleanup`) executed atomically on human approval (single or bulk), cleaning up the ticket, worktree, local branch, and Temporal workflow together.
- **Projects with Repositories, Inline Deployment Config & Vault-Backed Variables**
  - Dedicated **Projects** tab right next to **New Ticket** to configure reusable projects combining a local or remote Git **Repository**, project context description, inline **Deployment Configuration** (`ssh`, `lightsail`, `docker-host`, `custom`, server-enforced human confirmation gate, and scoped Vault secrets), per-stage **Transition Gates**, and **Project Variables** stored securely in OpenBao Vault.
  - Linking a Ticket to a Project automatically inherits its Repository and Deployment Configuration (with no legacy global Deploy Targets tab or per-ticket override) and injects its Vault variables into AI agents as environment variables (automatically redacted from prompts, API responses, artifacts, and logs).
- **Reusable Agent Profiles & Local Skill Libraries**
  - Configure named **Agent Profiles** (Anthropic, OpenAI, local **Ollama** with `/api/tags` model discovery, thinking level, optional `Token Budget`, additional system prompt).
  - Register local **Skill Libraries** (e.g., `~/.gemini/config/skills`) — SoFa scans `SKILL.md` frontmatter and lets you enable individual Skills per profile, actively embedding selected `SKILL.md` workflows into agent prompts so enabled skills are reliably invoked when Tickets enter a column.
  - Assign any Agent Profile by name to any Column, with an editable per-column stage prompt.
- **Interactive PTY Terminal (`xterm.js`)**
  - Resizable bottom drawer attached to the selected Ticket (or Factory Manager) with live WebSocket PTY streaming, resize support, history replay, deploy confirmation banner, and quick Artifact / Audit Report tabs.
  - Lightweight `extensions/pi-sofa-bridge` extension reporting real-time status (`running`, `waiting_input`, `ready`, `failed`), token usage, bug tickets, and manager proposals back to SoFa.
  - Persists redacted PTY session logs (`terminal.log`, `chmod 0600`) on disk.
- **Temporal Orchestration**
  - One long-running `TicketWorkflow` per Ticket driven by Signals (`StageMoved`, `RerunStage`, `ArchiveTicket`), plus a singleton `FactoryManagerWorkflow` for board-wide audits.
  - Continuous heartbeats and **pausable execution timeout** (countdown pauses while waiting on human input in `waiting_input`).
  - Automatic retries on transient technical failures resuming the same `pi` session ID, plus clean cancellation when a Ticket is moved or archived mid-run.
- **OpenBao Vault & Defense-in-Depth Secret Safety**
  - Persistent OpenBao KV v2 secret store managed directly from the **Settings → Vault** tab (Shamir 1-key init/unseal + `sofa unseal` CLI helper).
  - Least-privilege secret injection (only secrets checked on the Agent Profile or Project deployment configuration are exported to the agent's environment; non-Deploy stages never receive deployment secrets or SSH keys).
  - Full-Vault redaction across deploy prompts, system/initial prompts, API responses, saved artifacts, and streaming PTY logs (`terminal.log`) — covering **all** current Vault values (even those not listed in `allowed_secrets`) in both raw and JSON-escaped forms (`&`, `<`, `>`, `"`, `\`), plus `400` API rejection if a deployment configuration embeds an existing Vault secret.
  - Ephemeral `chmod 0600` SSH key files cleaned after every run.
- **GitOps, Test Metrics & Final Reports**
  - Isolated per-Ticket Git Workspace on branch `sofa/<id>-<slug>` with Artifacts stored outside the target repository (`~/.sofa/tickets/<id>/runs/<run-id>/artifacts/`).
  - Automatic branch commit, authenticated push, and GitHub **Draft PR** creation on `Implement` (never auto-merges `main`).
  - Code & functional coverage badges (`test-metrics.json`) on Tickets and consolidated Markdown final reports in `Done` (optional AI profile or deterministic Go fallback).

---

## Stage Pipeline Contract

| Stage | Trigger | Inputs / Handoff | Outputs |
| :--- | :--- | :--- | :--- |
| **Draft** | None (manual editing) | Title, description, priority, tags, linked Project (or direct Repository) | Ticket ready to enter the pipeline |
| **Design** | Assigned Agent Profile | Ticket + Repository + mandatory active Skills | `design.md` (domain design, spec, verifiable requirements) |
| **Implement** | Assigned Agent Profile | Ticket + `design.md` (+ `test-report.md` on rework) | Branch commits, `implementation.md`, push + GitHub **Draft PR** |
| **Test** | Assigned Agent Profile | Ticket + `design.md` + `implementation.md` | `test-report.md`, `test-metrics.json` (code & functional coverage badges), automatic bug tickets |
| **Deploy** | Assigned Agent Profile | Ticket + Project's inline `deployment_config` + scoped Vault secrets | Server-enforced human confirmation gate (optional), build & deploy, `deploy-report.md` |
| **Done** | Optional Agent Profile or Go fallback | All latest Artifacts + Stage Runs + tokens + PR | Consolidated `final-report.md` (viewable & exportable as Markdown) + Factory Manager `Done` consistency check |

---

## Prerequisites

- **Go** `1.24+`
- **Node.js** `20+` & `npm`
- **Docker** & `docker-compose` (e.g., Colima, OrbStack, or Docker Desktop)
- **Git**
- **`pi` CLI** (`pi` in `PATH`, or configure `SOFA_PI_BIN`)
- *(Optional)* **Ollama** running locally on `http://127.0.0.1:11434`

---

## Quick Start

### 1. Start Infrastructure (PostgreSQL, Temporal, OpenBao)

```bash
make infra-up
make infra-status
```

Services started:
- **PostgreSQL 16**: `127.0.0.1:5432` (databases `sofa` and `sofa_test`)
- **Temporal Server**: `127.0.0.1:7233`
- **Temporal Web UI**: `http://127.0.0.1:8233`
- **OpenBao Vault**: `http://127.0.0.1:8200`

### 2. Build & Run SoFa

```bash
make build
./bin/sofa serve
```

Open **`http://127.0.0.1:8080`** in your browser.

### 3. First-Time Configuration in the UI

1. **Initialize & Unseal OpenBao Vault**
   - Click **Unlock Vault** (or **Settings → Vault**), click **Initialize Vault (Shamir 1-Key)**, save the one-time Unseal Key and Root Token in your password manager, and click **Unseal Vault**.
   - Add your Secrets (e.g., `anthropic-api-key`, `github-pat`, `prod-ssh-key`, `aws-lightsail-key`).
2. **Add Skill Libraries & Agent Profiles**
   - In **Settings → Agent Profiles**, add your local Skill Library path (e.g., `/Users/<you>/.gemini/config/skills`).
   - Create named profiles (e.g., `Claude-Architect`, `Ollama-Qwen-Dev`), check the Skills and allowed Vault Secrets for each profile, and click the refresh icon to auto-discover local Ollama models.
3. **Assign Profiles to Columns**
   - In **Settings → Columns**, pick an Agent Profile by name for `Design`, `Implement`, `Test`, `Deploy`, and optionally `Done`, and tune concurrency/timeouts/prompts.
4. **Configure Projects, Deployment & Factory Manager**
   - In the **Projects** tab (next to **New Ticket**), set your optional **Repositories Root** (for remote clones), create your Projects (local path or remote Git URL), configure inline **Deployment Settings** (`ssh`, `lightsail`, `docker-host`, or `custom` with allowed Vault Secrets and confirmation policy), set per-stage **Transition Gates**, and add Vault-backed **Project Variables**.
   - In **Settings → Factory Manager**, enable the Board-wide supervisor, choose its check interval and Agent Profile, and optionally toggle automatic `Done` audits.

### 4. Unsealing After a Docker Restart (`sofa unseal`)

Persistent OpenBao starts sealed after container restarts. You can unseal either from the SoFa UI banner or from the CLI:

```bash
./bin/sofa unseal
```

On macOS, you can optionally store your unseal key and token in macOS Keychain for one-command unsealing:

```bash
security add-generic-password -U -a "$USER" -s sofa-openbao-unseal-key -w "<UNSEAL_KEY>"
security add-generic-password -U -a "$USER" -s sofa-openbao-token -w "<ROOT_TOKEN>"
./bin/sofa unseal
```

---

## Configuration (Environment Variables)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `SOFA_ADDR` | `:8080` | HTTP listen address for the SoFa server |
| `SOFA_DATABASE_URL` | `postgres://sofa:sofa@127.0.0.1:5432/sofa?sslmode=disable` | PostgreSQL connection string |
| `SOFA_TEMPORAL_ADDR` | `127.0.0.1:7233` | Temporal gRPC server address |
| `SOFA_OPENBAO_ADDR` | `http://127.0.0.1:8200` | OpenBao Vault HTTP address |
| `SOFA_OPENBAO_TOKEN` | *(empty)* | Optional OpenBao token to pre-authenticate at startup |
| `SOFA_DATA_DIR` | `~/.sofa` | Base directory for isolated ticket Git Workspaces, sessions, logs, and Artifacts |
| `SOFA_REPOSITORIES_ROOT` | `~/.sofa/repositories` | Default local root directory where remote Git repositories are cloned (also configurable in UI Settings) |
| `SOFA_PI_BIN` | `pi` | Path to the `pi` coding agent executable |
| `SOFA_PI_BRIDGE_PATH` | `extensions/pi-sofa-bridge/index.ts` | Path to the SoFa lifecycle bridge extension for `pi` |

---

## Development & Testing

```bash
# Run all Go integration tests (-race against PostgreSQL, OpenBao, and Temporal TestSuite)
make test-go

# Run all React / Vitest UI tests
make test-web

# Run full test suite
make test

# Run Go backend in dev mode
make dev

# Run Vite frontend dev server with API/WS proxy to :8080
cd web && npm run dev

# Stop Docker infrastructure
make infra-down
```

---

## Project Structure

```text
sofa/
├── ARCHITECTURE.md                     # System design, data model, and component boundaries
├── GLOSSARY.md                         # Ubiquitous domain language
├── PLAN.md                             # Delivery milestones (M0–M6)
├── docs/adr/                           # Architecture Decision Records (0001–0006)
├── cmd/sofa/                           # CLI & HTTP server entrypoint (serve, unseal)
├── internal/
│   ├── board/                          # Core domain types & validation
│   ├── deploy/                         # Project deployment runtime, secret redaction & 0600 SSH keys
│   ├── gate/                           # Transition Gate evaluators (Laya ONNX & LLM)
│   ├── gitops/                         # Authenticated git push & Draft PR automation
│   ├── orchestrator/                   # Temporal TicketWorkflow, FactoryManagerWorkflow, PriorityScheduler
│   ├── runner/                         # AgentRunner interface, pi PTY driver, streaming SecretRedactor
│   ├── server/                         # REST API, SSE events, WebSocket PTY, stage & manager execution
│   ├── skills/                         # SKILL.md directory scanner & mandatory active-skill prompt builder
│   ├── storage/                        # PostgreSQL store & embedded migration runner
│   ├── vault/                          # OpenBao KV v2 & Shamir init/unseal client
│   └── workspace/                      # Per-Ticket isolated Git worktrees & Artifact storage
├── extensions/pi-sofa-bridge/          # Lightweight pi extension for state, tokens, bug tickets & proposals
├── tools/laya-gate/                    # Local ONNX Transition Gate worker (Laya)
├── migrations/                         # Versioned PostgreSQL SQL migrations
├── deploy/docker/                      # Docker Compose stack (Postgres, Temporal, OpenBao)
├── web/                                # React + TypeScript + Tailwind + xterm.js SPA (go:embed)
└── Makefile
```

---

## Further Reading

- [ARCHITECTURE.md](./ARCHITECTURE.md)
- [GLOSSARY.md](./GLOSSARY.md)
- [PLAN.md](./PLAN.md)
- [docs/adr/](./docs/adr/)
