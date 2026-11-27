---
status: accepted
---

# Host-native Go backend with Docker Compose stateful infrastructure

SoFa runs its Go backend natively on the user's host machine while running PostgreSQL, Temporal, and OpenBao inside Docker Compose. This avoids macOS container bind-mount friction and lets the backend directly access local Skill Libraries, host Git/SSH toolchains, the local `pi` CLI, local Ollama models, and macOS Keychain while keeping stateful infrastructure reproducible and isolated.

## Considered Options

- **All-in-Docker**: Simpler single-command packaging, but requires mounting host directories for skills/SSH/git and bridging `host.docker.internal` for Ollama and host toolchains.
- **All-native (SQLite + embedded Temporal/OpenBao binaries)**: Zero Docker dependency, but complicates managing persistent OpenBao storage and Temporal server lifecycles.
