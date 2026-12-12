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

- **Kanban Board with 100% Manual Stage Control**
  - Six fixed pipeline Stages (`Draft`, `Design`, `Implement`, `Test`, `Deploy`, `Done`).
  - Drag Tickets forward, backward (`Test` → `Implement` hands off `test-report.md`), or reopen from `Done` at any time — SoFa never auto-moves a Ticket.
  - Non-preemptive per-column priority queue (`High > Medium > Low`, then FIFO) with configurable concurrency and execution timeout.
  - Permanent read-only **Archive** accessible from any Stage: cancels active runs, cleans up the local Git Workspace, and preserves all Artifacts, Stage Runs, and final reports.
- **Board-Wide Factory Manager (Hybrid Consistency Supervisor)**
  - Collapsible horizontal bar spanning all six Stages with a configurable check interval, automatic audits whenever a Ticket enters `Done`, and a shared interactive PTY terminal.
  - Deterministic Go collector (PostgreSQL + Git branches/worktrees + Temporal workflows, 0-token hash skip when unchanged) paired with an assigned Agent Profile to detect duplicates and drift.
  - Strictly non-destructive proposals (`archive_ticket` with synchronized `Needs review` + `manager cancellation` tags, `needs_review`, and `orphan_cleanup`) executed atomically only on human approval (single or bulk).
- **Projects with Repositories & Vault-Backed Variables**
  - Dedicated **Projects** tab to configure reusable projects combining a local or remote Git **Repository**, project context description, optional default **Deploy Target**, and **Project Variables** stored securely in OpenBao Vault.
  - Linking a Ticket to a Project automatically inherits its Repository/Deploy Target and injects its Vault variables into AI agents as environment variables (automatically redacted from PTY output and logs).
- **Reusable Agent Profiles & Local Skill Libraries**
  - Configure named **Agent Profiles** (Anthropic, OpenAI, local **Ollama** with `/api/tags` model discovery, thinking level, optional `Token Budget`, additional system prompt).
  - Register local **Skill Libraries** (e.g., `~/.gemini/config/skills`) — SoFa scans `SKILL.md` frontmatter and lets you enable individual Skills per profile.
  - Assign any Agent Profile by name to any Column, with an editable per-column stage prompt.
- **Interactive PTY Terminal (`xterm.js`)**
  - Resizable bottom drawer attached to the selected Ticket with live WebSocket PTY streaming, resize support, history replay, and quick Artifact tabs.
  - Lightweight `extensions/pi-sofa-bridge` extension reporting real-time status (`running`, `waiting_input`, `ready`, `failed`) and token usage back to SoFa.
  - Persists redacted PTY session logs (`terminal.log`, `chmod 0600`) on disk.
- **Temporal Orchestration**
  - One long-running `TicketWorkflow` per Ticket driven by Signals (`StageMoved`, `RerunStage`, `ArchiveTicket`).
  - Continuous heartbeats and **pausable execution timeout** (countdown pauses while waiting on human input in `waiting_input`).
  - Automatic retries on transient technical failures resuming the same `pi` session ID, plus clean cancellation when a Ticket is moved or archived mid-run.
- **OpenBao Vault & Secret Safety**
  - Persistent OpenBao KV v2 secret store managed directly from the **Settings → Vault** tab (Shamir 1-key init/unseal + `sofa unseal` CLI helper).
  - Least-privilege secret injection (only secrets checked on the Agent Profile or Deploy Target are exposed).
  - Ephemeral `chmod 0600` SSH key files cleaned after every run and streaming `[REDACTED]` filtering on PTY output and persisted logs.
- **GitOps, Test Metrics & Final Reports**
  - Isolated per-Ticket Git Workspace on branch `sofa/<id>-<slug>` with Artifacts stored outside the target repository (`~/.sofa/tickets/<id>/runs/<run-id>/artifacts/`).
  - Automatic branch commit, authenticated push, and GitHub **Draft PR** creation on `Implement` (never auto-merges `main`).
  - Code & functional coverage badges (`test-metrics.json`) on Tickets and consolidated Markdown final reports in `Done` (optional AI profile or deterministic Go fallback).

---

## Stage Pipeline Contract

| Stage | Trigger | Inputs / Handoff | Outputs |
| :--- | :--- | :--- | :--- |
| **Draft** | None (manual editing) | Title, description, priority, tags, repository, optional Deploy Target | Ticket ready to enter the pipeline |
| **Design** | Assigned Agent Profile | Ticket + Repository | `design.md` (domain design, spec, verifiable requirements) |
| **Implement** | Assigned Agent Profile | Ticket + `design.md` (+ `test-report.md` on rework) | Branch commits, `implementation.md`, push + GitHub **Draft PR** |
| **Test** | Assigned Agent Profile | Ticket + `design.md` + `implementation.md` | `test-report.md`, `test-metrics.json` (code & functional coverage badges) |
| **Deploy** | Assigned Agent Profile | Ticket + `DeployTarget` + scoped Vault secrets | Human confirmation gate (optional), build & deploy, `deploy-report.md` |
| **Done** | Optional Agent Profile or Go fallback | All latest Artifacts + Stage Runs + tokens + PR | Consolidated `final-report.md` (viewable & exportable as Markdown) |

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
4. **Configure Projects & Deploy Targets**
   - In **Settings → Deploy Targets**, register your `ssh`, `lightsail`, `docker-host`, or `custom` targets with their allowed Vault Secrets and confirmation policy.
   - In the **Projects** tab, set your optional **Repositories Root** (for remote clones), create your Projects (local path or remote Git URL), and add any Vault-backed Project Variables that agents need for testing or deployment.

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
├── docs/adr/                           # Architecture Decision Records (0001–0004)
├── cmd/sofa/                           # CLI & HTTP server entrypoint (serve, unseal)
├── internal/
│   ├── board/                          # Core domain types & validation
│   ├── deploy/                         # DeployTarget runtime & ephemeral 0600 SSH keys
│   ├── gitops/                         # Authenticated git push & Draft PR automation
│   ├── orchestrator/                   # Temporal TicketWorkflow, client, PriorityScheduler
│   ├── runner/                         # AgentRunner interface, pi PTY driver, SecretRedactor
│   ├── server/                         # REST API, SSE events, WebSocket PTY, stage execution
│   ├── skills/                         # SKILL.md directory scanner
│   ├── storage/                        # PostgreSQL store & embedded migration runner
│   ├── vault/                          # OpenBao KV v2 & Shamir init/unseal client
│   └── workspace/                      # Per-Ticket isolated Git clones & Artifact storage
├── extensions/pi-sofa-bridge/          # Lightweight pi extension for state & token reporting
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
