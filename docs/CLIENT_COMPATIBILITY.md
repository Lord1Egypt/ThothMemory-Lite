# Client compatibility

`thoth-lite connect CLIENT` registers the MCP server under the key `thoth-lite`; `thoth-lite instructions`
installs the agent protocol where each client reads instructions; `thoth-lite hooks CLIENT` installs
lifecycle capture where the client has hooks. `thoth-lite integrations doctor` re-runs the checks below on
your machine.

## Verification levels

| Level | Meaning |
|---|---|
| **configured** | Lite's entry is present and well formed in the client's configuration file |
| **listed** | The client's own CLI lists the entry as enabled (it does not start the server) |
| **connected** | The client's own CLI or service started the server and reports it connected |
| **tool call** | A real model turn in the client called a Lite tool and used the result |
| **observed session** | Lite's `client_integrations` table recorded the client's MCP session (self-reported name and version) |
| **automatic capture** | Lifecycle hooks/plugin wrote project, session and event records during a real client run |
| **cross-agent handoff** | Covered by Phase 4 (`docs/VALIDATION_REPORT.md`) |

## Matrix (evidence from 2026-11-12, Linux x86-64/WSL2)

Every runtime check used isolated configuration directories (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, a scratch
`HOME`) or a throwaway project folder; no global client configuration was changed.

| Client | Version tested | configured | client runtime | tool call | observed session | automatic capture | Overall |
|---|---|---|---|---|---|---|---|
| Claude Code | 2.1.322 | ✅ | ✅ connected (`claude mcp list`, user scope); project scope shows *pending approval* until a person approves it | — | ✅ `claude-code 2.1.322` | hooks: carried over from UltraLite, tested with simulated payloads; not exercised in a real run yet | **Verified (connection)** |
| Codex CLI | 0.166.0 | ✅ | listed (`codex mcp list` does not start servers) | — | — | hooks: carried over, simulated only | **Partially verified** |
| OpenCode 1.x | 1.17.13, 1.18.x, 1.19.5 | ✅ | ✅ connected (`opencode mcp list`) on 1.17.13 (legacy) and 1.19.5 (V2) | — | ✅ `opencode 1.17.13`, `1.19.5` | V1 plugin: contract-tested in Node; not exercised in a real 1.x run | **Verified (connection)** |
| OpenCode 2.x | 2.2.7 | ✅ | ✅ connected (OpenCode service API for the project directory) | ✅ free model called `memory_get_health`, answered `0.1.0-dev` | ✅ `opencode 2.2.7` | ✅ V2 plugin: real run registered the project, started a session, recorded idle | **Verified** |
| Google Antigravity | agy 1.4.12 | ✅ (user scope only) | listed (`agy mcp list`) | — | — | none (instruction-based) | **Partially verified** |
| Cline | not installed | ✅ unit-tested | not run | — | — | none (instruction-based) | **Implemented, not runtime-verified** |
| Roo Code | not installed | ✅ unit-tested | not run | — | — | none (instruction-based) | **Implemented, not runtime-verified** |
| Cursor | not installed | ✅ unit-tested | not run (`cursor-agent` absent) | — | — | none (instruction-based) | **Implemented, not runtime-verified** |
| Continue | not installed | ✅ unit-tested | not run | — | — | none (instruction-based) | **Implemented, not runtime-verified** |
| Command Code | 1.94.0 (2026-12-05) | ✅ (user scope only) | listed (`commandcode mcp list` does not start servers) | ✅ on the owner's machine, `commandcode -p` called `memory_list_projects` through the same stdio launch (UltraLite build) and returned the real project names | — | none (instruction-based) | **Partially verified** |

Added 2026-12-22 (Linux x86-64): two real Claude Code 2.1.354 processes, run at the same time in one repository
with the hooks installed and no model access, got two separate memory sessions, and Claude Code started the MCP
server in the session's directory with `CLAUDE_PROJECT_DIR` set to it. For the other clients, isolation is covered
by simulated clients (separate real server and hook processes) and, for the OpenCode plugins, contract tests in
Node.

Added 2026-12-23 (Linux x86-64/WSL2), 0.1.0 with newer clients:

| Client | Version | Result |
|---|---|---|
| Claude Code | 2.1.357 | tool calls and observed session in a real model run (the handoff script); `claude mcp list` does not check servers in a folder it does not trust |
| Codex CLI | 0.179.0 | tool calls and observed session in two real model runs; listed (`codex mcp list`) |
| OpenCode 2.x | 2.3.0 | tool calls and observed session in a real free-model run |
| Google Antigravity | agy 1.5.13 | listed (`agy mcp list`) in an isolated `HOME`; no tool call |
| Command Code | 1.100.1 | listed (`commandcode mcp list`) in an isolated `HOME`; no tool call |

Lifecycle hooks were not installed in these runs, and Cline, Roo Code, Cursor and Continue were not run.

Added 2026-12-24 (Linux x86-64/WSL2), 0.2.0 before its release. Identity is what tells apart the agents of one
client ([ADR 1](adr/0001-agent-identity.md)):

| Client | Version | Identity Lite uses | Sessions per server process | Several real agents at once |
|---|---|---|---|---|
| Claude Code | 2.1.358 | `CLAUDE_CODE_SESSION_ID` and the client process | one at a time | ✅ 2, with hooks, and through `/compact` |
| Codex CLI | 0.179.0 | `_meta` of every call | can be several | ✅ 2, with hooks |
| OpenCode 2.x | 2.3.0 | `_meta` of every call | several | ✅ 3, with the plugin |
| OpenCode 1.x | 1.19.6 | signed by Lite's plugin; **without the plugin, sessions and claims are refused** | several | ✅ 3, with the plugin |
| Command Code, Antigravity, Cline, Roo Code, Cursor, Continue | not run | none: one server process counts as one agent | not known | not run |

- **OpenCode 1.x needs `thoth-lite hooks opencode`.** Run it again after an upgrade to 0.2.0: the plugin of an older
  release does not sign.
- OpenCode 1.19.6 can take minutes to start the first time any external plugin is installed, because it then
  installs its own plugin package from npm. This is not caused by Lite.
- Codex runs project hooks only in folders it trusts.

"Unit-tested" means the adapter's install/verify/uninstall cycle runs in CI against temporary
directories, including preserving unrelated settings, backups, idempotency, refusing to replace a different
registration and removing only Lite's entry. It does not prove the client loads the file.

## Per-client details

| Client | Config file (project / user) | Instructions file | Lifecycle |
|---|---|---|---|
| Claude Code | `.mcp.json` / `~/.claude.json` (`$CLAUDE_CONFIG_DIR`) | `CLAUDE.md` (imports the protocol) | hooks: SessionStart, UserPromptSubmit, PreCompact, Stop, SessionEnd |
| Codex CLI | `.codex/config.toml` (trusted projects) / `~/.codex/config.toml` (`$CODEX_HOME`) | `AGENTS.md` | hooks in `.codex/hooks.json` when Codex hooks are enabled |
| OpenCode | `opencode.json(c)` / `~/.config/opencode/` | `AGENTS.md` | 1.x: `.opencode/plugins/thoth-lite.js`; 2.x: `.opencode/plugins/thoth-lite/index.js` |
| Antigravity | — / `~/.gemini/config/mcp_config.json` | `GEMINI.md` | none |
| Cline | — / existing `cline_mcp_settings.json` (`$CLINE_MCP_SETTINGS_PATH`, `~/.cline/data/settings/`, or VS Code globalStorage) | `.clinerules/thoth-lite.md` | none |
| Roo Code | `.roo/mcp.json` / existing VS Code globalStorage `mcp_settings.json` | `.roo/rules/thoth-lite.md` | none |
| Cursor | `.cursor/mcp.json` / `~/.cursor/mcp.json` | `.cursor/rules/thoth-lite.mdc` (`alwaysApply`) | none |
| Continue | `.continue/mcpServers/thoth-lite.yaml` / — | `.continue/rules/thoth-lite.md` (`alwaysApply`) | none |
| Command Code | — / `~/.commandcode/mcp.json` | `AGENTS.md` / `~/.commandcode/AGENTS.md` | none |

Command Code's project-scope file is `.mcp.json`, the file Claude Code reads (Command Code also accepts
Claude's entry format). A project registration would make Command Code run with Claude's credential, so Lite
registers Command Code at user scope only, with its own `commandcode` credential.

Clients without lifecycle hooks follow the instruction-based workflow in `THOTH_LITE_AGENT_PROTOCOL.md`:
the agent itself resolves the project, starts or resumes a session, records every state-changing step,
checkpoints and finishes through MCP. Nothing is recorded automatically for them, and Lite never claims it is.

## OpenCode versions

Measured by running each release against a throwaway project:

| Release | Legacy `mcp.<name>` | V2 `mcp.servers.<name>` | Plugin API |
|---|---|---|---|
| ≤ 1.18.23 (tested 1.17.13, 1.18.0, 1.18.17, 1.18.22, 1.18.23) | accepted | **rejected** (`Missing key mcp.servers.enabled`) | V1 |
| 1.18.24 – 1.19.5 (tested 1.18.24, 1.18.26, 1.18.35, 1.19.0, 1.19.5) | accepted | accepted | V1 |
| 2.x (tested 2.2.7, installed with `opencode.ai/v2/install`) | accepted | accepted (what `opencode mcp add` writes) | **V2 only**: a V1 plugin fails to load |

What the adapter does:
- **Shape.** It writes V2 only for releases that accept it, and refuses to edit a V2 file for an older
  release (leaving the file untouched). It keeps an existing legacy file's shape, and creates new files on
  2.x in the V2 shape.
- **Plugin.** `hooks opencode` generates the V1 plugin for 1.x and the V2 plugin for 2.x.
- **OpenCode 2 runtime notes.** `opencode mcp list` does not pass the working directory, and a
  `--standalone` server answers before MCP servers connect, so `integrations doctor` asks the OpenCode
  service API for the project directory and polls while the connection is pending. The lifecycle plugin
  launches `thoth-lite` with stdin closed. With Node's `execFile` defaults stdin stayed open, and the
  lifecycle command (which reads hook payloads from stdin) blocked the agent turn. The lifecycle command now
  also stops reading stdin after 2 seconds.
