# ThothMemory Lite

Standalone, SQLite-only shared memory for AI coding agents, in one Go executable: `thoth-lite`.

Claude Code, Codex, OpenCode, Antigravity, Cline, Roo Code, Cursor, Continue and Command Code launch `thoth-lite mcp-stdio`
as an MCP server and share one local memory: projects, sessions, checkpoints, tasks, decisions, issues,
evidence and handoffs. A new agent session picks up exactly where another agent, or another client, left off.
There is no database server, no network listener, no Docker and no paid API.

**Status: 0.2.0.** Successor to ThothMemory UltraLite 0.1.0 ([provenance](docs/PROVENANCE.md)).
What is verified, and how, is in [docs/VALIDATION_REPORT.md](docs/VALIDATION_REPORT.md).

## Install

```bash
go install github.com/Lord1Egypt/ThothMemory-Lite/cmd/thoth-lite@latest   # Go 1.26.12+, no CGO
thoth-lite init        # creates ~/.local/share/thoth-lite (override: --data DIR or THOTH_LITE_HOME)
thoth-lite doctor      # permissions, integrity, and a real MCP stdio session
```

Or download the archive for your platform from
[Releases](https://github.com/Lord1Egypt/thothmemory-lite/releases) (linux/amd64, linux/arm64, windows/amd64,
darwin/arm64, android/arm64), check it against `SHA256SUMS`, and put `thoth-lite` on your `PATH`:

```bash
sha256sum -c SHA256SUMS --ignore-missing
tar -xzf thoth-lite-v0.2.0-linux-amd64.tar.gz
install -m 755 thoth-lite-v0.2.0-linux-amd64/thoth-lite ~/.local/bin/
```

Android builds are cross-compiled and not runtime-tested. **Upgrading from
0.1.x:** make a backup first, and see [docs/MIGRATION_GUIDE.md](docs/MIGRATION_GUIDE.md#from-01x-to-020).

## Connect your agents

```bash
thoth-lite connect all --dir ~/src/my-project          # every detected client, project scope
thoth-lite connect claude --scope user                 # one client, user scope
thoth-lite instructions --dir ~/src/my-project         # the memory protocol, in each client's instruction file
thoth-lite hooks claude --dir ~/src/my-project         # automatic lifecycle capture (claude, codex, opencode)
thoth-lite integrations doctor                         # what is configured, connected and observed
```

### Command Code

```bash
thoth-lite connect commandcode --scope user            # writes ~/.commandcode/mcp.json (user scope only)
thoth-lite instructions --scope user                   # adds the protocol to ~/.commandcode/AGENTS.md
commandcode mcp list                                   # thoth-lite  stdio  user  enabled
```

Restart Command Code; `/mcp` shows the server. Command Code has no lifecycle hooks, so it follows the
protocol through MCP tools itself. It is registered at user scope because its project file (`.mcp.json`) is
shared with Claude Code.

`connect` shows every file it will change, asks first, backs up what it replaces, and never overwrites a
different existing registration. The agent protocol tells agents to **record every step that changes the
state of the work** (requests, decisions, failures, test runs, commits, task changes) and to checkpoint and
hand off honestly. Per-client status, with evidence: [docs/CLIENT_COMPATIBILITY.md](docs/CLIENT_COMPATIBILITY.md).

## Several agents at once

Agents can run side by side, in different projects or in the same one. Each is bound to the project of the
checkout it was started in and keeps its own session; a task is held by one running agent at a time. Decisions,
issues and finished handoffs stay shared within a project. In one repository, give each agent its own
`git worktree`. Agents that must share a checkout can lease files and directories: Lite then refuses the same lease
to another running agent. It is an agreement between agents, not a lock on the file.
Details and limits: [docs/SESSION_ISOLATION.md](docs/SESSION_ISOLATION.md).

## Day to day

```bash
thoth-lite projects                      # every project: activity, blockers, next action
thoth-lite brief PROJECT --head SHA      # resume briefing; marks evidence from other commits stale
thoth-lite search PROJECT "query"        # Arabic, English, identifiers, commit prefixes
thoth-lite tasks PROJECT | timeline PROJECT
thoth-lite projects init-local           # a checkout with no git remote gets a stable local:<uuid>
thoth-lite projects link PROJECT REMOTE  # a remote added later resolves to the same project
thoth-lite backup /media/usb/memory.db   # consistent snapshot + .sha256
thoth-lite restore FILE --confirm        # verified, staged, previous memory kept
thoth-lite capture status|set MODE|retry
thoth-lite permissions PRINCIPAL --projects UUID --read-only | --revoke
thoth-lite pin PROJECT RECORD            # always first in every briefing; unpin takes it off
thoth-lite metrics on|off|show|reset     # optional local counters, off by default
```

## Coming from ThothMemory UltraLite

Lite keeps its own data directory and never opens UltraLite's on its own, so both can stay installed. Copy
your memory (UltraLite's files are only read):

```bash
thoth-lite import-ultralite            # or --from DIR, or --file BACKUP.db
thoth-lite connect all
```

See [docs/MIGRATION_GUIDE.md](docs/MIGRATION_GUIDE.md).

## Documentation

| | |
|---|---|
| [ARCHITECTURE](docs/ARCHITECTURE.md) | processes, packages, locking |
| [DATABASE_SCHEMA](docs/DATABASE_SCHEMA.md), [SCHEMA_AUDIT](docs/SCHEMA_AUDIT.md) | tables, migrations, and why |
| [CLIENT_COMPATIBILITY](docs/CLIENT_COMPATIBILITY.md) | nine clients, evidence per client, OpenCode 1.x/2.x |
| [AUTOMATIC_MEMORY](docs/AUTOMATIC_MEMORY.md) | protocol, lifecycle capture, project resolution, handoffs |
| [SESSION_ISOLATION](docs/SESSION_ISOLATION.md) | how concurrent agents are kept apart, causes fixed, limits |
| [Decisions](docs/adr) | why identity, checkpoints, leases, relations, priorities and metrics work as they do |
| [DISASTER_RECOVERY](docs/DISASTER_RECOVERY.md) | local backup, restore, new-machine recovery |
| [SECURITY](docs/SECURITY.md) | model, controls, findings fixed |
| [PERFORMANCE](docs/PERFORMANCE.md) | measured numbers, also against earlier versions |
| [VALIDATION_REPORT](docs/VALIDATION_REPORT.md), [RELEASE_CHECKLIST](docs/RELEASE_CHECKLIST.md) | evidence and release gates |
| [AUDIT_REMEDIATION](docs/AUDIT_REMEDIATION.md) | what the audit of 0.1.2 asked for, and the state of each item |
| [DISTRIBUTION](docs/DISTRIBUTION.md) | Agent Skill, MCP registry metadata, what registries ask for |

## License

MIT. Derived from ThothMemory UltraLite at commit `0ff63ab`; see [docs/PROVENANCE.md](docs/PROVENANCE.md).
