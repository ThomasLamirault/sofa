# 0006 — Board-Wide Hybrid Factory Manager with Non-Destructive Proposals

Status: accepted

SoFa executes Tickets in isolated per-Ticket Workspaces and `TicketWorkflow` instances, which means cross-Ticket drift—duplicate bug Tickets, branches already merged into `main`, orphaned Git worktrees/branches, or dangling Temporal workflows—cannot be detected inside any single Stage Run. We introduce a single Board-wide **Factory Manager** spanning all six Stages, orchestrated by a singleton long-running Temporal workflow (`FactoryManagerWorkflow`) that owns the configurable check interval, debounces `TicketEnteredDone` signals (~10s), accepts manual `RunNow` triggers, and never preempts an active interactive session (coalescing at most one pending check while the user is chatting).

Each **Manager Run** uses a **hybrid** architecture: a deterministic Go collector first computes a structured snapshot of PostgreSQL state, local Git branches/worktrees across all Projects (with best-effort `git fetch --prune` on `Done` and manual checks only), and running Temporal workflows; if nothing changed since the previous run on a periodic tick, the run completes at zero token cost. Otherwise, the configured **Agent Profile** runs in a fresh `pi` CLI PTY session under `~/.sofa/manager/runs/<run-id>/` (staying alive and interactive in the shared bottom terminal drawer until the next run, with a 50-run rolling retention window) to perform semantic consistency analysis and emit persisted **Manager Proposals** (`archive_ticket`, `needs_review`, `orphan_cleanup`) alongside synchronized `"Needs review"` / `"manager cancellation"` Ticket tags. The Factory Manager is strictly non-destructive even during interactive chat: its Bridge API exposes only read, tagging, and proposal mutations, and destructive cleanup (archiving Tickets with `delete_branch: true`, deleting orphaned branches/worktrees, or terminating orphaned Temporal workflows) executes atomically in Go only upon explicit human **Approve** (single or bulk), with **Dismiss** recording a state fingerprint to suppress duplicate re-flagging.

## Considered Options

- **Per-Project Managers**: mirrors Transition Gate scoping, but fragments cross-Project supervision, requires multiple terminals/panels on the Board, and complicates single-Board UX.
- **Pure AI Agent polling on a timer (no Go collector)**: simpler initial code, but burns tokens on unchanged Boards and risks unreliable shell-parsed DB/Git/Temporal facts.
- **Auto-remediation or destructive chat tools**: faster unattended cleanup, but violates SoFa's explicit human-control principle and creates an unacceptable blast radius if a model misclassifies active work or branches.
- **Single rolling `pi` session across all checks**: preserves long conversational memory, but grows context and token costs unboundedly over hours of periodic ticks; passing active/dismissed proposals in each run's snapshot preserves continuity at bounded cost.

## Consequences

- `Archive` gains an optional `delete_branch` parameter (`false` by default for manual archiving, `true` with explicit branch preview when approving an `archive_ticket` Manager Proposal), keeping manual archiving non-destructive to local branches.
- The Factory Manager still delivers deterministic DB/Git/Temporal drift detection and `orphan_cleanup` proposals at zero token cost even when no Agent Profile is assigned; semantic duplicate analysis and interactive PTY chat activate as soon as an Agent Profile is configured.
- The Board UI gains a collapsible horizontal Factory Manager strip spanning all six Columns above the pipeline, sharing the existing bottom `xterm.js` terminal drawer with Tickets.
