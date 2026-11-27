---
status: accepted
---

# PTY-wrapped CLI coding agent with state bridge over a native Go agent loop

SoFa defines a pluggable `AgentRunner` interface whose initial driver runs the `pi` CLI inside a real PTY streamed to `xterm.js`, paired with a lightweight `pi` extension that reports structured lifecycle state (`working`, `waiting_input`, `ready`, token usage) back to the Go server. Wrapping an existing coding agent avoids reimplementing tool execution, context management, and TUI rendering from scratch while preserving the authentic interactive terminal experience.

## Considered Options

- **Native Go LLM agent loop**: Full programmatic control over prompts and tools, but requires building and maintaining file/shell tools, provider adapters, skill loaders, and a custom terminal UI.
- **`pi --mode rpc` with custom React chat UI**: Simplifies structured event parsing, but forfeits the native interactive TUI experience requested by the user.

## Consequences

- SoFa must maintain a small `pi` bridge extension and track `pi` CLI flag/extension compatibility across upgrades.
- Secrets injected into the PTY subprocess require a streaming redaction filter before persisting terminal logs.
