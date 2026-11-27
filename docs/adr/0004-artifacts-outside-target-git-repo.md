---
status: accepted
---

# Store Ticket Artifacts outside the target Git Repository

All Ticket Artifacts (`design.md`, `implementation.md`, `test-report.md`, `test-metrics.json`, `deploy-report.md`, `final-report.md`) are stored in a SoFa-managed directory outside the target Git Repository and snapshotted per Stage Run. Keeping planning, test, and deployment reports out of the target Repository ensures every Ticket's Git branch and Draft Pull Request contain only clean application code changes.

## Considered Options

- **Commit artifacts inside the target Repository (e.g. `docs/tickets/<id>/`)**: Keeps history alongside code in Git, but pollutes every target repo and Pull Request with SoFa-specific metadata.

## Consequences

- Agents receive explicit paths to the Ticket's artifact directory when reading prior handoffs or writing new artifacts.
- Archiving a Ticket retains its Artifacts in SoFa's history store even after the Ticket's local Git Workspace is cleaned up.
