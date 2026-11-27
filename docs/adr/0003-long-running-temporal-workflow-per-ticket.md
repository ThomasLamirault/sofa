---
status: accepted
---

# Long-running Temporal workflow per Ticket with manual-only stage transitions

Each Ticket starts a single long-running Temporal workflow when it leaves `Draft`, driven exclusively by Temporal Signals sent on manual user drag-and-drop actions (including backward moves and reopening from `Done` while reusing the Ticket's existing Workspace). The workflow stays alive across `Done` until the Ticket is permanently archived (allowed from any Stage, cancelling any active run and cleaning up the local Workspace), and SoFa never transitions a Ticket between Stages automatically—even after failure or completion.

## Considered Options

- **Ephemeral workflow per Stage Run**: Easier to reason about per-stage termination, but fragments a Ticket's execution history across multiple disconnected workflows in Temporal.
- **Automatic stage progression on success/failure**: Faster unattended pipelines, but violates the core requirement of explicit human control over every stage transition.

## Consequences

- Stage execution activities must maintain continuous heartbeats and pause execution timeouts while an agent is waiting for human input (`waiting_input`).
- Moving a Ticket mid-run triggers graceful cancellation of the active Stage Run activity before entering the destination Stage.
