# Distribution

**Nothing here has been submitted or published.** GitHub releases are the only place Lite is published. This page
records what was prepared, what each registry asks for (read on 2026-12-24), and what is missing.

## Prepared in this repository

| File | What it is | Checked |
|---|---|---|
| `skills/thothmemory-lite/SKILL.md` | [Agent Skill](https://agentskills.io/specification): how an agent works with Lite. A short form of the agent protocol, not a replacement | against the field rules of the specification, and that every tool it names exists (`tests/distribution_test.go`) |
| `distribution/server.json` | metadata for the official MCP registry | against the registry's published JSON schema 2025-12-11; name, length and version in `tests/distribution_test.go` |

To use the skill now, copy the directory `skills/thothmemory-lite` to where your client reads skills, for example
`~/.claude/skills/` for Claude Code. It needs the server from `thoth-lite connect CLIENT`. A project that already has the
agent protocol from `thoth-lite instructions` does not need it.

## Registries

| Registry | What it asks for | State |
|---|---|---|
| [Official MCP registry](https://modelcontextprotocol.io/registry/about) (preview) | a `server.json` under `io.github.<owner>/`, published with `mcp-publisher` after a GitHub login as that owner. A server that needs manual setup may leave out packages and give a `websiteUrl` | **ready after the 0.2.0 release.** Needs the owner's login |
| The same, installable (MCPB) | a bundle attached to a GitHub release, with its SHA-256 | **not prepared.** A bundle can start a program, but cannot run `thoth-lite init` and choose the client's credential. Lite would have to do both on first start, which weakens "one credential per client" and is a decision for the owner |
| [Docker MCP catalog](https://github.com/docker/mcp-registry/blob/main/CONTRIBUTING.md) | a pull request, and a Dockerfile in the source repository | **does not fit.** Lite is a native program without Docker. In a container it could see neither the client's process nor the checkout, which it uses to keep agents apart |
| [Claude directory](https://claude.com/docs/connectors/building/submission) | remote HTTPS servers. Local servers and skills only inside a plugin | **not prepared.** Lite has no network endpoint by design. A plugin with this skill and the hooks is possible, but would not install the executable |
| Smithery, Glama and other directories | differ, and were not checked at the source | **not evaluated** |

## Publishing to the official registry (owner)

After the release of 0.2.0, with `mcp-publisher` from its
[releases](https://github.com/modelcontextprotocol/registry/releases):

```bash
cd distribution
mcp-publisher validate                   # sends server.json to the registry's check, publishes nothing
mcp-publisher login github
mcp-publisher publish
curl "https://registry.modelcontextprotocol.io/v0.1/servers?search=io.github.Lord1Egypt/thothmemory-lite"
```

Only the result of the last command proves that it is listed.
