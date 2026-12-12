# SoFa (Software Factory)

A Kanban-driven software factory where each stage of a ticket's lifecycle can be delegated to a configured AI agent under explicit human transition control.

## Language

### Board & Work

**Board**:
The visual workspace displaying columns and active tickets across the factory pipeline.
_Avoid_: Kanban, project view

**Stage**:
One of the six fixed pipeline roles (`Draft`, `Design`, `Implement`, `Test`, `Deploy`, `Done`) that defines the expected input and output contract of work.
_Avoid_: Step, phase

**Column**:
A slot on a Board bound to a single Stage, holding its operational configuration such as assigned Agent Profile, concurrency limit, timeout, and stage prompt.
_Avoid_: Lane, list, bucket

**Ticket**:
A single unit of software work—carrying a title, description, priority, tags, optional Project, and a target Repository—moved across Stages manually by the user or via a Project's configured Transition Gate.
_Avoid_: Card, issue, task, work item

**Priority**:
An ordering rank on a Ticket (`High`, `Medium`, `Low`) used to determine which queued Ticket starts next within a Column.
_Avoid_: Severity, urgency

**Archive**:
The permanent, read-only historical store for Tickets removed from the active Board from any Stage, viewable in the history panel.
_Avoid_: Trash, bin, closed list

**Factory Manager**:
A Board-wide supervisor spanning all Stages that periodically—and whenever a Ticket enters `Done`—audits consistency across Projects, Repositories, Tickets, and execution state, raising review findings and non-destructive proposals under human control.
_Avoid_: Board manager, supervisor, watchdog, cleanup bot

**Manager Run**:
A single audit execution of the Factory Manager—triggered on a configured interval, when a Ticket enters `Done`, or manually—producing a persisted terminal log, audit report, and zero or more Manager Proposals.
_Avoid_: Manager job, check tick, audit job

**Manager Proposal**:
A persisted, actionable finding raised by a Manager Run—such as proposing to Archive an obsolete, already-merged, or duplicate Ticket (`archive_ticket`), flagging a Ticket for human review (`needs_review`), or cleaning up an orphaned Git branch, Workspace, or workflow (`orphan_cleanup`)—carrying concrete evidence and an approval lifecycle (`pending`, `approved`, `dismissed`).
_Avoid_: Alert, suggestion, cleanup task

### Execution & Agents

**Agent Profile**:
A named, reusable AI configuration specifying a model provider, model, token budget, selected Skills, allowed Secrets, and additional instructions, assignable to any Column by name.
_Avoid_: AI config, model config, bot

**Skill**:
A discrete, selectable unit of domain or procedural instructions loaded into an agent when executing a Stage.
_Avoid_: Plugin, prompt snippet

**Skill Library**:
A configured directory containing one or more discoverable Skills that can be selectively enabled on an Agent Profile.
_Avoid_: Skill path, skill folder

**Stage Run**:
A single execution attempt of a Ticket within a Stage, spanning both the initial agent turn and any follow-up interactive conversation in that Column until the Ticket is rerun or moved.
_Avoid_: Job, execution, attempt

**Token Usage**:
The quantity of model input and output tokens consumed by a Stage Run or accumulated across a Ticket.
_Avoid_: Credit, cost unit

**Token Budget**:
An optional upper limit on model token consumption configured on an Agent Profile.
_Avoid_: Token limit, API quota

### Projects, Repositories, Artifacts & Delivery

**Project**:
A named, reusable software context combining a target Repository, description, inline Deployment Configuration, Vault-backed variables, and per-stage Transition Gates for Tickets linked to that Project.
_Avoid_: App config, workspace config

**Transition Gate**:
A per-Project rule governing progression across a post-execution Stage boundary (`Design → Implement`, `Implement → Test`, `Test → Deploy`, `Deploy → Done`), evaluated either manually by a human or automatically by a configured decision engine with a confidence threshold and fallback Stage.
_Avoid_: Auto-move rule, stage router, approval hook

**Gate Decision**:
A persisted evaluation record produced by a Transition Gate—capturing the engine, verdict (`advance`, `reject`, or `escalate`), calibrated confidence score, reason, and resulting Stage—visible in Ticket history and handed off to the next Stage Run on rejection.
_Avoid_: Gate log, routing result, AI verdict

**Repository**:
A Git source codebase (local path or remote URL) referenced by a Project or directly by a Ticket.
_Avoid_: Repo, codebase

**Workspace**:
An isolated local working copy and dedicated Git branch belonging exclusively to a single Ticket across its active lifecycle.
_Avoid_: Sandbox, working directory, checkout

**Artifact**:
A structured deliverable produced by a Stage Run—such as a design specification, implementation summary, test report, test metrics, deployment report, or final report—snapshotted per Stage Run with the latest run authoritative for handoff.
_Avoid_: Output file, attachment

**Functional Coverage**:
The proportion of requirements defined in a Ticket's design Artifact that are verified by its Test Stage Run.
_Avoid_: Feature coverage, acceptance rate

**Deploy Target**:
The deployment destination settings (now configured inline on each Project as its Deployment Configuration) describing target infrastructure type (`ssh`, `lightsail`, `docker-host`, `custom`), connection parameters, build and deployment instructions, human confirmation policy, and linked Vault Secrets.
_Avoid_: Environment, server config, host

### Secrets

**Vault**:
The dedicated secret store holding sensitive values outside the Board database and target Repositories.
_Avoid_: Keystore, secret DB

**Secret**:
A sensitive value stored in the Vault (such as an API key, OAuth bearer credential, SSH private key, GitHub access token, or cloud credential) referenced by path and selectively granted to an Agent Profile or Deploy Target.
_Avoid_: Token, key, credential, env var
